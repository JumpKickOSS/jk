// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.JkConfig;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Platform;
import cc.jumpkick.lock.ClosureJar;
import cc.jumpkick.lock.LockSection;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.ToolEntry;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.plugin.manifest.Interpolation;
import cc.jumpkick.plugin.manifest.PluginDescriptors;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.repo.HostClassifiers;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Instant;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * The lock pins each plugin tool by digest, a tool fetched as its runtime closure whole, and the
 * build fetches exactly what the rows name: it resolves nothing, and refuses a tool without a row
 * and bytes the row does not pin.
 */
class ToolPinsTest {

    private static final String BOOT = "org.springframework.boot";
    private static final List<String> LOADERS = List.of("spring-boot-loader", "spring-boot-jarmode-tools");
    private static final String GEN = "com.example.gen";
    private static final String FAM = "com.example.fam";

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp().concurrent();

    private final MavenStub upstream = new MavenStub(http);

    /** What the pinning warned, as {@link LockPipeline.Progress#warn} hears it. */
    private final List<String> warned = Collections.synchronizedList(new ArrayList<>());

    /** The other platforms' tools the pinning found nobody to serve. */
    private final List<String> leftOut = Collections.synchronizedList(new ArrayList<>());

    private @Nullable String wasStore;

    @TempDir
    Path isolatedStore;

    @BeforeEach
    void isolate() {
        wasStore = System.getProperty("jk.env.JK_STORE_DIR");
        System.setProperty("jk.env.JK_STORE_DIR", isolatedStore.resolve("store").toString());
        forgetFetches();
    }

    @AfterEach
    void restore() {
        if (wasStore == null) System.clearProperty("jk.env.JK_STORE_DIR");
        else System.setProperty("jk.env.JK_STORE_DIR", wasStore);
        forgetFetches();
    }

    /** The repository group's memos are process-wide: a fetch another test made would answer for the stub. */
    private static void forgetFetches() {
        RepoGroup.clearProcessFetchCache();
        RepoGroup.clearProcessVersionsCache();
    }

    @Test
    void a_floating_packager_tool_is_pinned_by_digest_at_the_locked_platform_version(@TempDir Path tmp)
            throws Exception {
        JkBuild build = boot(tmp, "^4.1");
        Lockfile lock = pin(tmp, build, bootLock(), null);

        assertThat(lock.tools())
                .extracting(ToolEntry::coordinate)
                .containsExactlyInAnyOrder(BOOT + ":spring-boot-loader", BOOT + ":spring-boot-jarmode-tools");
        assertThat(lock.tools()).allSatisfy(row -> {
            assertThat(row.version()).as("4.2.0 is also published").isEqualTo("4.1.1");
            assertThat(row.checksum()).startsWith("sha256:");
        });
        assertThat(packagerTools(tmp, build, lock)).containsOnlyKeys(LOADERS);
    }

    @Test
    void an_exact_selector_never_reaches_a_repository(@TempDir Path tmp) throws Exception {
        JkBuild build = boot(tmp, "=4.1.1");
        Lockfile lock = pin(tmp, build, bootLock(), null);

        assertThat(packagerTools(tmp, build, lock)).containsOnlyKeys(LOADERS);
        assertThat(http.requested())
                .anySatisfy(path -> assertThat(path).contains("/spring-boot-loader/4.1.1/"))
                .noneSatisfy(path -> assertThat(path).contains("=4.1.1"))
                .noneSatisfy(path -> assertThat(path).endsWith("/maven-metadata.xml"));
    }

    @Test
    void a_packager_tool_without_a_row_is_refused(@TempDir Path tmp) throws Exception {
        JkBuild build = boot(tmp, "^4.1");

        assertThatThrownBy(() -> packagerTools(tmp, build, bootLock()))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("has no tool row for " + BOOT + ":spring-boot-loader:4.1.1");
    }

    @Test
    void a_packager_tool_of_other_bytes_than_its_row_is_refused(@TempDir Path tmp) throws Exception {
        JkBuild build = boot(tmp, "^4.1");
        Lockfile lock = pin(tmp, build, bootLock(), null);
        List<ToolEntry> tampered = new ArrayList<>();
        for (ToolEntry row : lock.tools()) {
            tampered.add(ToolEntry.single(Coordinate.parse(row.coordinate() + ":" + row.version()), "0".repeat(64)));
        }
        forgetFetches();

        assertThatThrownBy(() -> packagerTools(tmp, build, lock.withTools(tampered)))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("jk-lock.toml pins sha256 " + "0".repeat(64));
    }

    @Test
    void every_jar_of_a_closure_is_pinned_and_the_build_fetches_exactly_those(@TempDir Path tmp) throws Exception {
        JkBuild build = generator(tmp);
        Lockfile lock = pin(tmp, build, Lockfile.EMPTY, null);

        ToolEntry closure =
                Objects.requireNonNull(ToolEntry.closureIn(lock.tools(), GEN + ":gen-cli:1.0", List.of(), null));
        assertThat(closure.closure()).containsExactly(GEN + ":gen-cli:1.0", GEN + ":gen-core:2.0");
        assertThat(lock.toolRow(Coordinate.parse(GEN + ":gen-core:2.0")))
                .isNotNull()
                .extracting(ToolEntry::checksum)
                .isEqualTo("sha256:" + Hashing.sha256Hex(bytes("core")));
        assertThat(LockSection.canonical(lock).tools()).containsExactlyInAnyOrderElementsOf(lock.tools());

        http.clearRequests();
        Path dir = Objects.requireNonNull(stepTools(tmp, build, lock).get("generator"));
        assertThat(dir.resolve("gen-cli-1.0.jar")).hasBinaryContent(bytes("cli"));
        assertThat(dir.resolve("gen-core-2.0.jar")).hasBinaryContent(bytes("core"));
        assertThat(http.requested())
                .as("the build resolves nothing")
                .noneSatisfy(path -> assertThat(path).endsWith(".pom"))
                .noneSatisfy(path -> assertThat(path).endsWith("maven-metadata.xml"));
    }

    /**
     * One lock for every machine: each platform's jar of the closure is a line of its own, and a build
     * takes its host's, or is refused naming the module where none is published.
     */
    @Test
    void a_closure_holds_every_platforms_jar_and_a_build_takes_its_own(@TempDir Path tmp) throws Exception {
        Platform host = Objects.requireNonNull(Platform.host());
        Platform other =
                Platform.ALL.stream().filter(p -> !p.equals(host)).findFirst().orElseThrow();
        String own = Objects.requireNonNull(HostClassifiers.properties(host).get("os.detected.classifier"));
        String theirs = Objects.requireNonNull(HostClassifiers.properties(other).get("os.detected.classifier"));
        JkBuild build = generator(tmp);
        upstream.pom(
                        GEN,
                        "gen-core",
                        "2.0",
                        dependingOn(GEN, "gen-core", "2.0", "gen-native", "3.0")
                                .replace(
                                        "</version></dependency>",
                                        "</version><classifier>${os.detected.classifier}</classifier></dependency>"))
                .metadata(GEN, "gen-native", "3.0")
                .pom(GEN, "gen-native", "3.0", MavenStub.emptyPom(GEN, "gen-native", "3.0"));
        for (String classifier : List.of(own, theirs)) {
            upstream.bytes(MavenStub.path(GEN, "gen-native", "3.0", "-" + classifier + ".jar"), bytes(classifier));
        }

        Lockfile lock = pin(tmp, build, Lockfile.EMPTY, null);

        ToolEntry closure =
                Objects.requireNonNull(ToolEntry.closureIn(lock.tools(), GEN + ":gen-cli:1.0", List.of(), null));
        String ownLine = GEN + ":gen-native:3.0:" + own + " for " + host.word();
        assertThat(closure.closure()).contains(ownLine, GEN + ":gen-native:3.0:" + theirs + " for " + other.word());
        assertThat(leftOut).as("the platforms it is not published for").hasSize(Platform.ALL.size() - 2);
        assertThat(LockSection.canonical(lock).tools()).containsExactlyInAnyOrderElementsOf(lock.tools());

        assertThat(Objects.requireNonNull(stepTools(tmp, build, lock).get("generator")))
                .isDirectoryContaining("glob:**gen-native-3.0-" + own + ".jar")
                .isDirectoryNotContaining("glob:**gen-native-3.0-" + theirs + ".jar");

        List<ToolEntry> elsewhere = new ArrayList<>();
        for (ToolEntry row : lock.tools()) {
            elsewhere.add(
                    !row.isClosure()
                            ? row
                            : ToolEntry.closureOf(
                                    row.root(),
                                    List.of(),
                                    null,
                                    row.closureJars().stream()
                                            .filter(j -> !j.toString().equals(ownLine))
                                            .toList()));
        }
        assertThatThrownBy(() -> stepTools(tmp, build, lock.withTools(elsewhere)))
                .hasMessageContaining(GEN + ":gen-native 3.0")
                .hasMessageContaining("none for " + host.word())
                .hasMessageContaining("jk lock");
    }

    @Test
    void a_relock_keeps_the_pinned_closure_without_asking_a_repository(@TempDir Path tmp) throws Exception {
        JkBuild build = generator(tmp);
        Lockfile first = pin(tmp, build, Lockfile.EMPTY, null);
        forgetFetches();
        http.clearRequests();

        Lockfile again = pin(tmp, build, Lockfile.EMPTY, first);

        assertThat(again.tools()).containsExactlyInAnyOrderElementsOf(first.tools());
        assertThat(http.requested()).isEmpty();
    }

    /**
     * A closure row that lost a line reads as a whole one, so over rows jk did not write it is
     * resolved again, at the versions it names: 1.1 of the floating family is out by then.
     */
    @Test
    void a_changed_closure_is_resolved_again_at_its_versions(@TempDir Path tmp) throws Exception {
        JkBuild build = family(tmp);
        upstream.pom(FAM, "fam-model", "1.0", MavenStub.emptyPom(FAM, "fam-model", "1.0"));
        upstream.pom(FAM, "fam-model", "1.1", MavenStub.emptyPom(FAM, "fam-model", "1.1"));
        for (String module : List.of("fam-core", "fam-resolver", "fam-model")) {
            upstream.bytes(MavenStub.path(FAM, module, "1.0", ".jar"), bytes(module));
            upstream.metadata(FAM, module, "1.0");
        }
        upstream.metadata(FAM, "fam-bom", "1.0");
        Lockfile whole = pin(tmp, build, Lockfile.EMPTY, null);
        List<ToolEntry> shortened = new ArrayList<>();
        for (ToolEntry row : whole.tools()) {
            shortened.add(
                    row.isClosure()
                            ? ToolEntry.closureOf(
                                    row.root(),
                                    row.with().stream().map(Coordinate::parse).toList(),
                                    row.managedBy(),
                                    row.closure().stream()
                                            .filter(jar -> !jar.contains("fam-model"))
                                            .map(ClosureJar::parse)
                                            .toList())
                            : row);
        }
        Lockfile broken = Lockfile.EMPTY.withTools(shortened);
        for (String module : List.of("fam-core", "fam-resolver", "fam-model")) {
            upstream.bytes(MavenStub.path(FAM, module, "1.1", ".jar"), bytes(module + "1.1"));
            upstream.metadata(FAM, module, "1.0", "1.1");
        }
        upstream.metadata(FAM, "fam-bom", "1.0", "1.1");
        forgetFetches();

        assertThat(pin(tmp, build, Lockfile.EMPTY, broken).tools())
                .as("a row jk wrote is kept as it is")
                .containsExactlyInAnyOrderElementsOf(shortened.stream()
                        .filter(row -> !row.pins(Coordinate.parse(FAM + ":fam-model:1.0")))
                        .toList());
        assertThat(pin(tmp, build, Lockfile.EMPTY, broken, true).tools())
                .containsExactlyInAnyOrderElementsOf(whole.tools());
    }

    @Test
    void a_closure_without_a_row_is_refused(@TempDir Path tmp) throws Exception {
        JkBuild build = generator(tmp);

        assertThatThrownBy(() -> stepTools(tmp, build, Lockfile.EMPTY))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("pins no tool closure for " + GEN + ":gen-cli:1.0");
    }

    @Test
    void a_closure_jar_of_other_bytes_than_its_row_is_refused(@TempDir Path tmp) throws Exception {
        JkBuild build = generator(tmp);
        Lockfile lock = pin(tmp, build, Lockfile.EMPTY, null);
        List<ToolEntry> tampered = new ArrayList<>();
        for (ToolEntry row : lock.tools()) {
            boolean core = "com.example.gen:gen-core".equals(row.coordinate()) && !row.isClosure();
            tampered.add(core ? ToolEntry.single(Coordinate.parse(GEN + ":gen-core:2.0"), "0".repeat(64)) : row);
        }
        forgetFetches();

        assertThatThrownBy(() -> stepTools(tmp, build, lock.withTools(tampered)))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("jk-lock.toml pins sha256 " + "0".repeat(64));
    }

    /**
     * Maven Central lists a release hours before its mirror carries it. The root, its {@code with} and
     * its BOM float on one version, so they fall back together, and the lock says so once.
     */
    @Test
    void a_family_falls_back_together_when_a_jar_of_its_newest_closure_is_not_served(@TempDir Path tmp)
            throws Exception {
        upstream.pom(FAM, "fam-model", "1.0", MavenStub.emptyPom(FAM, "fam-model", "1.0"));
        upstream.pomWithoutJar(FAM, "fam-model", "1.1");

        Lockfile lock = pin(tmp, family(tmp), Lockfile.EMPTY, null);

        ToolEntry closure = Objects.requireNonNull(ToolEntry.closureIn(
                lock.tools(), FAM + ":fam-core:^1.0", List.of(FAM + ":fam-resolver:^1.0"), FAM + ":fam-bom:^1.0"));
        assertThat(closure.closure())
                .containsExactlyInAnyOrder(FAM + ":fam-core:1.0", FAM + ":fam-resolver:1.0", FAM + ":fam-model:1.0");
        assertThat(warned)
                .containsExactly("`com.example.fam:fam-core`, `com.example.fam:fam-resolver`, `com.example.fam:fam-bom`"
                        + " `^1.0`: 1.1 is listed but no repository serves it yet; pinned 1.0");
    }

    @Test
    void a_family_whose_newest_closure_is_served_takes_it_and_says_nothing(@TempDir Path tmp) throws Exception {
        upstream.pom(FAM, "fam-model", "1.0", MavenStub.emptyPom(FAM, "fam-model", "1.0"));
        upstream.pom(FAM, "fam-model", "1.1", MavenStub.emptyPom(FAM, "fam-model", "1.1"));

        Lockfile lock = pin(tmp, family(tmp), Lockfile.EMPTY, null);

        assertThat(lock.tools())
                .anySatisfy(row -> assertThat(row.closure())
                        .containsExactlyInAnyOrder(
                                FAM + ":fam-core:1.1", FAM + ":fam-resolver:1.1", FAM + ":fam-model:1.1"));
        assertThat(warned).isEmpty();
    }

    @Test
    void a_family_with_no_release_whose_closure_is_served_fails_naming_the_file(@TempDir Path tmp) throws Exception {
        upstream.pomWithoutJar(FAM, "fam-model", "1.0");
        upstream.pomWithoutJar(FAM, "fam-model", "1.1");
        JkBuild build = family(tmp);

        assertThatThrownBy(() -> pin(tmp, build, Lockfile.EMPTY, null))
                .hasMessageContaining("no release it admits has its whole closure served")
                .hasMessageContaining("com.example.fam:fam-model:1.0");
    }

    /** {@code lock} with the module's tool rows pinned. */
    private Lockfile pin(Path dir, JkBuild build, Lockfile lock, @Nullable Lockfile previous) throws IOException {
        return pin(dir, build, lock, previous, false);
    }

    private Lockfile pin(Path dir, JkBuild build, Lockfile lock, @Nullable Lockfile previous, boolean anew)
            throws IOException {
        Cas cas = new Cas(dir.resolve("cas"));
        return ToolPins.pin(
                lock,
                previous,
                anew,
                dir,
                Map.of(dir, build),
                (b, d) -> RepoGroupBuilder.buildFor(b, null, cas),
                Instant.now(),
                new LockPipeline.Progress() {
                    @Override
                    public void warn(String code, String message) {
                        warned.add(message);
                    }

                    @Override
                    public void leftOut(String tool) {
                        leftOut.add(tool);
                    }
                });
    }

    private static Map<String, Path> packagerTools(Path dir, JkBuild build, Lockfile lock) throws Exception {
        Cas cas = new Cas(dir.resolve("cas"));
        return PluginBuild.fetchPackagerDependencies(
                build, dir, cas, lock, RepoGroupBuilder.buildFor(build, null, cas));
    }

    private static Map<String, Path> stepTools(Path dir, JkBuild build, Lockfile lock) throws Exception {
        Cas cas = new Cas(dir.resolve("cas"));
        return PluginBuild.stepTools(build, dir, cas, lock, lock, RepoGroupBuilder.buildFor(build, null, cas));
    }

    /** A newer Boot published beside the one the project resolved: the loader is the project's. */
    @Test
    void a_grails_jars_loader_is_the_boot_the_lock_resolved(@TempDir Path tmp) throws Exception {
        for (String tool : LOADERS) {
            upstream.metadata(BOOT, tool, "4.1.1", "4.2.0")
                    .jar(BOOT, tool, "4.1.1")
                    .jar(BOOT, tool, "4.2.0");
        }
        JkBuild grails = module(tmp, "[java.grails]\nversion = \"8.0.0\"\n", BOOT);

        Lockfile locked = pin(tmp, grails, bootLock(), null);

        assertThat(locked.tools())
                .extracting(t -> t.coordinate() + ":" + t.version())
                .containsExactly(BOOT + ":spring-boot-loader:4.1.1");
        assertThat(packagerTools(tmp, grails, locked)).containsOnlyKeys("spring-boot-loader");
    }

    /** A Spring Boot module: 4.1.1 locked, 4.2.0 published beside it. */
    private JkBuild boot(Path dir, String selector) throws IOException {
        for (String tool : LOADERS) {
            upstream.metadata(BOOT, tool, "4.1.1", "4.2.0")
                    .jar(BOOT, tool, "4.1.1")
                    .jar(BOOT, tool, "4.2.0");
        }
        return module(dir, "[java.spring-boot]\nversion = \"" + selector + "\"\n", BOOT);
    }

    private Lockfile bootLock() {
        return new Lockfile(List.of(new Lockfile.Artifact(
                BOOT + ":spring-boot",
                "4.1.1",
                "central+" + http.base(),
                "sha256:abcd",
                null,
                List.of(Scope.MAIN),
                List.of(),
                BOOT + ":spring-boot-dependencies:4.1.1")));
    }

    /**
     * Offline, another platform's tool that is not on this machine: the row the lock had for it stays,
     * and one it had none for is said to be left out; at another version nobody can say whether it is
     * published, so the lock fails naming it. Online, one not published is no row.
     */
    @Test
    void another_platforms_tool_is_never_dropped_for_want_of_an_answer(@TempDir Path tmp) throws Exception {
        String here = Interpolation.Host.current().osArch();
        List<String> others = Interpolation.Host.LOCKED.stream()
                .map(h -> h.osArch())
                .filter(c -> !c.equals(here))
                .toList();
        String unpublished = others.getFirst();
        for (String v : List.of("1.0", "1.1")) {
            upstream.pom(GEN, "gen-bin", v, MavenStub.emptyPom(GEN, "gen-bin", v));
            upstream.bytes(MavenStub.path(GEN, "gen-bin", v, "-" + here + ".exe"), bytes(here + v));
            for (String c : others) {
                if (!c.equals(unpublished))
                    upstream.bytes(MavenStub.path(GEN, "gen-bin", v, "-" + c + ".exe"), bytes(c + v));
            }
        }
        Lockfile online = pin(tmp, binary(tmp, "1.0"), Lockfile.EMPTY, null);
        assertThat(online.tools())
                .singleElement()
                .satisfies(row -> assertThat(row.sha256().keySet())
                        .contains(here)
                        .containsAll(others.subList(1, others.size()))
                        .doesNotContain(unpublished));
        assertThat(leftOut).containsExactly(GEN + ":gen-bin 1.0 (" + unpublished + ")");

        // This host's own 1.1 is on this machine; no other platform's is.
        RepoGroupBuilder.buildFor(binary(tmp, "1.1"), null, new Cas(tmp.resolve("cas")))
                .tryFetchArtifact(new Coordinate(GEN, "gen-bin", "1.1", here, "exe"));
        forgetFetches();
        Session offline = SessionContext.current().withConfig(JkConfig.empty().withOffline(true));

        Lockfile again = SessionContext.where(offline, () -> pin(tmp, binary(tmp, "1.0"), Lockfile.EMPTY, online));
        assertThat(again.tools()).isEqualTo(online.tools());
        assertThat(warned)
                .singleElement()
                .asString()
                .contains("holds no row of " + GEN + ":gen-bin 1.0 (" + unpublished + ")", "this run is offline");

        assertThatThrownBy(() ->
                        SessionContext.where(offline, () -> pin(tmp, binary(tmp, "1.1"), Lockfile.EMPTY, online)))
                .hasMessageContaining(GEN + ":gen-bin:1.1")
                .hasMessageContaining("offline");
    }

    /** A URL that answers 404 is not published for that platform; one that fails otherwise is not known. */
    @Test
    void another_platforms_url_is_left_out_only_where_it_is_not_there(@TempDir Path tmp) throws Exception {
        String here = Interpolation.Host.current().osArch();
        PluginTableRegistry.putBuiltIn(
                PluginDescriptors.parse("""
            [plugin]
            id      = "bin"
            table   = "bin"
            version = "1.0.0"

            [[contribute.step-dependency]]
            artifact = "bin"
            url      = "%s/tool-${host.os-arch}.zip"
            """.formatted(http.baseUrl().replaceAll("/$", "")), "bin"), null);
        JkBuild build = module(tmp, "[java.bin]\n", GEN);
        http.serve("/tool-" + here + ".zip", here);
        Lockfile online = pin(tmp, build, Lockfile.EMPTY, null);
        assertThat(online.tools()).hasSize(1);

        Session offline = SessionContext.current().withConfig(JkConfig.empty().withOffline(true));
        assertThatThrownBy(() -> SessionContext.where(offline, () -> pin(tmp, build, Lockfile.EMPTY, null)))
                .hasMessageContaining("offline");
        assertThat(SessionContext.where(offline, () -> pin(tmp, build, Lockfile.EMPTY, online))
                        .tools())
                .isEqualTo(online.tools());
        assertThat(warned).allSatisfy(w -> assertThat(w).contains("holds no row of " + http.baseUrl()));
        assertThat(warned).isNotEmpty();
    }

    /** A module of a plugin whose one step tool is an executable per operating system and architecture. */
    private JkBuild binary(Path dir, String version) throws IOException {
        PluginTableRegistry.putBuiltIn(PluginDescriptors.parse("""
            [plugin]
            id      = "bin"
            table   = "bin"
            version = "1.0.0"

            [schema]
            version = { type = "string", default = "1.0" }

            [[contribute.step-dependency]]
            artifact   = "bin"
            coordinate = "com.example.gen:gen-bin:${config.version}:${host.os-arch}!exe"
            """, "bin"), null);
        return module(dir, "[java.bin]\nversion = \"" + version + "\"\n", GEN);
    }

    /** A module of a plugin whose one step tool is the closure of {@code gen-cli} over {@code gen-core}. */
    private JkBuild generator(Path dir) throws IOException {
        PluginTableRegistry.putBuiltIn(PluginDescriptors.parse("""
            [plugin]
            id      = "gen"
            table   = "gen"
            version = "1.0.0"

            [schema]
            version = { type = "string", default = "1.0" }

            [[contribute.step-dependency]]
            artifact   = "generator"
            coordinate = "com.example.gen:gen-cli:${config.version}"
            transitive = true
            """, "gen"), null);
        upstream.metadata(GEN, "gen-cli", "1.0")
                .pom(GEN, "gen-cli", "1.0", dependingOn(GEN, "gen-cli", "1.0", "gen-core", "2.0"))
                .bytes(MavenStub.path(GEN, "gen-cli", "1.0", ".jar"), bytes("cli"))
                .metadata(GEN, "gen-core", "2.0")
                .pom(GEN, "gen-core", "2.0", MavenStub.emptyPom(GEN, "gen-core", "2.0"))
                .bytes(MavenStub.path(GEN, "gen-core", "2.0", ".jar"), bytes("core"));
        return module(dir, "[java.gen]\n", GEN);
    }

    /** A module of a plugin whose tool floats with its companion and BOM; the test serves their model. */
    private JkBuild family(Path dir) throws IOException {
        PluginTableRegistry.putBuiltIn(PluginDescriptors.parse("""
            [plugin]
            id      = "fam"
            table   = "fam"
            version = "1.0.0"

            [schema]
            version = { type = "string", default = "1.0" }

            [[contribute.step-dependency]]
            artifact   = "fam"
            coordinate = "com.example.fam:fam-core:^${config.version}"
            with       = ["com.example.fam:fam-resolver:^${config.version}"]
            transitive = true
            managed-by = "com.example.fam:fam-bom:^${config.version}"
            """, "fam"), null);
        for (String module : List.of("fam-core", "fam-resolver", "fam-bom", "fam-model")) {
            upstream.metadata(FAM, module, "1.0", "1.1");
        }
        for (String v : List.of("1.0", "1.1")) {
            upstream.pom(FAM, "fam-bom", v, MavenStub.bom(FAM, "fam-bom", v, List.of(FAM + ":fam-model:" + v)));
            upstream.pom(FAM, "fam-core", v, dependingOn(FAM, "fam-core", v, "fam-model", v));
            upstream.pom(FAM, "fam-resolver", v, dependingOn(FAM, "fam-resolver", v, "fam-model", v));
        }
        return module(dir, "[java.fam]\n", FAM);
    }

    private JkBuild module(Path dir, String table, String group) throws IOException {
        Files.writeString(dir.resolve("jk.toml"), """
            name    = "app"
            version = "0.1.0"

            [java]
            group   = "com.example"
            version = 25

            [java.repositories.stub]
            url = "%s"
            groups = ["%s"]
            allow-insecure = true

            %s""".formatted(http.baseUrl(), group, table));
        return JkBuildParser.parse(dir.resolve("jk.toml"));
    }

    private static String dependingOn(String group, String artifact, String version, String on, String onVersion) {
        return """
            <project><modelVersion>4.0.0</modelVersion>
              <groupId>%1$s</groupId><artifactId>%2$s</artifactId><version>%3$s</version>
              <dependencies>
                <dependency><groupId>%1$s</groupId><artifactId>%4$s</artifactId><version>%5$s</version></dependency>
              </dependencies>
            </project>\
            """.formatted(group, artifact, version, on, onVersion);
    }

    private static byte[] bytes(String what) {
        return ("jar " + what).getBytes(StandardCharsets.UTF_8);
    }
}
