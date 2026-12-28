// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.config.BuildLogicToml;
import cc.jumpkick.config.JavaTable;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.SnapshotQualifier;
import cc.jumpkick.config.WorkspaceLoader;
import cc.jumpkick.config.WorkspaceModules;
import cc.jumpkick.gradle.GradleExporter;
import cc.jumpkick.host.Errors;
import cc.jumpkick.layout.FixtureRoots;
import cc.jumpkick.layout.SourceLayout;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.lock.BomExporter;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Layout;
import cc.jumpkick.model.Workspace;
import cc.jumpkick.mvn.PomExporter;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.wire.protocol.GeneratedFiles;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.function.BiFunction;
import org.jspecify.annotations.Nullable;

/**
 * Engine-hosted full-model generators (thin-client contract): {@code jk export maven}/{@code
 * gradle} need the parsed root + every workspace module + merged locked versions, so content
 * generation runs engine-side; the client applies overwrite guards, writes the payloads, and owns
 * all console output.
 */
public final class GenerateOps {

    private GenerateOps() {}

    /** The tables that steer jk alone, or that jkd's core reads: neither export writes one. */
    private static final List<String> TABLES_UNWRITTEN = List.of(
            "uses",
            "config",
            "format",
            "guards",
            "release",
            "graph",
            "run",
            "dev",
            "audit",
            "java.install",
            "java.resolve",
            "java.deny",
            "java.cache",
            "java.m2",
            "java.forge",
            "java.jvm",
            "java.includes",
            "java.dokka",
            "java.format");

    /** Keys of jkd's core, or of jk alone, in a table whose other keys are written or warned of by name. */
    private static final List<String> KEYS_UNWRITTEN = List.of(
            "java.sources",
            "java.javadoc",
            "java.build.order-after",
            "java.build.lint",
            "java.build.cache-heavy-outputs",
            "java.native.metadata-repository",
            "test.workers",
            "test.serial-tags",
            "test.network",
            "test.coverage",
            "test.failures",
            "test.fast-method-budget",
            "test.cache",
            "test.idle-timeout",
            "test.tools",
            "test.guard-suites",
            "test.quarantine",
            "java.test.rerun-apart",
            "java.test.jdk",
            "java.test.failure-snapshot",
            "env.require",
            "env.inherit",
            "env.scope");

    private static final String UNCOMPILED = ": its sources dropped; the tests that use them will not compile";

    /** The lock of a directory's module, as the caller holds it; null when it has none. */
    @FunctionalInterface
    public interface Locks {
        @Nullable
        Lockfile of(Path dir);
    }

    public static GeneratedFiles generate(Path dir, @Nullable String kind, Map<String, String> params, Locks locks) {
        try {
            return switch (kind == null ? "" : kind) {
                case "export-maven" -> exportMaven(dir, locks);
                case "export-gradle" -> exportGradle(dir, locks);
                case "export-bom" -> exportBom(dir, params, locks);
                default -> GeneratedFiles.error("unknown generate kind: " + kind);
            };
        } catch (IOException | RuntimeException e) {
            return GeneratedFiles.error(Errors.text(e));
        }
    }

    private static GeneratedFiles exportMaven(Path dir, Locks locks) throws IOException {
        Loaded loaded = load(dir, locks, (view, pins) -> ExportView.forMaven(view, pins.versions()));
        List<String> paths = new ArrayList<>();
        List<String> contents = new ArrayList<>();
        Notes notes = new Notes(loaded);

        Layout rootLayout = resolveLayout(dir, loaded.root());
        PomExporter.Result rootResult = PomExporter.export(loaded.root(), rootLayout, Map.of());
        paths.add(dir.resolve("pom.xml").toString());
        contents.add(rootResult.xml());
        notes.add("", rootResult.report());
        addUnbuilt(notes, "", dir, rootLayout);
        if (loaded.root().isWorkspaceRoot() && Files.isDirectory(dir.resolve("src"))) {
            notes.warn(
                    "",
                    "src: Maven compiles nothing in a pom that lists modules; move the root's own sources"
                            + " to a member");
        }

        for (Map.Entry<Path, JkBuild> e : loaded.modules().entrySet()) {
            Layout layout = resolveLayout(e.getKey(), e.getValue());
            String member = relative(dir, e.getKey());
            PomExporter.Result r = PomExporter.export(
                    loaded.root(), e.getValue(), loaded.modules().values(), layout, Map.of());
            paths.add(e.getKey().resolve("pom.xml").toString());
            contents.add(r.xml());
            notes.add(member, r.report());
            addUnbuilt(notes, member, e.getKey(), layout);
        }
        return new GeneratedFiles(null, paths, contents, notes.lines());
    }

    /**
     * freeze lockfile versions for a scope into a Maven BOM POM.
     *
     * <p>Params: {@code scope}=main|test|all (default main); {@code out}=optional relative path
     * (default {@code target/<name>-bom.pom}).
     */
    private static GeneratedFiles exportBom(Path dir, Map<String, String> params, Locks locks) throws IOException {
        Loaded loaded = load(dir, locks, (view, pins) -> view);
        Lockfile lock = locks.of(dir);
        if (lock == null) {
            return GeneratedFiles.error("no jk-lock.toml; run jk lock before jk export bom");
        }
        String scopeName = params.getOrDefault("scope", "main");
        String xml = BomExporter.render(loaded.root(), lock, BomExporter.scopesFor(scopeName));
        String outRel = params.get("out");
        if (outRel == null || outRel.isBlank()) {
            String name = loaded.root().project().name();
            outRel = "target/" + name + "-bom.pom";
        }
        Path out = dir.resolve(outRel).normalize();
        if (!out.startsWith(dir.normalize())) {
            return GeneratedFiles.error("out path escapes project directory: " + outRel);
        }
        return new GeneratedFiles(
                null,
                List.of(out.toString()),
                List.of(xml),
                List.of("BOM scope=" + scopeName + " from " + ManifestPaths.LOCK));
    }

    private static GeneratedFiles exportGradle(Path dir, Locks locks) throws IOException {
        Loaded loaded = load(dir, locks, (view, pins) -> ExportView.forGradle(view, pins.byPlatform()));

        Map<String, JkBuild> byRel = new LinkedHashMap<>();
        Map<String, Layout> layoutByRel = new LinkedHashMap<>();
        layoutByRel.put("", resolveLayout(dir, loaded.root()));
        for (Map.Entry<Path, JkBuild> e : loaded.modules().entrySet()) {
            String rel = relative(dir, e.getKey());
            byRel.put(rel, e.getValue());
            layoutByRel.put(rel, resolveLayout(e.getKey(), e.getValue()));
        }
        GradleExporter.Result result = GradleExporter.export(loaded.root(), byRel, layoutByRel, Map.of());

        List<String> paths = new ArrayList<>();
        List<String> contents = new ArrayList<>();
        Notes notes = new Notes(loaded);
        paths.add(dir.resolve("settings.gradle.kts").toString());
        contents.add(result.settings());
        for (Map.Entry<String, String> e : result.buildFiles().entrySet()) {
            paths.add(dir.resolve(e.getKey()).resolve("build.gradle.kts").toString());
            contents.add(e.getValue());
        }
        notes.add("", result.report());
        for (Map.Entry<String, Layout> e : layoutByRel.entrySet()) {
            addUnbuilt(notes, e.getKey(), dir.resolve(e.getKey()), e.getValue());
        }
        return new GeneratedFiles(null, paths, contents, notes.lines());
    }

    private static String relative(Path root, Path dir) {
        return root.relativize(dir).toString().replace('\\', '/');
    }

    /** The root and members of an export, and {@code renamed}, why the root has another name than its manifest's. */
    private record Loaded(JkBuild root, Map<Path, JkBuild> modules, List<String> renamed) {}

    /**
     * What an export warns of, each line with the member it is about. A member does not repeat what the
     * root has said: that is a table of the root's, which it inherits.
     */
    private record Notes(List<String> lines, Set<String> ofRoot) {
        Notes(Loaded loaded) {
            this(new ArrayList<>(loaded.renamed()), new HashSet<>());
        }

        void warn(String member, String message) {
            if (member.isEmpty()) ofRoot.add(message);
            else if (ofRoot.contains(message)) return;
            lines.add("warning|" + (member.isEmpty() ? "" : member + ": ") + message);
        }

        void add(String member, ImportReport report) {
            for (ImportReport.Issue issue : report.issues()) warn(member, issue.message());
        }
    }

    /**
     * The root and its members at the versions their manifests declare, each as {@link ExportView}
     * writes it out, and as {@code tool} needs that.
     */
    private static Loaded load(Path dir, Locks locks, BiFunction<JkBuild, Pins, JkBuild> tool) throws IOException {
        Path toml = ManifestPaths.manifestIn(dir);
        if (!Files.exists(toml)) {
            throw new IOException("no jk.toml in " + dir);
        }
        try {
            return SnapshotQualifier.asDeclared(() -> loadDeclared(dir, toml, locks, tool));
        } catch (IOException | RuntimeException e) {
            throw e;
        } catch (Exception e) {
            throw new IllegalStateException(e);
        }
    }

    private static Loaded loadDeclared(Path dir, Path toml, Locks locks, BiFunction<JkBuild, Pins, JkBuild> tool)
            throws IOException {
        JkBuild declared = JkBuildParser.parse(toml);
        Loaded loaded = members(dir, declared);
        JkBuild root = loaded.root();
        Map<Path, JkBuild> modules = loaded.modules();
        Workspace workspace = root.workspace();
        if (workspace != null && workspace.modules().stream().anyMatch(WorkspaceModules::isGlob)) {
            // A POM's <modules> names directories: the exported root lists what each glob selects.
            root = root.withWorkspace(
                    new Workspace(WorkspaceModules.expand(dir, workspace.modules()), workspace.dependencies()));
        }
        // A member the caller holds no lock for reads what the others pinned.
        Pins all = Pins.of(dir, locks);
        for (Path moduleDir : modules.keySet()) all.fill(Pins.of(moduleDir, locks));
        Map<Path, JkBuild> views = new LinkedHashMap<>();
        for (Map.Entry<Path, JkBuild> e : modules.entrySet()) {
            Pins own = Pins.of(e.getKey(), locks);
            Pins pins = own.versions().isEmpty() ? all : own;
            JkBuild view = ExportView.of(
                    e.getKey(),
                    root,
                    e.getValue(),
                    modules.values(),
                    pins.versions(),
                    addsJupiter(e.getKey(), e.getValue(), locks));
            views.put(e.getKey(), tool.apply(view, pins));
        }
        JkBuild view = ExportView.of(dir, root, root, modules.values(), all.versions(), addsJupiter(dir, root, locks));
        return new Loaded(tool.apply(view, all), views, loaded.renamed());
    }

    /**
     * {@code root} and its members. A root that has no sources builds nothing, so jk lets a member
     * have its name; a reactor and a Gradle build know a project by its coordinate alone, and there
     * such a root is {@code <name>-parent}.
     */
    private static Loaded members(Path dir, JkBuild root) throws IOException {
        if (!root.isWorkspaceRoot()) return new Loaded(root, Map.of(), List.of());
        if (Files.isDirectory(dir.resolve("src"))) {
            return new Loaded(root, WorkspaceLoader.loadModules(dir, root), List.of());
        }
        String name = root.project().name();
        JkBuild parent = root.withProject(root.project().withName(name + "-parent"));
        Map<Path, JkBuild> modules = WorkspaceLoader.loadModules(dir, parent);
        boolean shared = modules.values().stream()
                .map(JkBuild::project)
                .anyMatch(p ->
                        p.name().equals(name) && p.group().equals(root.project().group()));
        if (!shared) return new Loaded(root, modules, List.of());
        return new Loaded(
                parent,
                modules,
                List.of("warning|name: " + name + " is a member's too; the root is written as " + name + "-parent"));
    }

    private static boolean addsJupiter(Path dir, JkBuild build, Locks locks) {
        Lockfile lock = locks.of(dir);
        return lock != null && ClasspathResolver.addsJupiter(lock, build, dir);
    }

    /**
     * What a lock pins: the version of each package id, and of each {@code group:artifact} a platform or
     * a managed pin gave its version, {@code byPlatform}.
     */
    private record Pins(Map<String, String> versions, Map<String, String> byPlatform) {

        static Pins of(Path dir, Locks locks) {
            Pins out = new Pins(new LinkedHashMap<>(), new TreeMap<>());
            Lockfile lock = locks.of(dir);
            if (lock == null) return out;
            for (Lockfile.Artifact a : lock.artifacts()) {
                out.versions.put(a.name(), a.version());
                if (a.pinnedBy() != null) out.byPlatform.put(a.moduleGroup() + ":" + a.moduleArtifact(), a.version());
            }
            return out;
        }

        /** Adds what {@code other} pins and these do not. */
        void fill(Pins other) {
            other.versions.forEach(versions::putIfAbsent);
            other.byPlatform.forEach(byPlatform::putIfAbsent);
        }
    }

    private static Layout resolveLayout(Path dir, JkBuild build) {
        return SourceLayout.isSimpleLayout(build.project(), dir) ? Layout.SIMPLE : Layout.TRADITIONAL;
    }

    /**
     * Warns about what of {@code dir} neither tool is told of: a member another pack builds,
     * fixtures and other suites, build logic, and the tables the model does not hold.
     */
    private static void addUnbuilt(Notes notes, String member, Path dir, Layout layout) throws IOException {
        Path manifest = ManifestPaths.manifestIn(dir);
        String pack = JavaTable.pack(manifest);
        if (!pack.equals(JavaTable.NAME)) {
            notes.warn(member, "pack = \"" + pack + "\": what that pack builds dropped");
        }
        List<String> own = new ArrayList<>();
        for (String table : JavaTable.written(manifest, TABLES_UNWRITTEN)) own.add("[" + table + "]");
        for (String key : JavaTable.written(manifest, KEYS_UNWRITTEN)) {
            int dot = key.lastIndexOf('.');
            own.add("[" + key.substring(0, dot) + "] " + key.substring(dot + 1));
        }
        if (!own.isEmpty()) notes.warn(member, String.join(", ", own) + ": jk's own, dropped");
        if (BuildLogicToml.resolve(dir).isPresent()) {
            notes.warn(member, "[java.build] logic: what the build scripts do dropped");
        }
        JkBuild build = JkBuildParser.parse(manifest);
        // A plugin's own roots (Grails' grails-app): its build steps make sense of them, not the tool's compilers.
        for (PluginContributions.SourceRoot root : PluginContributions.sourceRoots(build, dir)) {
            if (!root.generated() && !root.resource() && Files.isDirectory(dir.resolve(root.dir()))) {
                notes.warn(member, root.dir() + ": its sources dropped");
            }
        }
        boolean simple = layout == Layout.SIMPLE;
        for (String suite : TestSuites.discover(dir, simple)) {
            if (suite.equals(TestSuites.DEFAULT)) continue;
            notes.warn(member, (simple ? "" : "src/") + suite + ": its sources dropped");
        }
        FixtureRoots fixtures = FixtureRoots.of(build.build(), simple);
        if (fixtures == null) return;
        if (fixtures.declared()) {
            notes.warn(member, "[java.test] fixtures: " + fixtures.sources() + UNCOMPILED);
        } else if (Files.isDirectory(dir.resolve("src/fixtures"))) {
            notes.warn(member, "src/fixtures" + UNCOMPILED);
        }
    }
}
