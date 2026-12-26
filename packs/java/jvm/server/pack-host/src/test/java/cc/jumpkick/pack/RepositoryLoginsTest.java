// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.ToolJars;
import cc.jumpkick.jsonl.JsonFields;
import cc.jumpkick.plugin.Plugin;
import cc.jumpkick.plugin.RepositoryRoute;
import cc.jumpkick.plugin.protocol.PluginProtocol;
import cc.jumpkick.plugin.protocol.SpecWriter;
import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.io.InputStream;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.ArrayList;
import java.util.Base64;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;

/**
 * A plugin step's routed repositories reach its own resolver with their logins, handed at run
 * time: in the host's memory to an in-host plugin, on a forked plugin's standard input. A fake
 * repository that answers 401 without the login (Basic for one repository, Bearer for the other)
 * serves the fixture with them and refuses it without; the logins appear in neither the spec file,
 * the fork's command line nor its environment; a declared plugin is never handed one and its step
 * is refused naming the repository.
 */
@DisabledOnOs(OS.WINDOWS)
class RepositoryLoginsTest {

    private static final String USER = "ci-fake";
    private static final String PASSWORD = "fake-pw-6d1e0b";
    private static final String TOKEN = "fake-token-4a9c27";

    @TempDir
    static Path dir;

    private static HttpServer server;
    private static String base;
    private static List<Path> classpath;
    private static InHostPlugins.Loaded loaded;

    @BeforeAll
    static void start() throws Exception {
        server = HttpServer.create(new InetSocketAddress(InetAddress.getLoopbackAddress(), 0), 0);
        String basic =
                "Basic " + Base64.getEncoder().encodeToString((USER + ":" + PASSWORD).getBytes(StandardCharsets.UTF_8));
        server.createContext("/basic", x -> answer(x, basic));
        server.createContext("/bearer", x -> answer(x, "Bearer " + TOKEN));
        server.start();
        base = "http://127.0.0.1:" + server.getAddress().getPort();

        Path jars = Files.createDirectories(dir.resolve("plugin"));
        Set<Path> sources = new LinkedHashSet<>();
        for (Class<?> c : List.of(Plugin.class, ChildEnv.class, JsonFields.class, Nullable.class)) {
            sources.add(ToolJars.codeSource(c));
        }
        List<Path> cp = new ArrayList<>();
        Path fixture = jars.resolve("login-fixture.jar");
        try (JarOutputStream j = new JarOutputStream(Files.newOutputStream(fixture))) {
            String cls = LoginFixturePlugin.class.getName().replace('.', '/') + ".class";
            j.putNextEntry(new JarEntry(cls));
            try (InputStream in = LoginFixturePlugin.class.getClassLoader().getResourceAsStream(cls)) {
                assertThat(in).isNotNull();
                in.transferTo(j);
            }
            j.putNextEntry(new JarEntry("META-INF/services/" + Plugin.class.getName()));
            j.write((LoginFixturePlugin.class.getName() + "\n").getBytes(StandardCharsets.UTF_8));
        }
        cp.add(fixture);
        int n = 0;
        for (Path src : sources) cp.add(asJar(src, jars.resolve("lib-" + n++ + ".jar")));
        classpath = List.copyOf(cp);
        loaded = InHostPlugins.loaded("login-fixture-test", () -> cp);
    }

    @AfterAll
    static void stop() {
        if (server != null) server.stop(0);
    }

    private static void answer(HttpExchange x, String want) throws IOException {
        String got = x.getRequestHeaders().getFirst("Authorization");
        int status = want.equals(got) ? 200 : 401;
        x.sendResponseHeaders(status, -1);
        x.close();
    }

    /** The two routes and their logins as the worker holds them once jkd answered. */
    private static Map<String, String[]> logins() {
        return Map.of(
                "corp\n" + base + "/basic", new String[] {USER, PASSWORD},
                "gh\n" + base + "/bearer", new String[] {null, TOKEN});
    }

    private static Path spec(String name) throws IOException {
        Path spec = dir.resolve(name + ".jsonl");
        Files.write(
                spec,
                new SpecWriter()
                        .op(PluginProtocol.OP_RUN_STEP, "resolve", "login-fixture")
                        .repository(RepositoryRoute.anonymous("corp", URI.create(base + "/basic")))
                        .repository(RepositoryRoute.anonymous("gh", URI.create(base + "/bearer")))
                        .lines(),
                StandardCharsets.UTF_8);
        return spec;
    }

    private static void noSecretIn(String what, String text) {
        assertThat(text).as(what).doesNotContain(PASSWORD).doesNotContain(TOKEN);
    }

    @Test
    void an_in_host_plugin_is_handed_the_logins_in_memory() throws Exception {
        Path with = spec("in-host-with");
        PluginFork.Result r = InHostPlugins.run(
                loaded,
                "login-fixture",
                LoginFixturePlugin.PREFIX,
                with,
                new PluginFork.Lines(LoginFixturePlugin.PREFIX, null, null),
                () -> false,
                null,
                logins());
        assertThat(r.exit()).as(r.failure()).isZero();
        assertThat(Files.readAllLines(Path.of(with + ".out"))).containsExactly("corp 200", "gh 200");
        noSecretIn("the spec file", Files.readString(with));

        Path without = spec("in-host-without");
        r = InHostPlugins.run(
                loaded,
                "login-fixture",
                LoginFixturePlugin.PREFIX,
                without,
                new PluginFork.Lines(LoginFixturePlugin.PREFIX, null, null),
                () -> false,
                null,
                Map.of());
        assertThat(r.exit()).isZero();
        assertThat(Files.readAllLines(Path.of(without + ".out"))).containsExactly("corp 401", "gh 401");

        // The next run on the thread is handed nothing of the last one's.
        Path after = spec("in-host-after");
        InHostPlugins.run(
                loaded,
                "login-fixture",
                LoginFixturePlugin.PREFIX,
                after,
                new PluginFork.Lines(LoginFixturePlugin.PREFIX, null, null),
                () -> false,
                null);
        assertThat(Files.readAllLines(Path.of(after + ".out"))).containsExactly("corp 401", "gh 401");
    }

    @Test
    void a_forked_plugin_reads_the_logins_from_its_standard_input_and_nowhere_else() throws Exception {
        Path with = spec("fork-with");
        String javaHome = System.getProperty("java.home");
        List<String> tail = new ArrayList<>();
        PluginFork.Result r = PluginFork.fork(
                "login-fixture",
                classpath,
                false,
                LoginFixturePlugin.PREFIX,
                with,
                javaHome,
                null,
                null,
                () -> false,
                null,
                logins());
        tail.addAll(r.tail());
        assertThat(r.exit()).as(r.failure()).isZero();
        assertThat(Files.readAllLines(Path.of(with + ".out"))).containsExactly("corp 200", "gh 200");
        assertThat(Files.readAllLines(Path.of(with + ".proc")))
                .as("the fork's command line and environment")
                .containsExactly("command-line false", "environment false");
        noSecretIn("the spec file", Files.readString(with));
        noSecretIn("the fork's output", String.join("\n", tail));

        Path without = spec("fork-without");
        r = PluginFork.fork(
                "login-fixture",
                classpath,
                false,
                LoginFixturePlugin.PREFIX,
                without,
                javaHome,
                null,
                null,
                () -> false,
                null,
                Map.of());
        assertThat(r.exit()).as(r.failure()).isZero();
        assertThat(Files.readAllLines(Path.of(without + ".out"))).containsExactly("corp 401", "gh 401");
    }

    @Test
    void a_declared_plugin_is_never_handed_a_login() throws Exception {
        Path spec = spec("declared");
        assertThatThrownBy(() -> PluginFork.fork(
                        "login-fixture",
                        classpath,
                        true,
                        "",
                        spec,
                        System.getProperty("java.home"),
                        null,
                        null,
                        () -> false,
                        null,
                        logins()))
                .hasMessageContaining("a declared plugin is not handed logins");
        assertThat(Path.of(spec + ".out")).doesNotExist();
    }

    /** A secret the plugin's own table names is its own, whoever wrote the plugin. */
    @Test
    void a_declared_plugin_reads_its_own_tables_secret_from_its_standard_input() throws Exception {
        Path spec = spec("own-secret");
        StepSecrets secrets = StepSecrets.read(J.obj("db-password", "DB_PASSWORD"), Map.of("DB_PASSWORD", TOKEN)::get);
        PluginFork.Result r = PluginFork.fork(
                "login-fixture",
                classpath,
                true,
                LoginFixturePlugin.PREFIX,
                spec,
                System.getProperty("java.home"),
                null,
                null,
                () -> false,
                null,
                secrets.beside(Map.of()));
        assertThat(r.exit()).as(r.failure()).isZero();
        assertThat(Path.of(spec + ".own")).hasContent(TOKEN);
        assertThat(Files.readAllLines(Path.of(spec + ".proc")))
                .containsExactly("command-line false", "environment false");
        noSecretIn("the spec file", Files.readString(spec));
    }

    @Test
    void a_secret_is_masked_in_what_the_run_says_and_an_unset_one_is_named() {
        StepSecrets secrets = StepSecrets.read(
                J.obj("db-password", "DB_PASSWORD", "other", "OTHER"),
                Map.of("DB_PASSWORD", TOKEN, "OTHER", TOKEN + "-longer")::get);
        PluginFork.Result r = secrets.mask(new PluginFork.Result(
                1, List.of(), "login with " + TOKEN + " failed", List.of("tried " + TOKEN + "-longer")));
        assertThat(r.failure()).isEqualTo("login with *** failed\ntried ***");
        assertThat(secrets.env(J.obj("PGPASSWORD", "db-password", "NONE", "absent")))
                .isEqualTo(Map.of("PGPASSWORD", TOKEN));
        assertThatThrownBy(() -> StepSecrets.read(J.obj("db-password", "DB_PASSWORD"), name -> null))
                .hasMessageContaining("DB_PASSWORD (db-password)")
                .hasMessageContaining(".env");
    }

    @Test
    void jkds_answer_is_read_and_a_withheld_login_refuses_a_declared_plugins_step() {
        RepositoryLogins.Handed h = RepositoryLogins.handed(J.obj(
                "logins",
                List.of(
                        J.obj(
                                "realm",
                                "corp",
                                "url",
                                base + "/basic",
                                "scheme",
                                "basic",
                                "username",
                                USER,
                                "secret",
                                PASSWORD),
                        J.obj("realm", "gh", "url", base + "/bearer", "scheme", "bearer", "secret", TOKEN),
                        J.obj("realm", "priv", "url", base + "/priv", "withheld", true))));
        assertThat(h.logins().get("corp\n" + base + "/basic")).containsExactly(USER, PASSWORD);
        assertThat(h.logins().get("gh\n" + base + "/bearer")).containsExactly(null, TOKEN);
        assertThat(h.withheld()).containsExactly("priv");

        assertThat(RepositoryLogins.refusal("acme", "gen", false, h)).isNull();
        String refused = RepositoryLogins.refusal("acme", "gen", true, h);
        assertThat(refused)
                .contains("plugin acme's step gen needs the login for priv; third-party plugins are not given logins");
        noSecretIn("the refusal", refused);
        assertThat(RepositoryLogins.refusal("acme", "gen", true, RepositoryLogins.Handed.NONE))
                .isNull();

        String stdin = RepositoryLogins.stdin(logins());
        assertThat(stdin.lines()).hasSize(2);
    }

    @Test
    void the_plan_names_the_repositories_and_withholds_them_from_a_declared_plugin() {
        List<Object> rows = List.of(
                J.obj("id", "corp", "url", base + "/basic", "proxy", "http://proxy.example:3128"),
                J.obj("id", "gh", "url", base + "/bearer"),
                // A file repository takes no login: no realm for it.
                J.obj("id", "local", "url", "file:///var/tmp/m2/"));
        assertThat(StepRoutes.logins(rows, false))
                .containsExactly(
                        J.obj("realm", "corp", "url", base + "/basic"), J.obj("realm", "gh", "url", base + "/bearer"));
        assertThat(StepRoutes.logins(rows, true))
                .allSatisfy(o -> assertThat(o).isInstanceOfSatisfying(Map.class, m -> assertThat(m.get("withheld"))
                        .isEqualTo(true)));
        assertThat(StepRoutes.logins(List.of(), false)).isNull();
        assertThat(StepRoutes.logins(List.of(J.obj("id", "local", "url", "file:///var/tmp/m2/")), false))
                .isNull();
    }

    /**
     * jkd's store keeps a login per host (`<creds>/host/<host>[_<port>]`), bound to the origins its
     * first line names: the lock-closure path finds it as jkd would, and only for a bound origin
     * and an owner-only file.
     */
    @Test
    void a_host_login_of_jkds_store_is_found_for_its_origin_only() throws Exception {
        Path creds = Files.createDirectories(dir.resolve("creds/host"));
        Path file = creds.resolve("127.0.0.1_8081");
        Files.writeString(file, "basic http://127.0.0.1:8081\nci\n" + PASSWORD + "\n");
        Files.setPosixFilePermissions(file, PosixFilePermissions.fromString("rw-------"));
        var found = RepositoryLogins.hostLogin(dir.resolve("creds"), URI.create("http://127.0.0.1:8081/m2"));
        assertThat(found).isEqualTo(new RepoCredential.Basic("ci", PASSWORD));
        assertThat(RepositoryLogins.hostLogin(dir.resolve("creds"), URI.create("https://127.0.0.1:8081/m2"))
                        .isAnonymous())
                .as("another origin")
                .isTrue();
        Files.setPosixFilePermissions(file, PosixFilePermissions.fromString("rw-r--r--"));
        assertThat(RepositoryLogins.hostLogin(dir.resolve("creds"), URI.create("http://127.0.0.1:8081/m2"))
                        .isAnonymous())
                .as("a file others may read")
                .isTrue();
    }

    /** {@code src} as a jar: itself, or its class directory packed into {@code target}. */
    private static Path asJar(Path src, Path target) throws IOException {
        if (Files.isRegularFile(src)) return src;
        try (JarOutputStream j = new JarOutputStream(Files.newOutputStream(target));
                Stream<Path> files = Files.walk(src)) {
            for (Path f : (Iterable<Path>) files.filter(Files::isRegularFile)::iterator) {
                j.putNextEntry(new JarEntry(src.relativize(f).toString().replace('\\', '/')));
                Files.copy(f, j);
            }
        }
        return target;
    }
}
