// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.web;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Processes;
import cc.jumpkick.testing.RepoRoot;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import java.util.stream.Stream;
import org.junit.jupiter.api.Assumptions;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.MethodSource;

/**
 * The dashboard's headless JS suites — every {@code src/test/js/*.test.mjs} under {@code node
 * --test}, one suite per parameterized case. This is the only harness: the four per-module copies
 * it replaced each carried their own {@code nodeAvailable()} guard that turned a missing Node into
 * a silent green.
 *
 * <p><b>Node is mandatory.</b> The module declares {@code node = 24}, so jk runs this class with
 * the locked Node.js first on {@code PATH} and {@code NODE_HOME} naming it; absent Node the class
 * fails loudly.
 *
 * <p>Staging: the SPA's shipped assets are copied once into a {@code type:module} temp dir (a bare
 * {@code .js} import is CommonJS, and every suite's top-level {@code import} would throw).
 * {@code JK_APP_DIR} names that directory, and a suite reaches any module, {@code index.html}, the
 * vendored libraries (or the manifest and stylesheet) through it. Adding a module or a suite needs no change here.
 *
 * <p>Paths resolve against the checkout root, never {@code user.dir}: a workspace build runs
 * tests with CWD at the engine state dir. See {@link RepoRoot}.
 */
class WebClientJsTest {

    private static final Path WEB_ASSETS = Path.of("src/main/resources/web");

    /** The in-DOM Vue template and the SPA's single {@code <script type="module">} entry point. */
    private static final String SHELL = "index.html";

    /** The web app manifest, which pwa.test.mjs reads. */
    private static final String MANIFEST = "manifest.webmanifest";

    /** The stylesheet, which modal.test.mjs reads for the dialog sizing and page-lock rules. */
    private static final String STYLES = "style.css";

    /** The libraries the jar carries as published, each in a directory of its own. */
    private static final String VENDOR = "vendor";

    private static final Path JS_SUITES = Path.of("src/test/js");

    /** Node's TAP epilogue: {@code # tests 94}, {@code # fail 0}. */
    private static final Pattern TAP_COUNT = Pattern.compile("(?m)^# (tests|fail) (\\d+)$");

    /** A failed case in node's TAP output: {@code not ok 3 - a named error frame is an event}. */
    private static final Pattern NOT_OK = Pattern.compile("(?m)^\\s*not ok \\d+ - (.+)$");

    /** A suite's own {@code test('…', …)} declarations, at any nesting. */
    private static final Pattern TEST_DECL = Pattern.compile("^\\s*test\\(");

    @TempDir
    static Path stage;

    /** {@code JK_*} paths into {@link #stage}, one entry per staged SPA module. */
    private static Map<String, String> nodeEnv;

    @BeforeAll
    static void requireNodeAndStageTheSpa() throws IOException {
        Optional<Integer> installed = installedNodeMajor();
        if (installed.isEmpty()) {
            throw new AssertionError("no `node` to run the dashboard's JS suites: jk provisions the one "
                    + "clients/web/jk.toml declares, so run them through `jk test -m jk-web`.");
        }
        // The gate reads the module's pin for real: a contributor on another major would otherwise
        // run the suites under a runtime CI never sees, with a pin-named test staying green throughout.
        int required = requiredNodeMajor();
        if (installed.get() != required) {
            throw new AssertionError("the dashboard's JS suites run on Node " + installed.get()
                    + " here, but the gate pins Node " + requiredNodeVersion()
                    + " (clients/web/jk.toml's node), which jk provisions for `jk test -m jk-web`.");
        }

        Path assets = moduleRoot().resolve(WEB_ASSETS);
        for (Path module : filesEndingIn(assets, ".js")) {
            Files.copy(module, stage.resolve(module.getFileName().toString()));
        }
        // The shell too: shell.test.mjs reads it to check that index.html's one module entry point
        // reaches every file the dashboard ships, and calls nothing the root component dropped.
        Files.copy(assets.resolve(SHELL), stage.resolve(SHELL));
        Files.copy(assets.resolve(MANIFEST), stage.resolve(MANIFEST));
        Files.copy(assets.resolve(STYLES), stage.resolve(STYLES));
        // The vendored libraries, which monaco.js imports by path.
        Path vendor = assets.resolve(VENDOR);
        try (Stream<Path> tree = Files.walk(vendor)) {
            for (Path p : tree.toList()) {
                Path to = stage.resolve(VENDOR).resolve(vendor.relativize(p).toString());
                if (Files.isDirectory(p)) Files.createDirectories(to);
                else Files.copy(p, to);
            }
        }
        Files.writeString(stage.resolve("package.json"), "{\"type\":\"module\"}\n");
        nodeEnv = Map.of("JK_APP_DIR", stage.toString());
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("jsSuites")
    void js_suite_passes(String name, Path suite) throws Exception {
        String output = runNode(suite);
        Map<String, Integer> counts = tapCounts(output);
        // `fail 0` is also what a suite reports when it ran nothing: an empty file, an import that
        // died, an early exit. Hold the run to the file's own declarations — every `test(...)` in
        // the source has to show up in node's count, or the green is an artifact.
        long declared = declaredTests(suite);
        assertThat(declared).as("%s declares no test(...) cases", name).isPositive();
        assertThat(counts.get("tests"))
                .as("%s declares %d test(...) cases; node ran fewer%n%s", name, declared, output)
                .isNotNull()
                .isGreaterThanOrEqualTo((int) declared);
        assertThat(counts.get("fail")).as("%s%n%s", name, output).isZero();
    }

    /**
     * Regression: the fold layer normalizes the wire's {@code task} vocabulary back to {@code
     * step}/{@code steps}, and a component reading the FOLDED model must use the folded names or it
     * silently renders empty (Vue resolves an unknown field to undefined). Scanned across every
     * module rather than one file, so moving a template between modules cannot mute the check.
     */
    @Test
    void components_read_the_folded_vocabulary() throws Exception {
        String spa = concatModules();
        assertThat(spa).contains("openPhase.steps").contains("mod.steps").contains("d.step)");
        assertThat(spa)
                .doesNotContain("openPhase.tasks")
                .doesNotContain("mod.tasks")
                .doesNotContain("d.task)");
    }

    /** Every shipped {@code .js} module, concatenated — for the checks that are about the SPA, not a file. */
    private static String concatModules() throws IOException {
        StringBuilder all = new StringBuilder();
        for (Path module : filesEndingIn(moduleRoot().resolve(WEB_ASSETS), ".js")) {
            all.append(Files.readString(module)).append('\n');
        }
        return all.toString();
    }

    /**
     * The history table's Tests column renders from the journal's nested {@code tests} object — the
     * one wire spelling of a test count. The SPA cannot import Java, so it hand-types every
     * field name; naming the retired flat spellings here is what stops one creeping back into a
     * template, where Vue resolves an unknown field to undefined and the column silently shows an
     * em dash forever.
     */
    @Test
    void the_history_table_reads_the_nested_test_counts() throws Exception {
        String html = Files.readString(moduleRoot().resolve(WEB_ASSETS).resolve("index.html"));

        assertThat(html).contains("r.tests.succeeded").contains("r.tests.total");
        for (String retired : List.of(
                "testsFailed",
                "testFailed",
                "testsTotal",
                "testTotal",
                "testsSucceeded",
                "testSucceeded",
                "testsSkipped",
                "testSkipped")) {
            assertThat(html)
                    .as("index.html must not read the retired flat spelling %s", retired)
                    .doesNotContain(retired);
        }
    }

    /** One case per {@code *.test.mjs}, discovered — a new suite is picked up by existing. */
    static Stream<Object[]> jsSuites() throws IOException {
        List<Path> suites = filesEndingIn(moduleRoot().resolve(JS_SUITES), ".test.mjs");
        if (suites.isEmpty()) {
            throw new IOException("no *.test.mjs under " + moduleRoot().resolve(JS_SUITES));
        }
        return suites.stream().map(p -> new Object[] {p.getFileName().toString(), p});
    }

    /** Runs one suite with the TAP reporter (deterministic to parse, unlike the TTY-sensitive default). */
    private static String runNode(Path suite) throws IOException, InterruptedException {
        ProcessBuilder builder = new ProcessBuilder(
                        node(),
                        "--test",
                        "--test-reporter=tap",
                        suite.toAbsolutePath().toString())
                .redirectErrorStream(true)
                .directory(stage.toFile());
        builder.environment().putAll(nodeEnv);
        Processes.Captured node = Processes.capture(builder, Duration.ofSeconds(60));
        String output = node.output();
        assertThat(node.timedOut())
                .as("node --test %s finished%n%s", suite.getFileName(), output)
                .isFalse();
        assertThat(node.exit())
                .as("node --test %s exit status, failing: %s%n%s", suite.getFileName(), failing(output), output)
                .isZero();
        return output;
    }

    /**
     * The {@code node} to run: {@code NODE_HOME}'s when jk provides one (the locked install), else
     * whatever {@code PATH} resolves.
     */
    static String node() {
        String home = System.getenv("NODE_HOME");
        if (home == null || home.isBlank()) return "node";
        Path root = Path.of(home);
        Path bin = root.resolve("bin").resolve("node");
        return Files.isRegularFile(bin)
                ? bin.toString()
                : root.resolve("node.exe").toString();
    }

    @Test
    void a_failed_suite_names_its_failing_cases_on_the_first_line() {
        String tap = "TAP version 13\nok 1 - fine\nnot ok 2 - a drain delivers\n  ---\n"
                + "    not ok 1 - nested case\n# fail 2\n";
        assertThat(failing(tap)).isEqualTo("a drain delivers; nested case");
        assertThat(failing("ok 1 - fine\n")).isEqualTo("none reported");
    }

    @Test
    void the_suites_run_on_the_node_jk_provisions() {
        String home = System.getenv("NODE_HOME");
        Assumptions.assumeTrue(home != null && !home.isBlank(), "run outside jk: no NODE_HOME");
        assertThat(Path.of(node())).as("the locked Node.js, not the host's").startsWith(Path.of(home));
        assertThat(System.getenv("PATH")).as("NODE_HOME's bin leads PATH").startsWith(home);
    }

    /** {@code test(...)} cases the suite source declares — the floor node's run has to clear. */
    private static long declaredTests(Path suite) throws IOException {
        try (Stream<String> lines = Files.lines(suite)) {
            return lines.filter(l -> TEST_DECL.matcher(l).find()).count();
        }
    }

    /**
     * The names of the cases node's TAP output reports {@code not ok}, on one line: a gate's summary
     * keeps a failure's first line, and the exit status alone named no case.
     */
    static String failing(String output) {
        List<String> names =
                NOT_OK.matcher(output).results().map(m -> m.group(1)).toList();
        return names.isEmpty() ? "none reported" : String.join("; ", names);
    }

    private static Map<String, Integer> tapCounts(String output) {
        Map<String, Integer> counts = new LinkedHashMap<>();
        Matcher m = TAP_COUNT.matcher(output);
        while (m.find()) {
            counts.put(m.group(1), Integer.parseInt(m.group(2)));
        }
        return counts;
    }

    private static List<Path> filesEndingIn(Path dir, String suffix) throws IOException {
        try (Stream<Path> entries = Files.list(dir)) {
            return entries.filter(p -> p.getFileName().toString().endsWith(suffix))
                    .sorted()
                    .toList();
        }
    }

    /** The major of the {@code node} on PATH ({@code v24.15.0} → 24), or empty when there is none. */
    private static Optional<Integer> installedNodeMajor() {
        String out = Processes.outputIfOk(List.of(node(), "--version"), Duration.ofSeconds(10));
        if (out == null) return Optional.empty();
        Matcher m = Pattern.compile("^v?(\\d+)").matcher(out.trim());
        return m.find() ? Optional.of(Integer.parseInt(m.group(1))) : Optional.empty();
    }

    /** The leading integer of the module's Node pin ({@code 24} or {@code "24.15.0"} → 24). */
    static int requiredNodeMajor() {
        Matcher m = Pattern.compile("^v?(\\d+)").matcher(requiredNodeVersion());
        if (!m.find()) {
            throw new AssertionError(
                    "clients/web/jk.toml's node does not start with a Node major: " + requiredNodeVersion());
        }
        return Integer.parseInt(m.group(1));
    }

    /** The {@code node} that {@code clients/web/jk.toml} declares: the Node.js jk provisions for these suites. */
    static String requiredNodeVersion() {
        try {
            Matcher m = Pattern.compile("(?m)^node\\s*=\\s*\"?([^\"\\s#]+)")
                    .matcher(Files.readString(moduleRoot().resolve("jk.toml")));
            if (m.find()) return m.group(1);
        } catch (IOException ignored) {
            // fall through to the placeholder, which fails the major parse naming the file
        }
        return "the node in clients/web/jk.toml";
    }

    /** The {@code clients/web} module directory, named from the checkout root. See {@link RepoRoot}. */
    static Path moduleRoot() {
        return RepoRoot.dir(WebClientJsTest.class, "clients/web");
    }
}
