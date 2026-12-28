// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.JavadocJar;
import cc.jumpkick.cache.SourcesJar;
import cc.jumpkick.compile.DistArchive;
import cc.jumpkick.compile.JavadocTool;
import cc.jumpkick.compile.JlinkImage;
import cc.jumpkick.compile.LibDirLayout;
import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.DeterministicZip;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.PickedUpOptions;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.http.SafeUri;
import cc.jumpkick.layout.SourceFilter;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Jlink;
import cc.jumpkick.model.Project;
import cc.jumpkick.plugin.publish.CentralBundle;
import cc.jumpkick.plugin.publish.CentralDeployment;
import cc.jumpkick.plugin.publish.GpgSigner;
import cc.jumpkick.plugin.publish.MavenPublisher;
import cc.jumpkick.plugin.publish.ObjectStorePublisher;
import cc.jumpkick.plugin.publish.SigningOptions;
import cc.jumpkick.repo.RepoTransport;
import cc.jumpkick.repo.transport.RepoTransports;
import cc.jumpkick.runtime.InstallPlans;
import cc.jumpkick.tool.NativeImageDriver;
import cc.jumpkick.wire.runtime.CentralBudget;
import cc.jumpkick.wire.runtime.ModuleOutcome;
import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Clock;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Optional;
import org.jspecify.annotations.Nullable;

/**
 * The {@code javac} worker's shipping ops ({@link Shipping} plans them), each jk's own builder
 * over the action's inputs and outputs: {@code write} (a POM the planner rendered), {@code
 * sources} ({@link SourcesJar}), {@code javadoc} ({@link JavadocTool}, {@link JavadocJar}), {@code
 * lib-dir-archive} and {@code jlink-archive} ({@link DistArchive}), {@code jlink} ({@link
 * JlinkImage}), {@code native} ({@link NativeImageDriver}), {@code install} ({@link
 * InstallPlans#installToM2}) and {@code publish} ({@link MavenPublisher} over jkd's {@code
 * fetch/get} and {@code fetch/put}, or {@link CentralBundle}).
 */
final class ShipOps {

    private ShipOps() {}

    /**
     * The publish spec's flag for an upload through the Central Portal (a bundle, status polls and
     * a release) rather than file by file to a Maven repository.
     */
    static final String SPEC_PORTAL = "portal";

    /** The code of the line saying what a publish sent, or would send. */
    static final String PUBLISHED = "java:publish";

    static final List<String> OPS = List.of(
            "write",
            "sources",
            "javadoc",
            "lib-dir-archive",
            "jlink",
            "jlink-archive",
            "native",
            "install",
            "publish",
            "uninstall");

    static PackWorkerMain.Outcome run(PackWorkerMain.Exec x, String op, Map<String, Object> spec) throws Exception {
        return switch (op) {
            case "write" -> write(x, spec);
            case "sources" -> sources(x, spec);
            case "javadoc" -> javadoc(x, spec);
            case "lib-dir-archive" -> libDirArchive(x, spec);
            case "jlink" -> jlink(x, spec);
            case "jlink-archive" -> jlinkArchive(x, spec);
            case "native" -> nativeImage(x, spec);
            case "install" -> install(x, spec);
            case "publish" -> publish(x, spec);
            case "uninstall" -> Uninstall.run(x, coordinate(spec), Path.of(J.str(spec, "m2", "")));
            default -> throw new IllegalArgumentException(op);
        };
    }

    private static PackWorkerMain.Outcome ok() {
        return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
    }

    private static PackWorkerMain.Outcome failed(PackWorkerMain.Exec x, String message) {
        x.event("diagnostic", J.obj("diagnostic", J.obj("severity", "error", "message", message)));
        return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
    }

    private static PackWorkerMain.Outcome write(PackWorkerMain.Exec x, Map<String, Object> spec) throws IOException {
        Path out = x.output("pom", "file");
        Files.createDirectories(out.getParent());
        Files.writeString(out, J.str(spec, "text", ""), StandardCharsets.UTF_8);
        return ok();
    }

    private static List<Path> paths(Map<String, Object> spec, String key) {
        List<Path> out = new ArrayList<>();
        for (String s : J.strs(spec, key)) out.add(Path.of(s));
        return out;
    }

    /** jk's {@code -sources} jar: the main source roots (and extra sources), deterministic. */
    private static PackWorkerMain.Outcome sources(PackWorkerMain.Exec x, Map<String, Object> spec) throws IOException {
        Path jar = x.output("jar");
        SourcesJar.write(paths(spec, "roots"), jar);
        x.event("label", J.obj("text", "packaged " + jar.getFileName()));
        return ok();
    }

    /**
     * jk's javadoc jar: javadoc over the main sources on the member's JDK, against its compile
     * classpath and classes, into a scratch tree that becomes the jar. A module with no sources
     * gets jk's README jar. Lenient mode (the default) turns doclint off; strict fails on javadoc's
     * errors.
     */
    private static PackWorkerMain.Outcome javadoc(PackWorkerMain.Exec x, Map<String, Object> spec)
            throws IOException, InterruptedException {
        Path jar = x.output("jar");
        List<Path> sources = new ArrayList<>();
        List<Path> skip = paths(spec, "skip");
        SourceFilter filter = new SourceFilter(J.strs(spec, "include"), J.strs(spec, "exclude"));
        for (Path root : paths(spec, "roots")) {
            if (!Files.isDirectory(root)) continue;
            PathUtil.forEachRegularFile(root, (p, attrs) -> {
                if (p.toString().endsWith(".java")
                        && !skip.contains(p.normalize())
                        && filter.takes(root.relativize(p).toString().replace('\\', '/'))) sources.add(p);
            });
        }
        Files.createDirectories(jar.getParent());
        if (sources.isEmpty()) {
            JavadocJar.writeReadme("no Java sources to document", jar);
            return ok();
        }
        sources.sort(null);
        List<Path> classpath = new ArrayList<>(x.inputs("classes"));
        classpath.addAll(PluginProvided.compileClasspath(x, spec));
        Path scratch = Files.createTempDirectory(jar.getParent(), ".javadoc-");
        try {
            Path doc = Files.createDirectories(scratch.resolve("apidocs"));
            JavadocTool.Result r = JavadocTool.run(
                    Path.of(J.str(spec, "javaHome", System.getProperty("java.home"))),
                    doc,
                    sources,
                    classpath,
                    J.strs(spec, "options"),
                    x.cwd());
            for (String w : r.warnings()) {
                x.event(
                        "diagnostic",
                        J.obj("diagnostic", J.obj("severity", "warning", "code", "javadoc", "message", w)));
            }
            if (!r.success()) {
                for (String e : r.errors()) {
                    x.event(
                            "diagnostic",
                            J.obj("diagnostic", J.obj("severity", "error", "code", "javadoc", "message", e)));
                }
                if (r.errors().isEmpty())
                    return failed(
                            x,
                            "javadoc exited " + r.exit() + ":\n"
                                    + PickedUpOptions.drop(r.output()).strip());
                return new PackWorkerMain.Outcome(
                        "failed", r.exit(), List.of(), r.errors().size());
            }
            JavadocJar.writeTree(doc, jar);
        } finally {
            PathUtil.deleteRecursively(scratch);
        }
        x.event("label", J.obj("text", "packaged " + jar.getFileName()));
        return ok();
    }

    /** jk's lib-dir archive: {@code <top>/<jar>} and {@code <top>/<dir>/…}, a zip at jk's fixed time. */
    private static PackWorkerMain.Outcome libDirArchive(PackWorkerMain.Exec x, Map<String, Object> spec)
            throws IOException {
        Path archive = x.output("archive");
        List<DistArchive.Entry> entries = new ArrayList<>();
        entries.add(DistArchive.file(x.inputs("jar").getFirst(), J.str(spec, "jarName", "app.jar")));
        entries.addAll(DistArchive.tree(x.inputs("lib").getFirst(), J.str(spec, "dir", "lib") + "/"));
        Files.createDirectories(archive.getParent());
        DistArchive.write(archive, J.str(spec, "top", "app"), entries, DeterministicZip.EPOCH_SECONDS);
        x.event("label", J.obj("text", "archived " + archive.getFileName()));
        return ok();
    }

    /** jk's jlink image archive, at the image's own stamp so its AOT cache still maps. */
    private static PackWorkerMain.Outcome jlinkArchive(PackWorkerMain.Exec x, Map<String, Object> spec)
            throws IOException {
        Path archive = x.output("archive");
        Files.createDirectories(archive.getParent());
        DistArchive.write(
                archive,
                J.str(spec, "top", "app"),
                DistArchive.tree(x.inputs("image").getFirst(), ""),
                JlinkImage.STAMP.toInstant().getEpochSecond());
        x.event("label", J.obj("text", "archived " + archive.getFileName()));
        return ok();
    }

    /** jk's jlink image: {@link JlinkImage#build} over the thin jar and the runtime jars. */
    private static PackWorkerMain.Outcome jlink(PackWorkerMain.Exec x, Map<String, Object> spec)
            throws IOException, InterruptedException {
        Path image = x.output("image");
        Path thin = x.inputs("jar").getFirst();
        List<LibDirLayout.Lib> libs = LibJars.of(x, true);
        Map<String, String> training = new LinkedHashMap<>();
        J.map(spec, "trainingEnv").forEach((k, v) -> training.put(k, String.valueOf(v)));
        Jlink config = new Jlink(
                J.strs(spec, "modules"),
                J.bool(spec, "stripDebug"),
                Jlink.AotCache.valueOf(J.str(spec, "aotCache", "AUTO")),
                J.strs(spec, "jvmArgs"),
                J.strs(spec, "args"),
                (int) J.num(spec, "startTimeoutSeconds", Jlink.DEFAULT_START_TIMEOUT),
                J.bool(spec, "testStart"),
                training);
        Map<String, String> env = new HashMap<>(x.jobEnv() == null ? ProcessEnv.all() : x.jobEnv());
        env.putAll(training);
        Path work = Files.createTempDirectory(image.getParent(), ".jlink-train-");
        try {
            Path home = Path.of(J.str(spec, "javaHome", System.getProperty("java.home")));
            env.put("JAVA_HOME", image.toString());
            JlinkImage.Result r = JlinkImage.build(
                    new JlinkImage.Plan(
                            home,
                            (int) J.num(spec, "release", Runtime.version().feature()),
                            thin,
                            J.str(spec, "appName", "app"),
                            libs,
                            J.str(spec, "mainClass", ""),
                            config,
                            image,
                            work,
                            env),
                    line -> x.event("output", J.obj("stream", "stderr", "line", line)));
            x.event(
                    "label",
                    J.obj("text", "linked " + image.getFileName() + " (" + String.join(",", r.modules()) + ")"));
        } finally {
            PathUtil.deleteRecursively(work);
        }
        return ok();
    }

    /**
     * A native image ({@link NativeImageDriver}): the jar and its runtime jars, linked by the
     * launcher the plan found ({@link NativeTool}).
     */
    private static PackWorkerMain.Outcome nativeImage(PackWorkerMain.Exec x, Map<String, Object> spec)
            throws IOException, InterruptedException {
        Path out = x.output("binary");
        List<Path> cp = new ArrayList<>(x.inputs("jar"));
        cp.addAll(x.inputs("dependency"));
        Files.createDirectories(out.getParent());
        // The application's own jars whose resources the image embeds, by their place on the class path.
        List<Path> resourceJars = new ArrayList<>();
        if (spec.get("resourceJars") instanceof List<?> places) {
            for (Object at : places) resourceJars.add(cp.get(((Number) at).intValue()));
        }
        // What a framework's step added for the image (Spring's ahead-of-time classes and hints) comes first.
        cp.addAll(0, x.inputs("added"));
        String main = J.bool(spec, Plugins.SPEC_SCAN_MAIN)
                ? PluginFork.soleMain(x.inputs("jar").getFirst())
                : J.str(spec, "mainClass");
        Path config = Files.createTempDirectory(out.getParent(), ".native-config-");
        int exit;
        try {
            List<String> args = new ArrayList<>();
            List<String> resources = NativeResources.in(resourceJars);
            if (!resources.isEmpty()) args.addAll(NativeResources.configure(config, resources));
            args.addAll(J.strs(spec, "args"));
            exit = NativeImageDriver.run(
                    new NativeImageDriver.Request(
                            Path.of(J.str(spec, "launcher", "")),
                            Unshipped.shipped(cp, spec),
                            main,
                            out,
                            args,
                            false,
                            out.getParent(),
                            false),
                    null,
                    line -> x.event("output", J.obj("stream", "stdout", "line", line)));
        } finally {
            PathUtil.deleteRecursively(config);
        }
        if (exit != 0) return failed(x, "native-image exited " + exit);
        x.event("label", J.obj("text", "linked " + out.getFileName()));
        return ok();
    }

    private static Coordinate coordinate(Map<String, Object> spec) {
        Map<String, Object> c = J.map(spec, "coordinate");
        return Coordinate.of(J.str(c, "group", ""), J.str(c, "name", ""), J.str(c, "version", ""));
    }

    /** {@code jk install}: jk's install into the Maven local repository (slot policy, sidecars). */
    private static PackWorkerMain.Outcome install(PackWorkerMain.Exec x, Map<String, Object> spec) throws IOException {
        Coordinate coord = coordinate(spec);
        Path m2 = Path.of(J.str(spec, "m2", ""));
        List<Path> attachments = new ArrayList<>();
        attachments.addAll(x.inputs("sources"));
        attachments.addAll(x.inputs("javadoc"));
        ModuleOutcome.Installed done;
        try {
            done = InstallPlans.installToM2(
                    coord,
                    x.inputs("jar").getFirst(),
                    Files.readAllBytes(x.inputs("pom").getFirst()),
                    attachments,
                    m2);
        } catch (IOException refused) {
            return failed(x, coord.toGav() + ": " + refused.getMessage());
        }
        x.event(
                "label",
                J.obj(
                        "text",
                        "installed " + coord.toGav() + " ("
                                + done.change().name().toLowerCase(Locale.ROOT) + ") in " + m2));
        return ok();
    }

    /**
     * {@code jk publish}: the jar, its POM and the library pair, each signed (jk's {@link GpgSigner}
     * over {@code [publish] key-file}, the passphrase in the caller's {@code JK_GPG_PASSPHRASE}) and
     * checksummed, to a Maven repository through jkd ({@link MavenPublisher} with {@link
     * JkdTransport}: jkd adds the login it holds for the realm). For Maven Central, jk's Portal
     * bundle with its size against the Portal's limits, uploaded through jkd ({@link CentralUpload}).
     * A dry run says what would go and sends nothing.
     */
    private static PackWorkerMain.Outcome publish(PackWorkerMain.Exec x, Map<String, Object> spec) throws Exception {
        Coordinate coord = coordinate(spec);
        Project project = new Project(coord.group(), coord.artifact(), coord.version(), 0);
        List<MavenPublisher.Artifact> artifacts = new ArrayList<>();
        artifacts.add(new MavenPublisher.Artifact(".jar", x.inputs("jar").getFirst()));
        artifacts.add(new MavenPublisher.Artifact(".pom", x.inputs("pom").getFirst()));
        for (Path p : x.inputs("sources")) artifacts.add(new MavenPublisher.Artifact("-sources.jar", p));
        for (Path p : x.inputs("javadoc")) artifacts.add(new MavenPublisher.Artifact("-javadoc.jar", p));
        boolean central = J.bool(spec, SPEC_PORTAL);
        boolean dryRun = J.bool(spec, "dryRun");
        GpgSigner gpg = null;
        String keyFile = J.str(spec, "keyFile");
        if (J.bool(spec, "sign") && keyFile != null) {
            Map<String, String> env = x.jobEnv() == null ? Map.of() : x.jobEnv();
            String pass = env.getOrDefault("JK_GPG_PASSPHRASE", "");
            try {
                gpg = GpgSigner.fromKeyFile(Path.of(keyFile), pass.toCharArray());
            } catch (IOException | RuntimeException e) {
                return failed(
                        x,
                        "[publish] key-file " + keyFile + ": " + e.getMessage()
                                + " (the passphrase is read from JK_GPG_PASSPHRASE)");
            }
        } else if (J.bool(spec, "sign")) {
            x.event(
                    "diagnostic",
                    J.obj(
                            "diagnostic",
                            J.obj(
                                    "severity", "warning",
                                    "code", "java:publish-unsigned",
                                    "message", coord.toGav() + ": published unsigned: [publish] sets no key-file")));
        }
        List<MavenPublisher.Artifact> released = List.copyOf(artifacts);
        ShipEvidence.attach(x, spec, artifacts, gpg);
        if (central) {
            Path bundle = x.output("bundle");
            String content = CentralDeployment.contentOf(coord.toGav(), released);
            Files.createDirectories(bundle.getParent());
            if (gpg == null) return failed(x, "Maven Central needs every file signed: set [publish] key-file");
            CentralBundle.Bundle b = CentralBundle.build(project, artifacts, gpg, null, bundle);
            String bundled = "bundled " + bundle.getFileName() + ": "
                    + CentralBudget.summary(b.entries().size(), b.size());
            if (dryRun) {
                QualityOps.summary(x, PUBLISHED, "would publish " + coord.toGav() + " to Maven Central; " + bundled);
            } else {
                x.event("label", J.obj("text", bundled));
            }
            for (String w : CentralBudget.warnings(b.entries().size(), b.size())) {
                x.event(
                        "diagnostic",
                        J.obj("diagnostic", J.obj("severity", "warning", "code", "java:central-size", "message", w)));
            }
            if (dryRun) return ok();
            return CentralUpload.run(
                    x, J.str(spec, "url"), J.str(spec, "realm"), J.bool(spec, "hold"), coord, bundle, content);
        }
        String url = J.str(spec, "url");
        if (dryRun) {
            List<String> names = new ArrayList<>();
            for (MavenPublisher.Artifact a : artifacts) {
                names.add(coord.artifact() + "-" + coord.version() + a.filenameSuffix());
                x.event(
                        "output",
                        J.obj(
                                "stream",
                                "stdout",
                                "line",
                                "would publish " + coord.artifact() + "-"
                                        + coord.version() + a.filenameSuffix() + (gpg == null ? "" : " (+ .asc)")
                                        + (url == null ? "" : " to " + SafeUri.forMessage(URI.create(url)))));
            }
            QualityOps.summary(
                    x,
                    PUBLISHED,
                    "would publish " + coord.toGav()
                            + (url == null ? "" : " to " + SafeUri.forMessage(URI.create(url))) + ": "
                            + String.join(", ", names) + (gpg == null ? "" : ", each with its .asc"));
            return ok();
        }
        if (url == null) return failed(x, "no repository to publish to");
        URI to = URI.create(url);
        String realm = J.str(spec, "realm");
        MavenPublisher.Result r;
        if (RepoTransports.objectStore(to)) {
            try {
                r = new ObjectStorePublisher(
                                to, ObjectStoreShip.open(x, to, realm, J.str(spec, "member", ".")), Clock.systemUTC())
                        .publish(project, artifacts, gpg);
            } catch (IOException | JkBuildParseException e) {
                return failed(x, coord.toGav() + ": " + e.getMessage());
            }
        } else {
            r = MavenPublisher.over(to, RepoCredential.ANONYMOUS, new JkdTransport(x.rpc, realm))
                    .publish(project, artifacts, gpg == null ? SigningOptions.none() : SigningOptions.of(gpg));
        }
        QualityOps.summary(
                x,
                PUBLISHED,
                "published " + coord.toGav() + " to " + SafeUri.forMessage(to) + ": "
                        + r.statusByPath().size() + " files, " + r.bytes() + " bytes"
                        + (r.alreadyThere().isEmpty()
                                ? ""
                                : ", " + r.alreadyThere().size() + " already there"));
        return ok();
    }

    /**
     * A repository's requests sent through jkd: {@code fetch/get} for reads and {@code fetch/put}
     * for uploads. jkd adds the login it holds for {@code realm} (or the URL's host) and uses its
     * proxies; the worker never handles a secret.
     */
    static final class JkdTransport implements RepoTransport {
        private final Rpc rpc;
        private final @Nullable String realm;

        JkdTransport(Rpc rpc, @Nullable String realm) {
            this.rpc = rpc;
            this.realm = realm;
        }

        @Override
        public Optional<byte[]> fetch(URI uri, RepoCredential credential) throws IOException, InterruptedException {
            Map<String, Object> r;
            try {
                r = rpc.call(
                        "fetch/get",
                        J.obj(
                                "url",
                                uri.toString(),
                                "realm",
                                realm,
                                "token",
                                Rpc.requestToken(),
                                "root",
                                Rpc.requestRoot()));
            } catch (Rpc.Failure f) {
                throw JkdFetch.refusal(f);
            }
            if (J.bool(r, "notFound")) return Optional.empty();
            Path p = Path.of(J.str(r, "path", ""));
            try {
                return Optional.of(Files.readAllBytes(p));
            } finally {
                Files.deleteIfExists(p);
            }
        }

        @Override
        public int put(URI uri, byte[] body, String contentType, RepoCredential credential)
                throws IOException, InterruptedException {
            Path tmp = HostTemp.file("put", ".body");
            try {
                Files.write(tmp, body);
                return putFile(uri, tmp, contentType, credential);
            } finally {
                Files.deleteIfExists(tmp);
            }
        }

        @Override
        public int putFile(URI uri, Path file, String contentType, RepoCredential credential)
                throws IOException, InterruptedException {
            Map<String, Object> r;
            try {
                r = rpc.call(
                        "fetch/put",
                        J.obj(
                                "url",
                                uri.toString(),
                                "realm",
                                realm,
                                "token",
                                Rpc.requestToken(),
                                "root",
                                Rpc.requestRoot(),
                                "path",
                                file.toAbsolutePath().toString(),
                                "contentType",
                                contentType));
            } catch (Rpc.Failure f) {
                throw JkdFetch.refusal(f);
            }
            return (int) J.num(r, "status", 0);
        }
    }
}
