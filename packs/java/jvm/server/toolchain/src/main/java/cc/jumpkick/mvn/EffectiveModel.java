// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.repo.HostClassifiers;
import cc.jumpkick.repo.Pom;
import cc.jumpkick.repo.PomParseException;
import cc.jumpkick.repo.PomParser;
import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Properties;
import java.util.Set;
import java.util.stream.Collectors;
import org.apache.maven.model.Dependency;
import org.apache.maven.model.DependencyManagement;
import org.apache.maven.model.Exclusion;
import org.apache.maven.model.Model;
import org.apache.maven.model.Parent;
import org.apache.maven.model.Profile;
import org.apache.maven.model.building.DefaultModelBuilderFactory;
import org.apache.maven.model.building.DefaultModelBuildingRequest;
import org.apache.maven.model.building.ModelBuilder;
import org.apache.maven.model.building.ModelBuildingException;
import org.apache.maven.model.building.ModelBuildingRequest;
import org.apache.maven.model.building.ModelBuildingResult;
import org.apache.maven.model.building.ModelProblem;
import org.apache.maven.model.building.StringModelSource;
import org.apache.maven.model.io.xpp3.MavenXpp3Reader;
import org.apache.maven.model.resolution.ModelResolver;
import org.codehaus.plexus.util.xml.pull.XmlPullParserException;
import org.jspecify.annotations.Nullable;

/**
 * One {@code pom.xml} as Maven sees it: the effective model (parents flattened, BOM imports
 * inlined, {@code dependencyManagement} applied, properties interpolated, active-by-default / JDK
 * / OS profiles injected) plus the raw lineage behind it, so the import report can say which
 * ancestor supplied what. Maven's own model builder does the work; parents and BOMs arrive through
 * jk's repository client.
 *
 * <p>When inheritance cannot be applied (a parent no repository has), {@link #failure()} says why
 * and {@link #model()} is the POM's own raw model, so the import degrades instead of aborting.
 */
final class EffectiveModel {

    /**
     * A parent in the chain, nearest first. {@code inReactor}: read from a sibling pom.xml; {@code
     * onDisk}: read from the file its {@code relativePath} names, so no repository need have it.
     */
    record Ancestor(String groupId, String artifactId, String version, Model raw, boolean inReactor, boolean onDisk) {

        /** True when a repository served this parent, so a lock can read it as a platform entry. */
        boolean published() {
            return !inReactor && !onDisk;
        }

        String gav() {
            return groupId + ":" + artifactId + ":" + version;
        }

        /** How the report names this parent. */
        String label() {
            return (inReactor ? "workspace parent " : "parent ") + gav();
        }

        List<Dependency> managed() {
            return EffectiveModel.managed(raw);
        }
    }

    private final Model model;
    private final List<Dependency> assembledManagement;
    private final Model raw;
    private final List<Ancestor> ancestors;
    /** Each management key an ancestor's own non-import entry pins, to the nearest such ancestor. */
    private final Map<String, Ancestor> pinnedBy;
    /** Each dependency key an ancestor declares itself, to the nearest such ancestor. */
    private final Map<String, Ancestor> declaringAncestor;
    /** The nearest ancestor whose own dependencyManagement imports a BOM, or null. */
    private final @Nullable Ancestor bomImporter;

    private final List<Profile> activeProfiles;
    /** The active profiles of each ancestor in the chain, nearest first, keyed by its {@code group:artifact:version}. */
    private final Map<String, List<Profile>> ancestorProfiles;

    private final Properties userProperties;
    private final @Nullable String failure;
    /** The Java feature release the build was read as running on ({@link ImportJdk}). */
    private final int jdk;

    private EffectiveModel(
            Model model,
            List<Dependency> assembledManagement,
            Model raw,
            List<Ancestor> ancestors,
            List<Profile> activeProfiles,
            Map<String, List<Profile>> ancestorProfiles,
            Properties userProperties,
            @Nullable String failure,
            int jdk) {
        this.jdk = jdk;
        this.model = withUserProperties(model, userProperties);
        this.userProperties = userProperties;
        this.assembledManagement = List.copyOf(assembledManagement);
        this.raw = raw;
        this.ancestors = List.copyOf(ancestors);
        this.activeProfiles = List.copyOf(activeProfiles);
        this.ancestorProfiles = ancestorProfiles;
        this.failure = failure;
        this.pinnedBy = new HashMap<>();
        for (Ancestor a : this.ancestors) {
            for (Dependency d : a.managed()) {
                if (!isImport(d)) pinnedBy.putIfAbsent(key(d), a);
            }
        }
        this.declaringAncestor = new HashMap<>();
        for (Ancestor a : this.ancestors) {
            for (Dependency d : a.raw().getDependencies()) declaringAncestor.putIfAbsent(key(d), a);
        }
        this.bomImporter = this.ancestors.stream()
                .filter(a -> a.managed().stream().anyMatch(EffectiveModel::isImport))
                .findFirst()
                .orElse(null);
    }

    /**
     * Build the effective model of {@code xml}. {@code pomFile} (when the bytes came from disk) lets
     * Maven follow {@code <parent><relativePath>} and profile {@code <file>} activations; {@code
     * reactor} answers parent lookups from sibling POMs before any repository is asked; {@code
     * activeProfiles} are the ids activated by name, as Maven's {@code -P} activates them, beside
     * the ones the POM activates itself, and with a {@code !} before it one it switches off; {@code userProperties} are the build's {@code -D} options
     * ({@link MavenConfig}), which fill a placeholder ahead of the POM's own properties; {@code jdk}
     * is the Java feature release the build is read as running on ({@link ImportJdk}): what a
     * {@code <jdk>} activation and {@code ${java.version}} see, whatever JDK this process runs on.
     * The bytes pass through jk's hardened XML parser first, so a DOCTYPE is refused before Maven
     * reads them.
     */
    @SuppressWarnings("deprecation") // StringModelSource is the source type ModelBuildingRequest still takes
    static EffectiveModel build(
            byte[] xml,
            @Nullable Path pomFile,
            ModelResolver resolver,
            @Nullable ReactorModelResolver reactor,
            List<String> activeProfiles,
            Properties userProperties,
            int jdk) {
        PomParser.parseXml(xml);
        DefaultModelBuildingRequest request = new DefaultModelBuildingRequest();
        request.setValidationLevel(ModelBuildingRequest.VALIDATION_LEVEL_MINIMAL);
        request.setProcessPlugins(false);
        List<String> on = new ArrayList<>();
        List<String> off = new ArrayList<>();
        for (String id : activeProfiles) {
            if (id.startsWith("!")) off.add(id.substring(1));
            else on.add(id);
        }
        request.setActiveProfileIds(on);
        request.setInactiveProfileIds(off);
        // Two phases on purpose: the phase-one model is inherited and interpolated but its BOM
        // imports are still listed, which is how they reach `[platform]` with resolved versions.
        request.setTwoPhaseBuilding(true);
        request.setSystemProperties(systemProperties(jdk));
        request.setUserProperties(userProperties);
        request.setModelResolver(resolver);
        request.setWorkspaceModelResolver(reactor);
        if (pomFile != null) {
            request.setPomFile(pomFile.toFile());
        } else {
            request.setModelSource(new StringModelSource(new String(xml, StandardCharsets.UTF_8)));
        }
        ModelBuilder builder = new DefaultModelBuilderFactory().newInstance();
        try {
            ModelBuildingResult phaseOne = builder.build(request);
            List<Dependency> assembledManagement = managed(phaseOne.getEffectiveModel()).stream()
                    .map(Dependency::clone)
                    .toList();
            ModelBuildingResult result = builder.build(request, phaseOne);
            Model effective = Objects.requireNonNull(result.getEffectiveModel(), "effective model");
            String childId = result.getModelIds().getFirst();
            return new EffectiveModel(
                    effective,
                    assembledManagement,
                    result.getRawModel(),
                    ancestors(result, reactor),
                    result.getActivePomProfiles(childId),
                    ancestorProfiles(result),
                    userProperties,
                    null,
                    jdk);
        } catch (ModelBuildingException e) {
            Model own = rawModel(xml);
            return new EffectiveModel(
                    own.clone(),
                    managed(own),
                    own,
                    List.of(),
                    List.of(),
                    Map.of(),
                    userProperties,
                    describe(e.getProblems()),
                    jdk);
        }
    }

    /**
     * {@code model} with the build's {@code -D} options set over its own properties: Maven's plugins
     * read a property from the command line before the POM, so every mapper that reads one does too.
     */
    private static Model withUserProperties(Model model, Properties userProperties) {
        for (String name : userProperties.stringPropertyNames()) {
            model.getProperties().setProperty(name, userProperties.getProperty(name));
        }
        return model;
    }

    /**
     * What Maven's {@code -D} space holds here: the JVM's system properties, plus the platform words
     * an OS-activated profile or os-maven-plugin would set for this host ({@code javafx.platform},
     * {@code os.detected.classifier}, …), so a classifier spelled with one reads the running host;
     * the Java version properties say {@code jdk}, the JDK the build is read as running on, as a
     * general-availability JDK of that line reports them ({@code java.version} {@code 21}).
     */
    static Properties systemProperties(int jdk) {
        Properties props = new Properties();
        props.putAll(System.getProperties());
        HostClassifiers.properties().forEach(props::putIfAbsent);
        String feature = Integer.toString(jdk);
        for (String key : List.of(
                "java.version",
                "java.specification.version",
                "java.vm.specification.version",
                "java.runtime.version",
                "java.vm.version")) {
            props.setProperty(key, feature);
        }
        props.setProperty("java.class.version", (jdk + 44) + ".0");
        return props;
    }

    /** The POM's own model, nothing inherited or interpolated. */
    static Model rawModel(byte[] xml) {
        PomParser.parseXml(xml);
        try {
            return new MavenXpp3Reader().read(new ByteArrayInputStream(xml), false);
        } catch (IOException | XmlPullParserException e) {
            throw new PomParseException("failed to parse POM: " + e.getMessage(), e);
        }
    }

    /** Lineage above the POM, nearest first; the super-POM (no artifactId) is not an ancestor. */
    private static List<Ancestor> ancestors(ModelBuildingResult result, @Nullable ReactorModelResolver reactor) {
        List<Ancestor> out = new ArrayList<>();
        List<String> ids = result.getModelIds();
        for (int i = 1; i < ids.size(); i++) {
            Model raw = result.getRawModel(ids.get(i));
            if (raw == null || raw.getArtifactId() == null) continue;
            String[] gav = ids.get(i).split(":", 3);
            if (gav.length < 3) continue;
            boolean inReactor = reactor != null && reactor.contains(ids.get(i));
            out.add(new Ancestor(gav[0], gav[1], gav[2], raw, inReactor, raw.getPomFile() != null));
        }
        return out;
    }

    /** Each ancestor's active profiles, nearest first; the super-POM has none worth naming. */
    private static Map<String, List<Profile>> ancestorProfiles(ModelBuildingResult result) {
        Map<String, List<Profile>> out = new LinkedHashMap<>();
        List<String> ids = result.getModelIds();
        for (int i = 1; i < ids.size(); i++) {
            List<Profile> active = result.getActivePomProfiles(ids.get(i));
            if (active != null && !active.isEmpty()) out.put(ids.get(i), List.copyOf(active));
        }
        return out;
    }

    private static String describe(List<ModelProblem> problems) {
        String text = problems.stream()
                .filter(p -> p.getSeverity() != ModelProblem.Severity.WARNING)
                .map(ModelProblem::getMessage)
                .distinct()
                .collect(Collectors.joining("; "));
        return text.isEmpty() ? "Maven could not build the effective model" : text;
    }

    // --- accessors ----------------------------------------------------------

    /** The effective model, or the raw one when {@link #failure()} is set. */
    Model model() {
        return model;
    }

    /** The build's {@code -D} option {@code name} ({@link MavenConfig}), or null when none sets it. */
    @Nullable
    String userProperty(String name) {
        return userProperties.getProperty(name);
    }

    /** The POM's own declarations, uninterpolated. */
    Model raw() {
        return raw;
    }

    List<Ancestor> ancestors() {
        return ancestors;
    }

    List<Profile> activeProfiles() {
        return activeProfiles;
    }

    /** The active profiles of each ancestor, nearest first, keyed by its {@code group:artifact:version}. */
    Map<String, List<Profile>> ancestorProfiles() {
        return ancestorProfiles;
    }

    @Nullable
    String failure() {
        return failure;
    }

    /** The Java feature release the build was read as running on: what its {@code <jdk>} activations saw. */
    int jdk() {
        return jdk;
    }

    boolean isActive(Profile profile) {
        return activeProfiles.stream().anyMatch(p -> Objects.equals(p.getId(), profile.getId()));
    }

    /**
     * The effective model's copy of one of this POM's profiles — the same declarations with
     * {@code ${...}} placeholders interpolated — or the raw profile when the model could not be
     * built. Profiles are never inherited, so the id is unique to this POM.
     */
    Profile interpolated(Profile raw) {
        return model.getProfiles().stream()
                .filter(p -> Objects.equals(p.getId(), raw.getId()))
                .findFirst()
                .orElse(raw);
    }

    /**
     * The nearest published ancestor: the parent a platform entry can name, since a lock reads the
     * entry from a repository. A sibling pom.xml of the reactor and a parent read off the disk
     * through {@code relativePath} are in none.
     */
    Optional<Ancestor> nearestExternal() {
        return ancestors.stream().filter(Ancestor::published).findFirst();
    }

    /** True when some published ancestor declares dependencyManagement of its own. */
    boolean externalChainManages() {
        return ancestors.stream().anyMatch(a -> a.published() && !a.managed().isEmpty());
    }

    /**
     * True when an ancestor's own {@code dependencyManagement} entry pins {@code key}: under Maven
     * such an entry beats every BOM import, so the version is the chain's, whatever a BOM says.
     */
    boolean chainManages(String key) {
        return managedBy(key).isPresent();
    }

    /** The nearest ancestor whose own dependencyManagement pins {@code key} (a management key). */
    Optional<Ancestor> managedBy(String key) {
        return Optional.ofNullable(pinnedBy.get(key));
    }

    /** The nearest ancestor whose own dependencyManagement imports a BOM. */
    Optional<Ancestor> importsBom() {
        return Optional.ofNullable(bomImporter);
    }

    /** The nearest ancestor that declares the dependency {@code key} itself. */
    Optional<Ancestor> declaredBy(String key) {
        return Optional.ofNullable(declaringAncestor.get(key));
    }

    static boolean isImport(Dependency d) {
        return "import".equalsIgnoreCase(d.getScope()) && "pom".equalsIgnoreCase(d.getType());
    }

    // --- dependencies and management ------------------------------------------

    /**
     * An effective dependency and where it came from. {@code own}: this POM declares it; {@code
     * versionManaged}: it declared no version and {@code source} supplied one. When not own,
     * {@code source} names the ancestor that declares it.
     */
    record Declared(Pom.Dep dep, String key, boolean own, boolean versionManaged, String source) {}

    /** Every effective dependency with a usable coordinate; a broken one is reported and skipped. */
    List<Declared> dependencies(ImportReport.Builder report) {
        Set<String> rawKeys = keys(raw.getDependencies());
        Set<String> rawVersionless = new HashSet<>();
        for (Dependency d : raw.getDependencies()) {
            if (d.getVersion() == null || d.getVersion().isBlank()) rawVersionless.add(key(d));
        }
        List<Declared> out = new ArrayList<>();
        for (Dependency d : model.getDependencies()) {
            if (d.getGroupId() == null || d.getArtifactId() == null) {
                report.error(d.getManagementKey() + ": no groupId or artifactId; skipped");
                continue;
            }
            String key = d.getManagementKey();
            boolean own = rawKeys.contains(key);
            boolean versionManaged = own && rawVersionless.contains(key) && PluginFacts.usable(d.getVersion()) != null;
            String source = own
                    ? (versionManaged ? managedSource(key) : "this POM")
                    : declaredBy(key).map(Ancestor::label).orElse("a parent");
            out.add(new Declared(toDep(d), key, own, versionManaged, source));
        }
        return out;
    }

    /** Who supplied the version of a dependency this POM declares without one. */
    private String managedSource(String key) {
        if (ownManaged().stream().anyMatch(m -> !isImport(m) && key.equals(key(m)))) {
            return "this POM's dependencyManagement";
        }
        Optional<Ancestor> pinned = managedBy(key);
        if (pinned.isPresent()) return pinned.get().label();
        if (ownManaged().stream().anyMatch(EffectiveModel::isImport)) return "a BOM imported by this POM";
        return importsBom().map(a -> "a BOM imported by " + a.label()).orElse("a parent");
    }

    /**
     * An inline {@code dependencyManagement} entry {@code [java.managed-dependencies]} carries: a pin no
     * declared dependency uses, or one with {@code <exclusions>}, which govern every edge onto the
     * module and not only a declared one's. {@code owner} labels the POM that wrote it ({@code this
     * POM}, or an ancestor's label); {@code reactorParent} is true when that ancestor is a sibling
     * pom.xml of the reactor, whose table a workspace import writes once on the root.
     */
    record InlinePin(Pom.Dep dep, String owner, boolean reactorParent) {}

    /**
     * How the flattened {@code dependencyManagement} reaches {@code jk.toml}: {@code platform} are
     * the BOM imports to write with their versions resolved; {@code parentPlatform} is the nearest
     * published parent when its chain manages versions of its own, so one {@code [platform]} entry
     * carries the whole inherited table; {@code inline} are the bare pins no declared dependency
     * uses and no platform entry carries, plus every entry with exclusions, which {@code
     * [java.managed-dependencies]} carries so they govern transitive versions and prune transitive edges
     * as they do under Maven. A pin of a parent read off the disk is inline too: no repository
     * serves that parent, so no platform entry can carry it. {@code parentBoms} are the BOMs the
     * published chain imports, at the versions this project gives them, and {@code own} the modules
     * whose version is this POM's or an unpublished parent's to say, not a platform's.
     */
    record Management(
            List<Pom.Dep> platform,
            @Nullable Ancestor parentPlatform,
            List<InlinePin> inline,
            List<Pom.Dep> parentBoms,
            Set<String> own) {}

    Management management(Set<String> usedKeys) {
        boolean parentCarries = externalChainManages();
        Set<String> ownKeys = keys(ownManaged());
        List<Pom.Dep> platform = new ArrayList<>();
        List<InlinePin> inline = new ArrayList<>();
        List<Pom.Dep> parentBoms = new ArrayList<>();
        Set<String> ownModules = new HashSet<>();
        for (Dependency m : assembledManagement) {
            String key = m.getManagementKey();
            boolean own = ownKeys.contains(key);
            Optional<Ancestor> owner = own ? Optional.empty() : (isImport(m) ? importsBom() : managedBy(key));
            boolean carriedByParent =
                    parentCarries && owner.isPresent() && owner.get().published();
            if (carriedByParent) {
                if (isImport(m)) parentBoms.add(toDep(m));
                continue;
            }
            if (!isImport(m)) ownModules.add(m.getGroupId() + ":" + m.getArtifactId());
            if (isImport(m)) {
                platform.add(toDep(m));
            } else if (!usedKeys.contains(key) || !m.getExclusions().isEmpty()) {
                String label = own ? "this POM" : owner.map(Ancestor::label).orElse("a parent");
                boolean reactorParent = !own && owner.map(Ancestor::inReactor).orElse(false);
                inline.add(new InlinePin(toDep(m), label, reactorParent));
            }
        }
        return new Management(
                platform, parentCarries ? nearestExternal().orElse(null) : null, inline, parentBoms, ownModules);
    }

    /**
     * True when a {@code [java.platform-dependencies]} entry {@code mgmt} writes, and a lock can read,
     * supplies the version of the dependency {@code key}, which this POM declares without one: a BOM
     * this POM or an ancestor imports at a version the import could resolve, or a published parent
     * chain carried as a platform entry. A version an inline {@code dependencyManagement} entry of
     * this POM, of a reactor parent or of a parent read off the disk supplies is not such a
     * platform's — no repository serves that entry — so the dependency keeps the version as written.
     * A BOM of the reactor itself reads as a platform here; the workspace pass, which knows the
     * reactor's POMs, takes back what one of them supplied ({@link ReactorManaged}).
     */
    boolean platformSupplies(String key, Management mgmt) {
        if (ownManaged().stream().anyMatch(m -> !isImport(m) && key.equals(key(m)))) return false;
        Ancestor parent = mgmt.parentPlatform();
        boolean publishedParent = parent != null && parent.published();
        Optional<Ancestor> inline = managedBy(key);
        if (inline.isPresent()) return inline.get().published() && publishedParent;
        return publishedParent || mgmt.platform().stream().anyMatch(bom -> PluginFacts.usable(bom.version()) != null);
    }

    /**
     * The effective {@code dependencyManagement} as a POM importing this one as a BOM receives it —
     * inherited, interpolated, its own imports flattened — as {@code group:artifact -> version}, the
     * first entry per module; an entry whose version is blank or still a placeholder is left out.
     */
    Map<String, String> managedTable() {
        Map<String, String> table = new LinkedHashMap<>();
        for (Dependency d : managed(model)) {
            String version = PluginFacts.usable(d.getVersion());
            if (version == null || d.getGroupId() == null || d.getArtifactId() == null) continue;
            table.putIfAbsent(d.getGroupId() + ":" + d.getArtifactId(), version);
        }
        return table;
    }

    /** The entries of {@link #managedTable} that exclude something, by {@code group:artifact}, the first per module. */
    Map<String, Pom.Dep> managedExclusions() {
        Map<String, Pom.Dep> out = new LinkedHashMap<>();
        Set<String> seen = new HashSet<>();
        for (Dependency d : managed(model)) {
            String module = d.getGroupId() + ":" + d.getArtifactId();
            if (isImport(d) || !seen.add(module) || d.getExclusions().isEmpty()) continue;
            out.put(module, toDep(d));
        }
        return out;
    }

    private List<Dependency> ownManaged() {
        return managed(raw);
    }

    /** A model's own {@code dependencyManagement} entries, empty without the section. */
    private static List<Dependency> managed(@Nullable Model model) {
        DependencyManagement dm = model == null ? null : model.getDependencyManagement();
        return dm == null ? List.of() : dm.getDependencies();
    }

    private Set<String> keys(List<Dependency> deps) {
        Set<String> keys = new HashSet<>();
        for (Dependency d : deps) keys.add(key(d));
        return keys;
    }

    /**
     * The management key of a raw declaration as the effective model spells it: {@code
     * ${project.*}} and property placeholders in the coordinate are filled the way Maven
     * interpolates the model, so {@code <groupId>${project.groupId}</groupId>} matches the
     * effective dependency it became.
     */
    private String key(Dependency d) {
        String classifier = interpolate(d.getClassifier());
        return interpolate(d.getGroupId()) + ":" + interpolate(d.getArtifactId()) + ":" + interpolate(d.getType())
                + (classifier == null ? "" : ":" + classifier);
    }

    private @Nullable String interpolate(@Nullable String value) {
        return value == null ? null : CiFriendlyVersions.interpolate(value, this::modelValue);
    }

    /**
     * What Maven's interpolation gives {@code ${name}} in this model: the project's coordinate
     * ({@code project.*}, or the {@code pom.*} spelling), its parent's, else a property.
     */
    private @Nullable String modelValue(String name) {
        String key = name.startsWith("pom.") ? "project." + name.substring("pom.".length()) : name;
        Parent parent = model.getParent() != null ? model.getParent() : raw.getParent();
        return switch (key) {
            case "project.groupId" ->
                model.getGroupId() != null || parent == null ? model.getGroupId() : parent.getGroupId();
            case "project.artifactId" -> model.getArtifactId();
            case "project.version" ->
                model.getVersion() != null || parent == null ? model.getVersion() : parent.getVersion();
            case "project.parent.groupId" -> parent == null ? null : parent.getGroupId();
            case "project.parent.artifactId" -> parent == null ? null : parent.getArtifactId();
            case "project.parent.version" -> parent == null ? null : parent.getVersion();
            default -> model.getProperties().getProperty(name);
        };
    }

    /** Maven's dependency as jk's POM record; the importer maps scopes and kinds from there. */
    static Pom.Dep toDep(Dependency d) {
        List<Pom.Dep.Exclusion> exclusions = new ArrayList<>();
        for (Exclusion e : d.getExclusions()) {
            exclusions.add(new Pom.Dep.Exclusion(e.getGroupId(), e.getArtifactId()));
        }
        return new Pom.Dep(
                d.getGroupId(),
                d.getArtifactId(),
                d.getVersion(),
                d.getScope(),
                d.isOptional(),
                d.getClassifier(),
                d.getType(),
                exclusions);
    }
}
