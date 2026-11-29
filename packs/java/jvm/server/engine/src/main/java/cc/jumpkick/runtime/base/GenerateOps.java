// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.WorkspaceLoader;
import cc.jumpkick.config.WorkspaceModules;
import cc.jumpkick.gradle.GradleExporter;
import cc.jumpkick.host.Errors;
import cc.jumpkick.layout.SourceLayout;
import cc.jumpkick.lock.BomExporter;
import cc.jumpkick.lock.LockPaths;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.lock.MemberRows;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Layout;
import cc.jumpkick.model.Workspace;
import cc.jumpkick.mvn.PomExporter;
import cc.jumpkick.wire.protocol.GeneratedFiles;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * Engine-hosted full-model generators (thin-client contract): {@code jk export maven}/{@code
 * gradle} need the parsed root + every workspace module + merged locked versions, so content
 * generation runs engine-side; the client applies overwrite guards, writes the payloads, and owns
 * all console output.
 */
public final class GenerateOps {

    private GenerateOps() {}

    public static GeneratedFiles generate(Path dir, @Nullable String kind) {
        return generate(dir, kind, Map.of());
    }

    public static GeneratedFiles generate(Path dir, @Nullable String kind, Map<String, String> params) {
        return generate(dir, kind, params, Locks.ON_DISK);
    }

    /**
     * Where the generators read a directory's lock: {@link #ON_DISK} is its {@code jk-lock.toml}
     * (a workspace member's partition of the root's); another caller hands the lock it holds
     * (jkd's Java pack: the member's lock jkd sent). {@code null}: the directory has none.
     */
    @FunctionalInterface
    public interface Locks {
        Locks ON_DISK = dir -> {
            Path lock = LockPaths.lockFile(dir);
            return Files.isRegularFile(lock) ? MemberRows.view(LockfileReader.read(lock), lock, dir) : null;
        };

        @Nullable
        Lockfile of(Path dir) throws IOException;
    }

    /** As {@link #generate(Path, String, Map)}, each directory's lock from {@code locks}. */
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
        Loaded loaded = load(dir, locks);
        List<String> paths = new ArrayList<>();
        List<String> contents = new ArrayList<>();
        List<String> notes = new ArrayList<>();

        PomExporter.Result rootResult =
                PomExporter.export(loaded.root(), resolveLayout(dir, loaded.root()), loaded.locked());
        paths.add(dir.resolve("pom.xml").toString());
        contents.add(rootResult.xml());
        addNotes(notes, rootResult.report());

        for (Map.Entry<Path, JkBuild> e : loaded.modules().entrySet()) {
            Map<String, String> moduleLocked = lockedVersions(e.getKey(), locks);
            PomExporter.Result r = PomExporter.export(
                    loaded.root(),
                    e.getValue(),
                    loaded.modules().values(),
                    resolveLayout(e.getKey(), e.getValue()),
                    moduleLocked.isEmpty() ? loaded.locked() : moduleLocked);
            paths.add(e.getKey().resolve("pom.xml").toString());
            contents.add(r.xml());
            addNotes(notes, r.report());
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
        Loaded loaded = load(dir, locks);
        Path lockPath = LockPaths.lockFile(dir);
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
                List.of("BOM scope=" + scopeName + " from " + lockPath.getFileName()));
    }

    private static GeneratedFiles exportGradle(Path dir, Locks locks) throws IOException {
        Loaded loaded = load(dir, locks);

        Map<String, JkBuild> byRel = new LinkedHashMap<>();
        Map<String, Layout> layoutByRel = new LinkedHashMap<>();
        layoutByRel.put("", resolveLayout(dir, loaded.root()));
        for (Map.Entry<Path, JkBuild> e : loaded.modules().entrySet()) {
            String rel = dir.relativize(e.getKey()).toString().replace('\\', '/');
            if (rel.isBlank()) continue;
            byRel.put(rel, e.getValue());
            layoutByRel.put(rel, resolveLayout(e.getKey(), e.getValue()));
        }
        GradleExporter.Result result = GradleExporter.export(loaded.root(), byRel, layoutByRel, loaded.locked());

        List<String> paths = new ArrayList<>();
        List<String> contents = new ArrayList<>();
        List<String> notes = new ArrayList<>();
        paths.add(dir.resolve("settings.gradle.kts").toString());
        contents.add(result.settings());
        for (Map.Entry<String, String> e : result.buildFiles().entrySet()) {
            paths.add(dir.resolve(e.getKey()).resolve("build.gradle.kts").toString());
            contents.add(e.getValue());
        }
        addNotes(notes, result.report());
        return new GeneratedFiles(null, paths, contents, notes);
    }

    private record Loaded(JkBuild root, Map<Path, JkBuild> modules, Map<String, String> locked) {}

    /** The export view: parsed root (+ workspace modules) and merged locked versions. */
    private static Loaded load(Path dir, Locks locks) throws IOException {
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
        Map<String, String> locked = new LinkedHashMap<>(lockedVersions(dir, locks));
        for (Path moduleDir : modules.keySet()) {
            lockedVersions(moduleDir, locks).forEach(locked::putIfAbsent);
        }
        return new Loaded(root, modules, locked);
    }

    private static Map<String, String> lockedVersions(Path dir, Locks locks) {
        try {
            Lockfile lf = locks == Locks.ON_DISK ? rawOnDisk(dir) : locks.of(dir);
            if (lf == null) return Map.of();
            Map<String, String> out = new LinkedHashMap<>();
            for (Lockfile.Artifact a : lf.artifacts()) {
                if (a.version() != null && !a.version().isBlank()) out.put(a.name(), a.version());
            }
            return out;
        } catch (Exception e) {
            return Map.of(); // corrupt/unreadable lock — fall back to declared selectors
        }
    }

    /** A directory's own jk-lock.toml as written (every member's rows), or null. */
    private static @Nullable Lockfile rawOnDisk(Path dir) throws IOException {
        Path lock = LockPaths.lockFile(dir);
        return Files.isRegularFile(lock) ? LockfileReader.read(lock) : null;
    }

    private static Layout resolveLayout(Path dir, JkBuild build) {
        return SourceLayout.isSimpleLayout(build.project(), dir) ? Layout.SIMPLE : Layout.TRADITIONAL;
    }

    private static void addNotes(List<String> notes, ImportReport report) {
        for (ImportReport.Issue issue : report.issues()) {
            notes.add((issue.severity() == ImportReport.Severity.ERROR ? "error" : "warning") + "|" + issue.message());
        }
    }
}
