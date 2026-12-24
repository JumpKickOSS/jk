// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.engine.http.ProjectModelJson;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Log;
import cc.jumpkick.ide.IdeGeneration;
import cc.jumpkick.ide.IdeGenerators;
import cc.jumpkick.ide.IdeModel;
import cc.jumpkick.ide.IdeTarget;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.repo.ArtifactLocator;
import cc.jumpkick.repo.M2Dirs;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.run.JkThreads;
import cc.jumpkick.runtime.RepoGroupBuilder;
import cc.jumpkick.runtime.base.IdeOps;
import cc.jumpkick.runtime.base.ProvidedJars;
import cc.jumpkick.wire.protocol.IdeWireModel;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.util.ArrayList;
import java.util.EnumSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.Future;
import java.util.concurrent.Semaphore;
import java.util.function.Supplier;
import org.jspecify.annotations.Nullable;

/**
 * ide/model for Java members: jk's own model ({@link IdeOps#ideModel(Path, JkBuild, boolean, Map,
 * IdeOps.Sources, Path, ProvidedJars)}, the {@link IdeWireModel} the IntelliJ plugin and BSP read)
 * over what jkd hands in: each member as this host read it, its lock rows as the resolution left
 * them, every jar where jkd laid it down under its own name ({@code files}, by the digest {@link
 * Resolutions} gave it), and the JDK jkd bound for it. Sources jars come from this machine's jk
 * store or Maven repository, else (asked, online) through jkd's {@code fetch/get} into the pack's
 * cache directory. With {@code write}, jk's generators write the IDE's files from the same model
 * ({@link IdeGenerators}: {@code .idea/} and {@code *.iml}, {@code .vscode/} and Eclipse metadata).
 */
final class IdeModels {

    static final String FORMAT = "jk-ide-wire";

    private final Members members;
    private final Resolutions resolutions;
    private final JkdFetch.@Nullable Caller fetch;
    private final @Nullable Path cacheDir;

    IdeModels(Members members, Resolutions resolutions, JkdFetch.@Nullable Caller fetch, @Nullable Path cacheDir) {
        this.members = members;
        this.resolutions = resolutions;
        this.fetch = fetch;
        this.cacheDir = cacheDir;
    }

    Map<String, Object> model(Map<String, Object> p) throws Exception {
        Path root = Path.of(J.str(p, "root", "."));
        boolean offline = J.bool(p, "offline") || Resolutions.offlineByEnv();
        Map<String, Object> files = J.map(p, "files");
        Map<String, Path> homes = new LinkedHashMap<>();
        for (Map<String, Object> t : J.maps(p, "toolchains")) {
            String home = J.str(t, "home", "");
            if (!J.str(t, "role", "").isEmpty()) continue; // a role's JDK (the tests'), not the member's
            if (!home.isEmpty()) homes.putIfAbsent(J.str(t, "member", ""), Path.of(home));
        }
        Map<String, Lockfile> lockIn = Resolutions.locks(p);
        Map<Path, JkBuild> modules = new LinkedHashMap<>();
        Map<Path, Members.Member> byDir = new LinkedHashMap<>();
        Map<Path, Resolutions.Resolved> resolved = new LinkedHashMap<>();
        Map<String, String> pkgUrls = new LinkedHashMap<>();
        for (String id : J.strs(p, "members")) {
            Members.Member m = members.get(id);
            if (m == null) throw new Rpc.Failure(Rpc.INVALID_PARAMS, "member " + id + " was not read");
            Resolutions.Resolved r = resolutions.get(id);
            if (r == null) {
                Lockfile locked = lockIn.get(id);
                r = resolutions.resolveMember(m, locked, locked == null ? "lock" : "frozen", offline);
            }
            modules.put(m.dir(), m.build());
            byDir.put(m.dir(), m);
            resolved.put(m.dir(), r);
            for (List<Resolutions.Pkg> cp : List.of(
                    r.compileMain(),
                    r.compileTest(),
                    r.testRuntime(),
                    r.processors(),
                    r.testProcessors(),
                    r.runtime())) {
                for (Resolutions.Pkg pkg : cp) pkgUrls.putIfAbsent(pkg.digest(), pkg.url());
            }
        }
        if (modules.isEmpty()) throw new Rpc.Failure(Rpc.INVALID_PARAMS, "ide/model: no members");
        Members.Member atRoot = byDir.get(root);
        JkBuild rootBuild =
                atRoot != null ? atRoot.build() : modules.values().iterator().next();
        boolean workspace = modules.size() > 1 || atRoot == null;

        String outputs = J.str(p, "outputRoot", "");
        if (outputs.isEmpty()) throw new Rpc.Failure(Rpc.INVALID_PARAMS, "ide/model: no outputRoot");
        Sources sources =
                new Sources(files, pkgUrls, homes, Path.of(outputs), byDir, resolved, J.bool(p, "sources") && !offline);
        sources.prefetch();
        // The IDE's SDKs name stable pointers to the JDKs jkd bound; they live in this pack's own
        // directory, never in the user's ~/.jdks, which the Java-only jk owns.
        Path jdks = cacheDir == null ? null : cacheDir.resolve("jdks");
        IdeWireModel wire = IdeOps.ideModel(root, rootBuild, workspace, modules, sources, jdks, ProvidedJars.NONE);
        if (wire.error() != null) throw new Rpc.Failure(Rpc.REQUEST_FAILED, wire.error());
        // jk's model names the root's project; a jkd workspace root that is no member names its directory.
        if (atRoot == null)
            wire = renamed(wire, J.str(p, "name", "").isBlank() ? rootName(root) : J.str(p, "name", ""));

        List<Object> wrote = new ArrayList<>();
        List<Object> notes = new ArrayList<>(sources.notes());
        Set<IdeTarget> targets = targets(J.strs(p, "write"));
        if (!targets.isEmpty()) {
            String cfg = J.str(p, "configDir", "");
            IdeModel model = IdeModel.fromWire(wire, cfg.isEmpty() ? null : Path.of(cfg));
            for (IdeGeneration g : IdeGenerators.run(model, targets, J.bool(p, "dryRun"))) {
                for (Path f : g.files()) wrote.add(f.toString());
                for (Path f : g.sdkTables()) notes.add("registered the JDKs in " + f);
            }
        }
        String view = J.str(p, "view", "");
        Object doc =
                switch (view) {
                    case "" -> MiniJson.parse(wire.encode());
                    // One Eclipse JDT project per member, what the VS Code extension imports (jk's own
                    // GET /api/project/model body).
                    case "jdt" -> ProjectModelJson.of(wire);
                    default ->
                        throw new Rpc.Failure(
                                Rpc.INVALID_PARAMS, "ide/model: the Java pack's views are jdt, not " + view);
                };
        Map<String, Object> out = J.obj(
                "pack",
                "java",
                "format",
                view.isEmpty() ? FORMAT : "jk-jdt-projects",
                "model",
                doc,
                "wrote",
                wrote,
                "notes",
                notes);
        if (J.bool(p, "bsp")) out.put("bsp", MiniJson.parse(BspAnswers.json(wire, root)));
        return J.obj("models", J.list(out));
    }

    static Set<IdeTarget> targets(List<String> write) {
        Set<IdeTarget> out = EnumSet.noneOf(IdeTarget.class);
        for (String w : write) {
            switch (w.toLowerCase(Locale.ROOT)) {
                case "idea", "intellij" -> out.add(IdeTarget.IDEA);
                case "vscode" -> out.add(IdeTarget.VSCODE);
                default ->
                    throw new Rpc.Failure(
                            Rpc.INVALID_PARAMS, "ide/model: the Java pack writes idea or vscode files, not " + w);
            }
        }
        return out;
    }

    private static String rootName(Path root) {
        Path n = root.getFileName();
        return n == null ? root.toString() : n.toString();
    }

    private static IdeWireModel renamed(IdeWireModel w, String name) {
        return new IdeWireModel(
                w.error(),
                w.wsRoot(),
                name,
                w.workspace(),
                w.moduleDirs(),
                w.names(),
                w.javaReleases(),
                w.mainClasses(),
                w.classesDirs(),
                w.testClassesDirs(),
                w.jdtClassesDirs(),
                w.jdtTestClassesDirs(),
                w.genSrcDirs(),
                w.genTestSrcDirs(),
                w.libNames(),
                w.libFiles(),
                w.libJars(),
                w.libSources(),
                w.siblingRefs(),
                w.libEntries(),
                w.processorJars(),
                w.sdkStableNames(),
                w.sdkNames(),
                w.sdkLevels(),
                w.sdkHomes(),
                w.sdkVersions(),
                w.defSdkStableName(),
                w.defSdkName(),
                w.defSdkLevel(),
                w.defSdkHome(),
                w.defSdkVersion(),
                w.sdkEntries(),
                w.languages(),
                w.scalaVersions(),
                w.scalaJars(),
                w.runJvmArgs(),
                w.testJvmArgs(),
                w.testEnv());
    }

    /** IdeOps' sources over jkd's answer. */
    private final class Sources implements IdeOps.Sources {
        private final Map<String, Object> files;
        private final Map<String, String> urls;
        private final Map<String, Path> homes;
        private final Path outputRoot;
        private final Map<Path, Members.Member> byDir;
        private final Map<Path, Resolutions.Resolved> resolved;
        private final boolean fetchSources;
        private final ArtifactLocator store =
                new ArtifactLocator(JkStores.storeCas().root(), true);
        private final Map<String, Future<@Nullable Path>> sourceJars = new ConcurrentHashMap<>();
        /** At most this many sources fetches at once, on jk's I/O threads. */
        private final Semaphore slots = new Semaphore(8);

        private final List<String> notes = new ArrayList<>();
        private int fetched;
        /** {@link #centralBase()} once asked; null until then. */
        private @Nullable Optional<String> central;

        Sources(
                Map<String, Object> files,
                Map<String, String> urls,
                Map<String, Path> homes,
                Path outputRoot,
                Map<Path, Members.Member> byDir,
                Map<Path, Resolutions.Resolved> resolved,
                boolean fetchSources) {
            this.files = files;
            this.urls = urls;
            this.homes = homes;
            this.outputRoot = outputRoot;
            this.byDir = byDir;
            this.resolved = resolved;
            this.fetchSources = fetchSources;
        }

        /** {@link IdeModels#centralBase}, asked once per model: building the default group reads config. */
        private synchronized Optional<String> central() {
            if (central == null) central = centralBase();
            return central;
        }

        /** Every sources jar the model will name, looked for (and fetched) at once, a few at a time. */
        void prefetch() {
            if (!fetchSources) return;
            for (Resolutions.Resolved r : resolved.values()) {
                for (Lockfile.Artifact pkg : r.lock().artifacts()) {
                    String hex = pkg.checksumHex();
                    if (hex == null || !(files.get("sha256:" + hex) instanceof String)) continue;
                    sourceJars.computeIfAbsent(pkg.name() + ":" + pkg.version(), k -> JkThreads.io()
                            .submit(() -> {
                                slots.acquire();
                                try {
                                    return sourcesOf(pkg, hex);
                                } finally {
                                    slots.release();
                                }
                            }));
                }
            }
        }

        List<String> notes() {
            if (fetched > 0) notes.add("fetched " + fetched + " sources jars");
            return notes;
        }

        @Override
        public @Nullable Lockfile lock(Path moduleDir, JkBuild module) {
            Resolutions.Resolved r = resolved.get(moduleDir);
            return r == null ? null : r.lock();
        }

        @Override
        public @Nullable Path jar(Lockfile.Artifact pkg) {
            String hex = pkg.checksumHex();
            if (hex == null) return null;
            Object path = files.get("sha256:" + hex);
            if (path instanceof String s) {
                return Path.of(s);
            }
            return null;
        }

        @Override
        public @Nullable Path sources(Lockfile.Artifact pkg) {
            Future<@Nullable Path> f = sourceJars.get(pkg.name() + ":" + pkg.version());
            if (f == null) return local(pkg);
            try {
                return f.get();
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                return null;
            } catch (Exception e) {
                return null;
            }
        }

        private @Nullable Path local(Lockfile.Artifact pkg) {
            Path p = store.locateSources(pkg).orElse(null);
            if (p != null) return p;
            Path m2 = M2Dirs.localRepository()
                    .resolve(pkg.moduleGroup().replace('.', '/'))
                    .resolve(pkg.moduleArtifact())
                    .resolve(pkg.version())
                    .resolve(sourcesName(pkg));
            if (Files.isRegularFile(m2)) return m2;
            Path kept = kept(pkg);
            return kept != null && Files.isRegularFile(kept) ? kept : null;
        }

        private @Nullable Path kept(Lockfile.Artifact pkg) {
            if (cacheDir == null) return null;
            return cacheDir.resolve("sources")
                    .resolve(pkg.moduleGroup())
                    .resolve(pkg.moduleArtifact())
                    .resolve(pkg.version())
                    .resolve(sourcesName(pkg));
        }

        /** The sources jar: on this machine, else through jkd (its absence remembered beside it). */
        private @Nullable Path sourcesOf(Lockfile.Artifact pkg, String hex) throws IOException, InterruptedException {
            Path have = local(pkg);
            if (have != null || fetch == null) return have;
            Path kept = kept(pkg);
            if (kept == null) return null;
            Path absent = kept.resolveSibling(kept.getFileName() + ".absent");
            if (Files.exists(absent)) return null;
            String url = sourcesUrl(urls.get("sha256:" + hex), pkg, this::central);
            if (url == null) return null;
            Map<String, Object> r;
            try {
                r = fetch.fetch(url, null);
            } catch (IOException e) {
                Log.debug("ide/model: sources " + url, e);
                return null;
            }
            Files.createDirectories(kept.getParent());
            if (J.bool(r, "notFound") || J.str(r, "path") == null) {
                AtomicWrites.replace(absent, new byte[0]);
                return null;
            }
            Files.move(Path.of(J.str(r, "path", "")), kept, StandardCopyOption.REPLACE_EXISTING);
            synchronized (notes) {
                fetched++;
            }
            return kept;
        }

        @Override
        public Path javaHome(Path moduleDir, JkBuild module) {
            Members.Member m = byDir.get(moduleDir);
            Path h = m == null ? null : homes.get(m.id());
            if (h == null && !homes.isEmpty()) h = homes.values().iterator().next();
            return h != null ? h : Path.of(System.getProperty("java.home"));
        }

        /** jkd's: a member's outputs are at its id under the output root, the root's own at the root of it. */
        @Override
        public Path outputs(Path moduleDir) {
            Members.Member m = byDir.get(moduleDir);
            return m == null
                    ? BuildLayout.moduleTargetDir(moduleDir)
                    : outputRoot.resolve(m.id()).normalize();
        }

        /**
         * The siblings the module reaches, transitively (as jk's model lists them: the main
         * closure, then what only the tests add), each once.
         */
        @Override
        public List<String[]> siblings(Path moduleDir, JkBuild module, Map<Path, JkBuild> modules) {
            Members.Member m = byDir.get(moduleDir);
            List<String[]> rows = new ArrayList<>();
            if (m == null) return rows;
            List<String> added = new ArrayList<>();
            added.add(m.id());
            closure(m.mainSiblings(), IdeWireModel.SCOPE_COMPILE, added, rows);
            closure(m.testSiblings(), IdeWireModel.SCOPE_TEST, added, rows);
            return rows;
        }

        private void closure(List<String> start, String scope, List<String> added, List<String[]> rows) {
            List<String> queue = new ArrayList<>(start);
            for (int i = 0; i < queue.size(); i++) {
                Members.Member s = members.get(queue.get(i));
                if (s == null || added.contains(s.id())) continue;
                added.add(s.id());
                rows.add(new String[] {s.build().project().name(), scope});
                queue.addAll(s.mainSiblings());
            }
        }
    }

    static String sourcesName(Lockfile.Artifact pkg) {
        return pkg.moduleArtifact() + "-" + pkg.version() + "-sources.jar";
    }

    /**
     * Beside the jar in its repository, else in Maven Central as {@code central} gives it ({@link
     * #centralBase}); null when the jar's URL names no repository and the default group has no
     * Central.
     */
    static @Nullable String sourcesUrl(
            @Nullable String jarUrl, Lockfile.Artifact pkg, Supplier<Optional<String>> central) {
        String base;
        if (jarUrl != null && (jarUrl.startsWith("https://") || jarUrl.startsWith("http://"))) {
            base = jarUrl.substring(0, jarUrl.lastIndexOf('/') + 1);
        } else {
            String c = central.get().orElse(null);
            if (c == null) return null;
            base = c + pkg.moduleGroup().replace('.', '/') + "/" + pkg.moduleArtifact() + "/" + pkg.version() + "/";
        }
        return base + sourcesName(pkg);
    }

    /**
     * Where the default repository group ({@link RepoGroupBuilder#buildDefault}) asks Maven Central:
     * the mirror this machine declares for it, else Central itself, ending in a slash; empty when
     * the group holds no Central (a user's config blocked it).
     */
    static Optional<String> centralBase() {
        for (MavenRepo r : RepoGroupBuilder.buildDefault(JkStores.storeCas()).repos()) {
            if (!r.name().equals(RepositorySpec.CENTRAL)) continue;
            String b = r.fetchBase().toString();
            return Optional.of(b.endsWith("/") ? b : b + "/");
        }
        return Optional.empty();
    }
}
