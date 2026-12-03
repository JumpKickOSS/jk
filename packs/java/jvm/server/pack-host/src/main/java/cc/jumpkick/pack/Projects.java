// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.compat.ImportProgress;
import cc.jumpkick.compat.ProjectImport;
import cc.jumpkick.compat.ToolProvisioning;
import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.ManifestOverlay;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.engine.runtime.NewProjectOps;
import cc.jumpkick.giter8.Giter8TemplateIndex;
import cc.jumpkick.giter8.TemplateLint;
import cc.jumpkick.giter8.TemplateSpec;
import cc.jumpkick.gradle.GradleAndroid;
import cc.jumpkick.gradle.GradleBuildImport;
import cc.jumpkick.gradle.GradleModelQuery;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.Processes;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.mvn.PomImporter;
import cc.jumpkick.scaffold.NewGroupGuess;
import java.io.IOException;
import java.net.URISyntaxException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.Callable;

/**
 * The project/* family: starting a project from a template ({@code project/templates},
 * {@code project/new}, {@code project/lint}) and importing a Maven or Gradle build
 * ({@code project/import}), all through jk's own code: {@link NewProjectOps} renders the Giter8
 * template and applies jk's finishing (the seeded {@code .gitignore}, a member's inherited keys
 * dropped), {@link TemplateLint} is the catalogue lint, {@link ProjectImport} the importer.
 *
 * <p>jk's code writes jk's flat {@code jk.toml}; every manifest it writes is then put through the
 * pack's own rewriter ({@code jk-manifest-rewrite}, Go, beside the pack's {@code lib/} in
 * {@code bin/}), the same one that moves a jk tree to jkd's format, so what lands is jkd's format
 * and a template written for jk keeps working. A member made inside a jkd workspace reads its root
 * through {@link ManifestTranslation}, as every other request does.
 */
final class Projects {

    /** The system property naming the rewriter, for a pack laid out otherwise. */
    static final String REWRITER_PROPERTY = "jk.pack.rewriter";

    private final Resolutions resolutions;

    Projects(Resolutions resolutions) {
        this.resolutions = resolutions;
    }

    /** A request's body. */
    interface Body {
        Map<String, Object> run() throws Exception;
    }

    /**
     * {@code body}, with what jk's code throws for a request it refuses (an unknown template, an
     * occupied directory, a source it cannot read) answered as its message alone.
     */
    static Map<String, Object> plain(Body body) throws Exception {
        try {
            return body.run();
        } catch (IllegalArgumentException | IllegalStateException | IOException e) {
            String m = e.getMessage();
            throw new Rpc.Failure(Rpc.REQUEST_FAILED, m == null || m.isBlank() ? e.toString() : m);
        }
    }

    // ---- templates ----

    /** project/templates: every template jk's index finds (shipped, catalogue, local), filtered by {@code lang}. */
    Map<String, Object> templates(Map<String, Object> p) {
        String lang = J.str(p, "lang");
        String dir = J.str(p, "dir");
        List<Path> roots = dir == null
                ? Giter8TemplateIndex.defaultSearchRoots(List.of())
                : Giter8TemplateIndex.searchRoots(Path.of(dir));
        List<Object> out = new ArrayList<>();
        for (TemplateSpec t : Giter8TemplateIndex.picker(roots)) {
            if (lang != null && !lang.isBlank() && !t.language().equalsIgnoreCase(lang)) continue;
            out.add(J.obj(
                    "id", t.id(),
                    "name", t.name(),
                    "language", t.language(),
                    "description", t.description(),
                    "layouts", new ArrayList<Object>(t.layouts()),
                    "source", t.source()));
        }
        return J.obj("templates", out);
    }

    /** project/lint: jk's catalogue lint over the templates under {@code paths} (default the directory). */
    Map<String, Object> lint(Map<String, Object> p) {
        Path base = Path.of(J.str(p, "dir", "."));
        TemplateLint.Result r = TemplateLint.run(base, J.strs(p, "paths"));
        return J.obj("checked", r.checked(), "failures", new ArrayList<Object>(r.failures()));
    }

    /**
     * project/new: render the template into {@code target} with jk's {@link NewProjectOps}, then
     * move each manifest written to jkd's format. A dry run renders into scratch and answers the
     * files and the manifest it would write. {@code standalone} false makes a member of the
     * workspace above: the root's identity is read through the translation, so the keys the member
     * inherits are left out as jk leaves them; jkd lists it in the root's {@code members}.
     */
    Map<String, Object> create(Map<String, Object> p) throws Exception {
        String target = J.str(p, "target");
        if (target == null || target.isBlank()) throw new IllegalArgumentException("project/new: target is required");
        Path dir = Path.of(target).toAbsolutePath().normalize();
        Path parent = dir.getParent() == null ? dir : dir.getParent();
        Map<String, String> params = new LinkedHashMap<>();
        J.map(p, "params").forEach((k, v) -> params.put(k, String.valueOf(v)));
        String name = J.str(p, "name");
        if (name == null || name.isBlank()) name = params.getOrDefault("name", String.valueOf(dir.getFileName()));
        params.putIfAbsent("name", name);
        // The version a template pins JumpKick's own artifacts at (the starter guard packs, which
        // this pack ships: GuardPins): the release this pack is, not the Java tree it was built from.
        params.putIfAbsent("jk_version", PackHostMain.VERSION);
        // And what only a release publishes (the plugin SDK the plugin template builds against):
        // the same release, asked of no site. The Java tree's own version is a -SNAPSHOT that no
        // repository serves, and jk's lookup of the newest release reads the Java-only jk's site.
        params.putIfAbsent("jk_release", PackHostMain.VERSION);
        boolean standalone = J.bool(p, "standalone");
        String group = params.get("group");
        if ((group == null || group.isBlank()) && standalone) {
            // As jk new: a project of its own takes its group from the git user's email (GitHub's
            // io.github.<user>, a domain reversed), else com.example; a member inherits its root's.
            String home = System.getProperty("user.home");
            group = NewGroupGuess.guess(parent, home == null ? null : Path.of(home));
            params.put("group", group);
        }
        if (group != null && !group.isBlank()) {
            params.putIfAbsent("organization", group);
            params.putIfAbsent("package", group);
        }
        String template = J.str(p, "template");
        NewProjectOps.Request req = new NewProjectOps.Request(
                name,
                parent.toString(),
                group,
                J.str(p, "lang"),
                J.str(p, "layout"),
                template,
                standalone,
                params,
                true,
                dir.toString(),
                J.str(p, "dir", parent.toString()),
                null);
        Map<Path, String> root = standalone ? Map.of() : rootFlat(dir);
        if (J.bool(p, "dryRun")) {
            NewProjectOps.Preview pv =
                    offlineByPack(() -> ManifestOverlay.reading(root, () -> NewProjectOps.preview(req)));
            return J.obj(
                    "dir", pv.path(),
                    "template", pv.template(),
                    "files", new ArrayList<Object>(pv.files()),
                    "manifest", rewriteText(pv.manifest()));
        }
        NewProjectOps.Result r = offlineByPack(() -> ManifestOverlay.reading(root, () -> NewProjectOps.create(req)));
        Path made = r.path();
        try {
            rewrite(made);
        } catch (IOException | RuntimeException e) {
            throw new IOException(
                    "the template " + (template == null ? "app" : template)
                            + " rendered a jk.toml jkd's format cannot take (" + e.getMessage() + "); the files are in "
                            + made,
                    e);
        }
        List<String> written = new ArrayList<>();
        PathUtil.forEachRegularFile(
                made, (f, attrs) -> written.add(made.relativize(f).toString().replace('\\', '/')));
        written.sort(null);
        List<Object> files = new ArrayList<>(written);
        return J.obj("dir", made.toString(), "template", template == null ? "app" : template, "files", files);
    }

    /**
     * {@code body}, under an offline session when the pack is offline ({@link
     * Resolutions#OFFLINE_ENV}): a template's {@code maven()} defaults (the newest Quarkus BOM) then
     * ask no repository, and the render fails saying the network is needed, as every other request
     * of an offline pack keeps to this machine.
     */
    static <T> T offlineByPack(Callable<T> body) throws Exception {
        Session s = SessionContext.current();
        if (!Resolutions.offlineByEnv() || s.config().offlineOr(false)) return body.call();
        return SessionContext.where(s.withConfig(s.config().withOffline(true)), body);
    }

    /**
     * The flat text of the nearest manifest above {@code dir} (the root a member joins), keyed by
     * its path, for jk's scaffold to read; empty when there is none or it does not translate.
     */
    static Map<Path, String> rootFlat(Path dir) {
        for (Path d = dir.getParent(); d != null; d = d.getParent()) {
            Path toml = d.resolve(ManifestNames.MANIFEST);
            if (!Files.isRegularFile(toml)) continue;
            try {
                String text = Files.readString(toml, StandardCharsets.UTF_8);
                return Map.of(toml, ManifestTranslation.toFlat(text, JavaWorkspace.lockFile(d) != null));
            } catch (IOException | RuntimeException e) {
                return Map.of();
            }
        }
        return Map.of();
    }

    // ---- import ----

    /**
     * project/import: jk's importer ({@link ProjectImport#run}) on a {@code pom.xml} or a Gradle
     * build, then every manifest it wrote moved to jkd's format. A POM's parents and BOMs resolve
     * through jkd's fetch (the solve's repositories); a Gradle build is evaluated by a Gradle jk
     * provisions, as jk's import does. The pins are not raised against a solve here: the first
     * build's solve settles them.
     */
    Map<String, Object> importBuild(Map<String, Object> p) throws Exception {
        String sourceText = J.str(p, "source");
        if (sourceText == null || sourceText.isBlank())
            throw new IllegalArgumentException("project/import: source is required");
        Path source = Path.of(sourceText).toAbsolutePath().normalize();
        Path projectDir = source.getParent();
        String outText = J.str(p, "out");
        Path out = outText == null || outText.isBlank()
                ? projectDir.resolve(ManifestNames.MANIFEST)
                : Path.of(outText).toAbsolutePath().normalize();
        boolean dryRun = J.bool(p, "dryRun");
        // Android is not built by this release: a project the scripts certainly apply it to is refused
        // before Gradle is fetched or evaluated; the rest is Gradle's model to say (GradleAndroid).
        String sourceName =
                source.getFileName() == null ? "" : source.getFileName().toString();
        if (sourceName.startsWith("build.gradle") || sourceName.startsWith("settings.gradle")) {
            String android = GradleAndroid.appliedRefusal(projectDir);
            // Nothing was written: no "wrote" list (J.obj leaves an empty one out).
            if (android != null) return J.obj("exit", 1, "error", android);
        }
        Cas cas = JkStores.storeCas();
        JkBuild none = JkBuildParser.parseLocal(
                "name = \"import\"\nversion = \"0.0.0\"\n", projectDir.resolve(ManifestNames.MANIFEST));
        PomImporter poms =
                new PomImporter(resolutions.repositories(none, cas), cas).activeProfiles(J.strs(p, "profiles"));
        Path tmp = JkDirs.tmp();
        // Gradle's distribution comes through jkd (ToolDownloads), and Gradle keeps its caches and
        // daemon logs under this host's user home (HOME, as jkd gave it), not the account's.
        Files.createDirectories(tmp);
        Path downloads = Files.createTempDirectory(tmp, "jk-tool-download-");
        GradleBuildImport gradle = GradleBuildImport.withModel(GradleModelQuery.provisioning(
                JkDirs.tools(),
                JkdHttp.http(),
                ToolProvisioning.Policy.DEFAULT,
                tmp,
                new ToolDownloads(resolutions.jkd(), downloads),
                gradleUserHome()));
        List<Object> notes = new ArrayList<>();
        ImportProgress progress = new ImportProgress() {
            @Override
            public void milestone(String line) {
                notes.add(line);
            }
        };
        String report = J.str(p, "report");
        ProjectImport.Outcome o;
        try {
            o = ProjectImport.run(
                    poms,
                    gradle,
                    source,
                    out,
                    projectDir,
                    tmp,
                    J.bool(p, "overwrite"),
                    dryRun,
                    report == null || report.isBlank() ? null : Path.of(report),
                    progress,
                    ProjectImport.PinRaise.NONE);
        } finally {
            PathUtil.deleteRecursively(downloads);
        }
        List<Object> wrote = new ArrayList<>();
        for (Path w : o.wrote()) wrote.add(w.toString());
        List<String> issues = o.issues();
        if (o.exit() == 0 && !dryRun) {
            List<Path> manifests = new ArrayList<>();
            for (Path w : o.wrote()) {
                if (w.getFileName().toString().equals(ManifestNames.MANIFEST)) manifests.add(w);
            }
            issues = ImportedLint.drop(manifests, issues);
            if (!manifests.isEmpty()) rewrite(manifests.toArray(Path[]::new));
        }
        return J.obj(
                "exit",
                o.exit(),
                "error",
                o.error(),
                "wrote",
                wrote,
                "issues",
                new ArrayList<Object>(issues),
                "notes",
                notes,
                "report",
                o.report() == null ? null : o.report().toString());
    }

    /**
     * Where Gradle keeps its user home for an import: the caller's {@code GRADLE_USER_HOME}, else
     * {@code .gradle} under this host's {@code user.home} (HOME as jkd gave it), so a jkd under a
     * private home never writes the account's {@code ~/.gradle}.
     */
    static Path gradleUserHome() {
        String set = BuildEnv.get("GRADLE_USER_HOME");
        if (set != null && !set.isBlank()) return Path.of(set);
        return Path.of(System.getProperty("user.home")).resolve(".gradle");
    }

    // ---- the rewriter ----

    /** Rewrite {@code paths} (manifests or directories, with the members they list) in place. */
    static void rewrite(Path... paths) throws IOException, InterruptedException {
        List<String> cmd = new ArrayList<>();
        cmd.add(rewriter().toString());
        for (Path p : paths) cmd.add(p.toString());
        run(cmd);
    }

    /** {@code flat} as jkd's format (through a scratch file). */
    static String rewriteText(String flat) throws IOException, InterruptedException {
        Path dir = Files.createTempDirectory(JkDirs.tmp(), "jk-new-preview-");
        Path toml = dir.resolve(ManifestNames.MANIFEST);
        try {
            Files.writeString(toml, flat, StandardCharsets.UTF_8);
            // A file path rewrites the file alone, not the members a preview's manifest names.
            run(List.of(rewriter().toString(), toml.toString()));
            return Files.readString(toml, StandardCharsets.UTF_8);
        } finally {
            Files.deleteIfExists(toml);
            Files.deleteIfExists(dir);
        }
    }

    private static void run(List<String> cmd) throws IOException, InterruptedException {
        Processes.Captured r = Processes.capture(cmd, Duration.ofSeconds(60));
        if (r.timedOut()) throw new IOException("jk-manifest-rewrite did not finish in 60 s");
        if (r.exit() != 0) throw new IOException((r.output() + r.error()).strip());
    }

    /**
     * The pack's rewriter: {@code -Djk.pack.rewriter}, else {@code bin/jk-manifest-rewrite} beside
     * the {@code lib/} directory this class was loaded from.
     */
    static Path rewriter() throws IOException {
        String set = System.getProperty(REWRITER_PROPERTY);
        if (set != null && !set.isBlank()) return Path.of(set);
        Path jar;
        try {
            jar = Path.of(Projects.class
                    .getProtectionDomain()
                    .getCodeSource()
                    .getLocation()
                    .toURI());
        } catch (URISyntaxException | RuntimeException e) {
            throw new IOException("cannot find the pack's directory: " + e.getMessage(), e);
        }
        Path lib = jar.getParent();
        Path pack = lib == null ? null : lib.getParent();
        String exe = Os.isWindows() ? "jk-manifest-rewrite.exe" : "jk-manifest-rewrite";
        Path bin = pack == null ? Path.of(exe) : pack.resolve("bin").resolve(exe);
        if (!PathUtil.isRunnable(bin)) {
            throw new IOException(
                    "the Java pack has no manifest rewriter at " + bin + " (packs/java/assemble.sh builds it)");
        }
        return bin;
    }
}
