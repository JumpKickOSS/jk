// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.config.JavaTable;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.WorkspaceLoader;
import cc.jumpkick.config.WorkspaceModules;
import cc.jumpkick.gradle.GradleExporter;
import cc.jumpkick.host.Errors;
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
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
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
        Loaded loaded = load(dir, locks, ExportView::forMaven);
        List<String> paths = new ArrayList<>();
        List<String> contents = new ArrayList<>();
        List<String> notes = new ArrayList<>();

        Layout rootLayout = resolveLayout(dir, loaded.root());
        PomExporter.Result rootResult = PomExporter.export(loaded.root(), rootLayout, Map.of());
        paths.add(dir.resolve("pom.xml").toString());
        contents.add(rootResult.xml());
        addNotes(notes, "", rootResult.report());
        addUnbuilt(notes, "", dir, rootLayout);
        if (loaded.root().isWorkspaceRoot() && Files.isDirectory(dir.resolve("src"))) {
            notes.add("warning|src: Maven compiles nothing in a pom that lists modules; move the root's own sources"
                    + " to a member");
        }

        for (Map.Entry<Path, JkBuild> e : loaded.modules().entrySet()) {
            Layout layout = resolveLayout(e.getKey(), e.getValue());
            String member = relative(dir, e.getKey()) + ": ";
            PomExporter.Result r = PomExporter.export(
                    loaded.root(), e.getValue(), loaded.modules().values(), layout, Map.of());
            paths.add(e.getKey().resolve("pom.xml").toString());
            contents.add(r.xml());
            addNotes(notes, member, r.report());
            addUnbuilt(notes, member, e.getKey(), layout);
        }
        return new GeneratedFiles(null, paths, contents, notes);
    }

    /**
     * freeze lockfile versions for a scope into a Maven BOM POM.
     *
     * <p>Params: {@code scope}=main|test|all (default main); {@code out}=optional relative path
     * (default {@code target/<name>-bom.pom}).
     */
    private static GeneratedFiles exportBom(Path dir, Map<String, String> params, Locks locks) throws IOException {
        Loaded loaded = load(dir, locks, (view, locked) -> view);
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
        Loaded loaded = load(dir, locks, (view, locked) -> view);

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
        List<String> notes = new ArrayList<>();
        paths.add(dir.resolve("settings.gradle.kts").toString());
        contents.add(result.settings());
        for (Map.Entry<String, String> e : result.buildFiles().entrySet()) {
            paths.add(dir.resolve(e.getKey()).resolve("build.gradle.kts").toString());
            contents.add(e.getValue());
        }
        addNotes(notes, "", result.report());
        for (Map.Entry<String, Layout> e : layoutByRel.entrySet()) {
            String rel = e.getKey();
            addUnbuilt(notes, rel.isEmpty() ? "" : rel + ": ", dir.resolve(rel), e.getValue());
        }
        return new GeneratedFiles(null, paths, contents, notes);
    }

    private static String relative(Path root, Path dir) {
        return root.relativize(dir).toString().replace('\\', '/');
    }

    private record Loaded(JkBuild root, Map<Path, JkBuild> modules) {}

    /** The root and its members, each as {@link ExportView} writes it out, and as {@code tool} needs that. */
    private static Loaded load(Path dir, Locks locks, BiFunction<JkBuild, Map<String, String>, JkBuild> tool)
            throws IOException {
        Path toml = ManifestPaths.manifestIn(dir);
        if (!Files.exists(toml)) {
            throw new IOException("no jk.toml in " + dir);
        }
        JkBuild root = JkBuildParser.parse(toml);
        Map<Path, JkBuild> modules = root.isWorkspaceRoot() ? WorkspaceLoader.loadModules(dir, root) : Map.of();
        Workspace workspace = root.workspace();
        if (workspace != null && workspace.modules().stream().anyMatch(WorkspaceModules::isGlob)) {
            // A POM's <modules> names directories: the exported root lists what each glob selects.
            root = root.withWorkspace(
                    new Workspace(WorkspaceModules.expand(dir, workspace.modules()), workspace.dependencies()));
        }
        // A member the caller holds no lock for reads what the others pinned.
        Map<String, String> all = new LinkedHashMap<>(lockedVersions(dir, locks));
        for (Path moduleDir : modules.keySet()) lockedVersions(moduleDir, locks).forEach(all::putIfAbsent);
        Map<Path, JkBuild> views = new LinkedHashMap<>();
        for (Map.Entry<Path, JkBuild> e : modules.entrySet()) {
            Map<String, String> own = lockedVersions(e.getKey(), locks);
            Map<String, String> pins = own.isEmpty() ? all : own;
            JkBuild view = ExportView.of(
                    e.getKey(),
                    root,
                    e.getValue(),
                    modules.values(),
                    pins,
                    addsJupiter(e.getKey(), e.getValue(), locks));
            views.put(e.getKey(), tool.apply(view, pins));
        }
        JkBuild view = ExportView.of(dir, root, root, modules.values(), all, addsJupiter(dir, root, locks));
        return new Loaded(tool.apply(view, all), views);
    }

    private static boolean addsJupiter(Path dir, JkBuild build, Locks locks) {
        Lockfile lock = locks.of(dir);
        return lock != null && ClasspathResolver.addsJupiter(lock, build, dir);
    }

    private static Map<String, String> lockedVersions(Path dir, Locks locks) {
        Lockfile lock = locks.of(dir);
        Map<String, String> out = new LinkedHashMap<>();
        if (lock != null) for (Lockfile.Artifact a : lock.artifacts()) out.put(a.name(), a.version());
        return out;
    }

    private static Layout resolveLayout(Path dir, JkBuild build) {
        return SourceLayout.isSimpleLayout(build.project(), dir) ? Layout.SIMPLE : Layout.TRADITIONAL;
    }

    /**
     * Warns about what of {@code dir} neither tool is told of: a member another pack builds,
     * fixtures and other suites.
     */
    private static void addUnbuilt(List<String> notes, String member, Path dir, Layout layout) throws IOException {
        String pack = JavaTable.pack(ManifestPaths.manifestIn(dir));
        if (!pack.equals(JavaTable.NAME)) {
            notes.add("warning|" + member + "pack = \"" + pack + "\": what that pack builds dropped");
        }
        boolean simple = layout == Layout.SIMPLE;
        List<String> sets = new ArrayList<>(TestSuites.discover(dir, simple));
        sets.remove(TestSuites.DEFAULT);
        if (Files.isDirectory(dir.resolve("src/fixtures"))) sets.add("fixtures");
        // A plugin's own roots (Grails' grails-app): its build steps make sense of them, not the tool's compilers.
        for (PluginContributions.SourceRoot root :
                PluginContributions.sourceRoots(JkBuildParser.parse(ManifestPaths.manifestIn(dir)), dir)) {
            if (!root.generated() && !root.resource() && Files.isDirectory(dir.resolve(root.dir()))) {
                notes.add("warning|" + member + root.dir() + ": its sources dropped");
            }
        }
        for (String set : sets) {
            notes.add("warning|" + member + (simple && !set.equals("fixtures") ? set : "src/" + set)
                    + ": its sources dropped");
        }
    }

    private static void addNotes(List<String> notes, String member, ImportReport report) {
        for (ImportReport.Issue issue : report.issues()) {
            notes.add((issue.severity() == ImportReport.Severity.ERROR ? "error" : "warning") + "|" + member
                    + issue.message());
        }
    }
}
