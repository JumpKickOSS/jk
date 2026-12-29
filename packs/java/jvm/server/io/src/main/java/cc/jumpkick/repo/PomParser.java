// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static cc.jumpkick.host.DomXml.childElement;
import static cc.jumpkick.host.DomXml.childElements;
import static cc.jumpkick.host.DomXml.childText;

import cc.jumpkick.config.EnvValues;
import cc.jumpkick.host.DomXml;
import cc.jumpkick.host.Interned;
import cc.jumpkick.model.RepositorySpec;
import java.io.IOException;
import java.net.URI;
import java.net.URISyntaxException;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.jspecify.annotations.Nullable;
import org.w3c.dom.Document;
import org.w3c.dom.Element;

/**
 * Parses a single Maven POM with intra-POM property substitution. The profiles Maven activates in a
 * POM read from a repository ({@link PomProfiles}) are merged in as Maven merges them, ahead of the
 * parent and the BOMs, which are resolver-stage concerns. The document comes from {@link DomXml}, which owns jk's XXE posture.
 */
public final class PomParser {

    private PomParser() {}

    public static Pom parse(byte[] xml) {
        return parse(parseXml(xml));
    }

    public static Pom parse(String xml) {
        try {
            return parse(DomXml.parse(xml));
        } catch (IOException e) {
            throw unreadable(e);
        }
    }

    /**
     * The document behind a POM, for a caller that needs the raw DOM as well — {@code PomImporter}
     * reads constructs this parser drops (profiles, plugins, {@code <modules>}) and would otherwise
     * parse every POM twice.
     */
    public static Document parseXml(byte[] xml) {
        try {
            return DomXml.parse(xml);
        } catch (IOException e) {
            throw unreadable(e);
        }
    }

    // --- XML parsing -------------------------------------------------------

    private static PomParseException unreadable(IOException e) {
        return new PomParseException("failed to parse POM: " + e.getMessage(), e);
    }

    /** The POM in an already-parsed document. */
    public static Pom parse(Document doc) {
        Element project = doc.getDocumentElement();
        if (project == null || !"project".equals(project.getNodeName())) {
            throw new PomParseException(
                    "POM root element must be <project>, got: " + (project == null ? "<none>" : project.getNodeName()));
        }

        Pom.Parent parent = parseParent(project);

        String groupId = childText(project, "groupId");
        String artifactId = childText(project, "artifactId");
        String version = childText(project, "version");
        String packaging = childText(project, "packaging");
        if (packaging == null) packaging = "jar";

        if (artifactId == null) {
            throw new PomParseException("POM missing required <artifactId>");
        }

        // Inherit groupId / version from <parent> when absent.
        if (groupId == null && parent != null) groupId = parent.groupId();
        if (version == null && parent != null) version = parent.version();

        PomProfiles.Selection profiles = PomProfiles.select(project);
        Map<String, String> properties = new LinkedHashMap<>(parseProperties(project));
        for (Element profile : profiles.active()) properties.putAll(parseProperties(profile));

        Map<String, String> ctx = new LinkedHashMap<>(properties);
        putImplicitProperties(ctx, groupId, artifactId, version, packaging, parent);
        // A property of the parent's may have the same name, and comes first: the merge values these then.
        if (parent == null) putBareNames(ctx, groupId, artifactId, version, packaging, null);

        List<Pom.Dep> deps = parseDependencies(childElement(project, "dependencies"), ctx);
        List<Pom.Dep> managed = parseDependencies(management(project), ctx);
        // What a child inherits keeps every property as written, for the child's own context.
        List<Pom.Dep> inheritable = parseDependencies(management(project), Map.of());
        for (Element profile : profiles.active()) {
            deps = overlay(deps, parseDependencies(childElement(profile, "dependencies"), ctx));
            managed = overlay(managed, parseDependencies(management(profile), ctx));
            inheritable = overlay(inheritable, parseDependencies(management(profile), Map.of()));
        }

        String gav = substituteOrNull(groupId, ctx) + ":" + substitute(artifactId, ctx) + ":"
                + substituteOrNull(version, ctx);
        return new Pom(
                substituteOrNull(groupId, ctx),
                substitute(artifactId, ctx),
                substituteOrNull(version, ctx),
                substitute(packaging, ctx),
                parent,
                properties,
                deps,
                managed,
                parseRelocation(project, ctx),
                parseRepositories(project, profiles.active(), ctx, gav),
                inheritable.equals(managed) ? managed : inheritable,
                parseLicenses(project, ctx),
                unreadProfiles(profiles.unjudged(), ctx, gav));
    }

    private static @Nullable Element management(Element of) {
        return childElement(childElement(of, "dependencyManagement"), "dependencies");
    }

    /** {@code base} with a profile's entries over it: one with the same key is replaced where it stands. */
    private static List<Pom.Dep> overlay(List<Pom.Dep> base, List<Pom.Dep> profile) {
        if (profile.isEmpty()) return base;
        Map<String, Pom.Dep> byKey = new LinkedHashMap<>();
        for (Pom.Dep dep : base) byKey.put(EffectivePomBuilder.depKey(dep), dep);
        for (Pom.Dep dep : profile) byKey.put(EffectivePomBuilder.depKey(dep), dep);
        return new ArrayList<>(byKey.values());
    }

    /**
     * The profiles left out for an activation machines answer differently, when Maven would take a
     * dependency from it on some of them: a consumer has to declare that one itself.
     */
    private static List<Pom.UnreadProfile> unreadProfiles(List<Element> unjudged, Map<String, String> ctx, String gav) {
        List<Pom.UnreadProfile> out = new ArrayList<>();
        for (Element profile : unjudged) {
            List<String> brings = new ArrayList<>();
            for (Pom.Dep dep : parseDependencies(childElement(profile, "dependencies"), ctx)) {
                String scope = dep.scope();
                boolean followed = scope == null || scope.equals("compile") || scope.equals("runtime");
                if (followed && !dep.optional()) brings.add(dep.module());
            }
            if (brings.isEmpty()) continue;
            String id = childText(profile, "id");
            out.add(new Pom.UnreadProfile(gav, id == null ? "default" : id, brings));
        }
        return out;
    }

    /** {@code <licenses><license><name/><url/></license></licenses>}, properties substituted. */
    private static List<Pom.License> parseLicenses(Element project, Map<String, String> ctx) {
        Element licenses = childElement(project, "licenses");
        if (licenses == null) return List.of();
        List<Pom.License> out = new ArrayList<>();
        for (Element license : childElements(licenses, "license")) {
            String name = childText(license, "name");
            String url = childText(license, "url");
            if (name == null && url == null) continue;
            out.add(new Pom.License(
                    name == null ? null : substitute(name, ctx), url == null ? null : substitute(url, ctx)));
        }
        return out;
    }

    static void putImplicitProperties(
            Map<String, String> ctx,
            @Nullable String groupId,
            String artifactId,
            @Nullable String version,
            String packaging,
            Pom.@Nullable Parent parent) {
        for (String prefix : List.of("project.", "pom.")) {
            if (groupId != null) ctx.put(Interned.of(prefix + "groupId"), Interned.of(groupId));
            ctx.put(Interned.of(prefix + "artifactId"), Interned.of(artifactId));
            if (version != null) ctx.put(Interned.of(prefix + "version"), Interned.of(version));
            ctx.put(Interned.of(prefix + "packaging"), Interned.of(packaging));
        }
        if (parent == null) return;
        for (String prefix : List.of("project.parent.", "pom.parent.")) {
            ctx.put(Interned.of(prefix + "groupId"), Interned.of(parent.groupId()));
            ctx.put(Interned.of(prefix + "artifactId"), Interned.of(parent.artifactId()));
            ctx.put(Interned.of(prefix + "version"), Interned.of(parent.version()));
        }
    }

    /**
     * The names old POMs write without a prefix ({@code ${version}}, {@code ${parent.version}}), which
     * Maven looks up in the model last of all: a property of the same name, the parent chain's too,
     * comes first. They are for valuing a POM's own fields and are no property a child inherits.
     */
    static void putBareNames(
            Map<String, String> ctx,
            @Nullable String groupId,
            String artifactId,
            @Nullable String version,
            String packaging,
            Pom.@Nullable Parent parent) {
        if (groupId != null) ctx.putIfAbsent("groupId", groupId);
        ctx.putIfAbsent("artifactId", artifactId);
        if (version != null) ctx.putIfAbsent("version", version);
        ctx.putIfAbsent("packaging", packaging);
        if (parent == null) return;
        ctx.putIfAbsent("parent.groupId", parent.groupId());
        ctx.putIfAbsent("parent.artifactId", parent.artifactId());
        ctx.putIfAbsent("parent.version", parent.version());
    }

    /**
     * The POM's own {@code <repositories>}: the top-level list plus those of its active profiles.
     * Central is left out, an {@code <id>} defaults to the URL, and the {@code <releases>} / {@code
     * <snapshots>} policies ride along. A URL that names a property this POM does not define is kept
     * as written: the effective model values it with the parent chain's properties, or drops it.
     */
    private static List<Pom.Repository> parseRepositories(
            Element project, List<Element> profiles, Map<String, String> ctx, String gav) {
        List<Pom.Repository> out = new ArrayList<>();
        addRepositories(childElement(project, "repositories"), ctx, gav, out);
        for (Element profile : profiles) addRepositories(childElement(profile, "repositories"), ctx, gav, out);
        return out;
    }

    private static void addRepositories(
            @Nullable Element repositories, Map<String, String> ctx, String gav, List<Pom.Repository> out) {
        if (repositories == null) return;
        for (Element repository : childElements(repositories, "repository")) {
            String url = substituteOrNull(childText(repository, "url"), ctx);
            if (url == null || url.isBlank() || isCentral(url.trim())) continue;
            boolean releases = policyEnabled(childElement(repository, "releases"));
            boolean snapshots = policyEnabled(childElement(repository, "snapshots"));
            if (!releases && !snapshots) continue;
            String id = childText(repository, "id");
            out.add(new Pom.Repository(
                    id == null || id.isBlank() ? url.trim() : id.trim(), url.trim(), gav, releases, snapshots));
        }
    }

    /** {@code <releases>} / {@code <snapshots>}: {@code <enabled>} as written, on when the element is absent. */
    private static boolean policyEnabled(@Nullable Element policy) {
        return policy == null
                || EnvValues.parseBool(childText(policy, "enabled")).orElse(true);
    }

    /** Maven Central is in every group already. */
    static boolean isCentral(String url) {
        try {
            String host = new URI(url).getHost();
            return host != null
                    && host.equalsIgnoreCase(RepositorySpec.MAVEN_CENTRAL.url().getHost());
        } catch (URISyntaxException e) {
            return false;
        }
    }

    /** {@code <distributionManagement><relocation>} — absent for all but renamed artifacts. */
    private static Pom.@Nullable Relocation parseRelocation(Element project, Map<String, String> ctx) {
        Element rel = childElement(childElement(project, "distributionManagement"), "relocation");
        if (rel == null) return null;
        return new Pom.Relocation(
                substituteOrNull(childText(rel, "groupId"), ctx),
                substituteOrNull(childText(rel, "artifactId"), ctx),
                substituteOrNull(childText(rel, "version"), ctx),
                substituteOrNull(childText(rel, "message"), ctx));
    }

    private static Pom.@Nullable Parent parseParent(Element project) {
        Element parent = childElement(project, "parent");
        if (parent == null) return null;
        String g = Interned.of(required(parent, "groupId", "<parent>"));
        String a = Interned.of(required(parent, "artifactId", "<parent>"));
        String v = Interned.of(required(parent, "version", "<parent>"));
        return new Pom.Parent(g, a, v);
    }

    private static Map<String, String> parseProperties(Element project) {
        Element propsElement = childElement(project, "properties");
        if (propsElement == null) return Map.of();
        Map<String, String> props = new LinkedHashMap<>();
        for (Element child : childElements(propsElement)) {
            props.put(
                    Interned.of(child.getNodeName()),
                    Interned.of(child.getTextContent().trim()));
        }
        return props;
    }

    private static List<Pom.Dep> parseDependencies(@Nullable Element deps, Map<String, String> ctx) {
        if (deps == null) return List.of();
        List<Pom.Dep> result = new ArrayList<>();
        for (Element dep : childElements(deps, "dependency")) {
            String g = required(dep, "groupId", "<dependency>");
            String a = required(dep, "artifactId", "<dependency>");
            String v = childText(dep, "version");
            String scope = childText(dep, "scope");
            String optionalStr = childText(dep, "optional");
            String classifier = childText(dep, "classifier");
            String type = childText(dep, "type");

            List<Pom.Dep.Exclusion> exclusions = parseExclusions(childElement(dep, "exclusions"), ctx);
            result.add(new Pom.Dep(
                    Interned.of(substitute(g, ctx)),
                    Interned.of(substitute(a, ctx)),
                    Interned.ofNullable(substituteOrNull(v, ctx)),
                    Interned.ofNullable(substituteOrNull(scope, ctx)),
                    substituteOrNull(optionalStr, ctx),
                    Interned.ofNullable(substituteOrNull(classifier, ctx)),
                    Interned.ofNullable(substituteOrNull(type, ctx)),
                    exclusions));
        }
        return result;
    }

    /** An exclusion that names one side only excludes nothing, as in Maven, which matches both. */
    private static List<Pom.Dep.Exclusion> parseExclusions(@Nullable Element exclusions, Map<String, String> ctx) {
        if (exclusions == null) return List.of();
        List<Pom.Dep.Exclusion> result = new ArrayList<>();
        for (Element e : childElements(exclusions, "exclusion")) {
            String groupId = childText(e, "groupId");
            String artifactId = childText(e, "artifactId");
            if (groupId == null || artifactId == null) continue;
            result.add(new Pom.Dep.Exclusion(
                    Interned.of(substitute(groupId, ctx)), Interned.of(substitute(artifactId, ctx))));
        }
        return result;
    }

    // --- substitution ------------------------------------------------------

    private static String substitute(String raw, Map<String, String> ctx) {
        return Objects.requireNonNull(substituteOrNull(raw, ctx));
    }

    private static @Nullable String substituteOrNull(@Nullable String raw, Map<String, String> ctx) {
        return PomInterpolation.interpolate(raw, ctx);
    }

    // --- DOM helpers -------------------------------------------------------

    private static String required(Element parent, String name, String contextLabel) {
        String value = childText(parent, name);
        if (value == null) {
            throw new PomParseException(contextLabel + " missing required <" + name + ">");
        }
        return value;
    }
}
