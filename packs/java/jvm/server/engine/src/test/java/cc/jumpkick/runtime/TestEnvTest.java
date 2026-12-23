// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.RequestShell;
import cc.jumpkick.config.SearchCeiling;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.engine.plugin.WorkerEnv;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.model.EnvDecl;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.runtime.base.TestEnv;
import cc.jumpkick.task.ActionCache;
import cc.jumpkick.task.ClasspathFingerprint;
import cc.jumpkick.util.KeychainSandbox;
import cc.jumpkick.util.TestHomes;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * What a forked test JVM sees.
 *
 * <p>The default is the point. A test JVM inherits the engine's environment, so without the sandbox
 * a suite would read the developer's real {@code JK_HOME} and be able to write the real local m2.
 * The sandbox redirects that per module, so no project has to remember it.
 */
class TestEnvTest {

    /** A name no environment sets — asserted, not assumed, so a stray export cannot green this file. */
    private static final String UNSET = "JK_UNSET_ON_PURPOSE";

    @BeforeAll
    static void the_unset_variable_really_is_unset() {
        // Asserted, not assumed: a stray export would otherwise turn the two strictness tests green
        // without exercising the unset path at all.
        assertThat(System.getenv(UNSET)).isNull();
    }

    /**
     * The home is sandboxed and it is <b>outside the project</b>: jk's layout inside a source tree is
     * a plausible target for a stray {@code git} command, which resolves upward to the enclosing
     * repository. {@code TestHomes} owns the location; what this pins is that the environment points
     * at it and not under {@code tmp}.
     */
    @Test
    void jk_home_and_m2_are_sandboxed_outside_the_project(@TempDir Path tmp) throws Exception {
        JkBuild project = project(tmp, "");
        var env = TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project))
                .extras();

        Path sandbox = TestHomes.pathFor(tmp);
        assertThat(env.get("JK_HOME")).isEqualTo(sandbox.toString());
        assertThat(env.get("JK_JDKS_DIR")).isEqualTo(sandbox.resolve("jdks").toString());
        assertThat(env.get("JK_M2_LOCAL"))
                .as("Central's jars live in the local repository: the sandbox store's pooled central tree")
                .isEqualTo(sandbox.resolve("store/repos/central").toString());
        assertThat(env.get("JK_HOME"))
                .as("not inside the project under test — the whole point")
                .doesNotStartWith(tmp.toAbsolutePath().toString());
        // Never the real product home either.
        assertThat(env.get("JK_HOME")).doesNotContain(System.getProperty("user.home") + "/.jk/store");
        assertThat(env.get("JK_HTTP_ENABLED")).isEqualTo("false");
        assertThat(env.get("JK_HTTP_PORT")).isEqualTo("0");
        // A nested engine never updates the sandbox's jk from the release site.
        assertThat(env.get("JK_SELF_UPDATE")).isEqualTo("never");
    }

    /**
     * The engine's own roots never reach a test JVM. {@link WorkerEnv} lets the engine's {@code
     * JK_STATE_DIR}, {@code JK_STORE_DIR} and {@code JK_CACHE_DIR} through by name, so a gate whose
     * engine was started with a private state or store would otherwise hand every suite the
     * engine's real build history — and a nested {@code jk self nuke} the engine's real store.
     */
    @Test
    void the_engines_own_roots_are_replaced_by_the_sandboxes(@TempDir Path tmp) throws Exception {
        JkBuild project = project(tmp, "");
        Map<String, String> engine = Map.of(
                "JK_HOME", "/engine/home",
                "JK_STATE_DIR", "/engine/state",
                "JK_STORE_DIR", "/engine/store",
                "JK_CACHE_DIR", "/engine/cache",
                "JK_JDKS_DIR", "/engine/jdks");
        Map<String, String> env = WorkerEnv.withEngineEnvironment(
                engine, () -> TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project))
                        .environment());

        Path sandbox = TestHomes.pathFor(tmp);
        assertThat(env.get("JK_HOME")).isEqualTo(sandbox.toString());
        assertThat(env.get("JK_STATE_DIR")).isEqualTo(sandbox.resolve("state").toString());
        assertThat(env.get("JK_STORE_DIR")).isEqualTo(sandbox.resolve("store").toString());
        assertThat(env.get("JK_CACHE_DIR")).isEqualTo(sandbox.resolve("cache").toString());
        assertThat(env.get("JK_JDKS_DIR")).isEqualTo(sandbox.resolve("jdks").toString());
        assertThat(env.values()).noneMatch(v -> v.startsWith("/engine/"));
    }

    /**
     * The launcher derives the shared test cache as a sibling of {@code JK_HOME}, so the home cannot be
     * the slot itself: flattening it would give every module on the machine one shared cache.
     */
    @Test
    void the_shared_cache_sibling_of_the_home_stays_per_module(@TempDir Path tmp) throws Exception {
        Path a = tmp.resolve("ws/a");
        Path b = tmp.resolve("ws/b");

        assertThat(TestHomes.pathFor(a).getParent())
                .isNotEqualTo(TestHomes.pathFor(b).getParent());
        assertThat(TestHomes.pathFor(a).getParent()).isEqualTo(TestHomes.slotFor(a));
    }

    @Test
    void the_temp_root_is_jk_owned_outside_the_project_in_its_real_spelling(@TempDir Path tmp) throws Exception {
        // Not the host's: jk cleans it and controls the path's shape, so a /var -> /private/var
        // link cannot split one directory into two spellings. Not under the project either: a
        // test may assume, as under Surefire, that @TempDir is outside its working directory.
        JkBuild project = project(tmp, "");
        var env = TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project))
                .extras();

        Path expected = TestHomes.slotFor(tmp).toRealPath().resolve("tmp");
        assertThat(Path.of(env.get("TMPDIR"))).isEqualTo(expected);
        // All three, because a suite that forks a process hands it the environment: TMP and TEMP
        // are what a Windows child reads, and disagreeing with TMPDIR would put its files elsewhere.
        assertThat(Path.of(env.get("TMP"))).isEqualTo(expected);
        assertThat(Path.of(env.get("TEMP"))).isEqualTo(expected);
        assertThat(expected.startsWith(tmp.toRealPath()))
                .as("outside the project")
                .isFalse();
        assertThat(expected.startsWith(Path.of(env.get("JK_HOME"))))
                .as("outside the sandboxed product home")
                .isFalse();
        assertThat(env.get("TMPDIR")).isNotEqualTo(System.getProperty("java.io.tmpdir"));
    }

    @Test
    void a_fixture_in_a_temp_directory_never_climbs_out_of_the_temp_root(@TempDir Path tmp) throws Exception {
        // A project a test scaffolds under its temp root must not find whatever lies above that
        // root: the search ceiling is the temp root itself and jk's short @TempDir root.
        JkBuild project = project(tmp, "");
        var env = TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project))
                .extras();

        SearchCeiling ceiling = SearchCeiling.parse(env.get(SearchCeiling.ENV));
        Path tmpRoot = Path.of(env.get("TMPDIR"));
        assertThat(ceiling.above(tmpRoot.resolve("junit-1"))).isNull();
        Path shortRoot = Path.of(System.getProperty("user.home"), ".jk-test-tmp");
        assertThat(ceiling.above(shortRoot.resolve("1234"))).isNull();

        // A temp root the module points into its own tree is the ceiling instead, and one the module
        // names itself wins.
        JkBuild scratch = project(tmp, """
                [test]
                env = [{ TMPDIR = "${target}/scratch" }]
                """);
        env = TestEnv.forModuleUnseeded(scratch, tmp, BuildLayout.of(tmp, scratch))
                .extras();
        assertThat(SearchCeiling.parse(env.get(SearchCeiling.ENV)).above(tmp.resolve("target/scratch/x")))
                .isNull();
        JkBuild named = project(tmp, """
                [test]
                env = [{ JK_CEILING_DIRECTORIES = "/somewhere" }]
                """);
        env = TestEnv.forModuleUnseeded(named, tmp, BuildLayout.of(tmp, named)).extras();
        assertThat(env.get(SearchCeiling.ENV)).isEqualTo("/somewhere");
    }

    @Test
    void a_declared_temp_root_overrides_the_sandbox(@TempDir Path tmp) throws Exception {
        // A default, not a wall — same rule as JK_HOME above.
        JkBuild project = project(tmp, """
                [test]
                env = [{ TMPDIR = "${target}/scratch" }]
                """);
        var env = TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project))
                .extras();

        assertThat(Path.of(env.get("TMPDIR")))
                .isEqualTo(tmp.resolve("target/scratch").toAbsolutePath());
    }

    /**
     * git's configuration is the sandbox's: no system file, and a global file under the sandbox home,
     * so a commit in a fixture repository reads no developer identity, signing rule or URL rewrite.
     * A module that needs the caller's names it in {@code [test] env}.
     */
    @Test
    void git_reads_the_sandboxs_configuration_not_the_users(@TempDir Path tmp) throws Exception {
        JkBuild project = project(tmp, "");
        var env = TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project))
                .extras();

        assertThat(env.get("GIT_CONFIG_NOSYSTEM")).isEqualTo("1");
        assertThat(env.get("GIT_CONFIG_GLOBAL"))
                .isEqualTo(TestHomes.pathFor(tmp).resolve("gitconfig").toString());

        JkBuild declared = project(tmp, """
                [test]
                env = [{ GIT_CONFIG_GLOBAL = "${target}/gitconfig" }]
                """);
        var mine = TestEnv.forModuleUnseeded(declared, tmp, BuildLayout.of(tmp, declared))
                .extras();
        assertThat(Path.of(mine.get("GIT_CONFIG_GLOBAL")))
                .isEqualTo(tmp.resolve("target/gitconfig").toAbsolutePath());
    }

    /**
     * The OS keychain is the sandbox's: a test JVM keeps a login's secret in a directory under its
     * sandbox home, and a backend over the user's real keychain refuses there.
     */
    @Test
    void the_keychain_is_the_sandboxs_not_the_users(@TempDir Path tmp) throws Exception {
        JkBuild project = project(tmp, "");
        var env = TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project))
                .extras();

        assertThat(env.get(KeychainSandbox.ENV))
                .isEqualTo(TestHomes.pathFor(tmp).resolve("keychain").toString());
    }

    @Test
    void a_declared_value_overrides_the_sandbox_default(@TempDir Path tmp) throws Exception {
        JkBuild project = project(tmp, """
                [test]
                env = [{ JK_HOME = "${target}/mine", JK_HTTP_ENABLED = "false" }]
                """);
        var env = TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project))
                .extras();

        // ${target} expands to a host path, so on Windows the declared value reads
        // C:\…\target/mine — mixed separators. The contract is the directory named, not the string.
        assertThat(Path.of(env.get("JK_HOME")))
                .isEqualTo(tmp.resolve("target/mine").toAbsolutePath());
        assertThat(env.get("JK_HTTP_ENABLED")).isEqualTo("false");
        // The default the module didn't mention survives: the local repository is the sandbox
        // store's pooled central tree, wherever the declared JK_HOME put the sandbox.
        assertThat(Path.of(env.get("JK_M2_LOCAL")))
                .isEqualTo(TestHomes.pathFor(tmp).resolve("store/repos/central"));
    }

    @Test
    void machine_env_reaches_the_test_jvm_without_being_declared(@TempDir Path tmp) throws Exception {
        // ClientEnvForward ships PATH on the request; TestEnv must seed it into the child or a
        // suite that execs `node` searches the daemon's PATH — often without nvm — and fails.
        String callerPath = "/caller/nvm/bin:/usr/bin";
        JkBuild project = project(tmp, "");
        SessionContext.where(Session.defaults().withVariant(null, Map.of("PATH", callerPath)), () -> {
            var env = TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project))
                    .extras();
            assertThat(env.get("PATH")).isEqualTo(callerPath);
            // Still not keyed, even while the session carrying PATH is bound — the stamp
            // must be computed inside the scope or this guard proves nothing: machine env
            // is the shape of the world, not a build input.
            assertThat(TestStampInputs.of(TestStampInputs.Facts.of(tmp, project), ClasspathFingerprint.ON_DISK)
                            .extras())
                    .noneMatch(s -> s.contains("PATH="));
            return null;
        });
    }

    @Test
    void a_declared_path_overrides_the_machine_seed(@TempDir Path tmp) throws Exception {
        // Declared [test] env still wins — the machine seed is a default, like the sandbox.
        JkBuild project = project(tmp, "[test]\nenv = [{ PATH = \"/only/what/i/named\" }]\n");
        SessionContext.where(Session.defaults().withVariant(null, Map.of("PATH", "/caller/nvm/bin:/usr/bin")), () -> {
            var env = TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project))
                    .extras();
            assertThat(env.get("PATH")).isEqualTo("/only/what/i/named");
            return null;
        });
    }

    @Test
    void a_bare_name_forwards_the_callers_value(@TempDir Path tmp) throws Exception {
        // The whole point of the bare form: the module says which variable it cares about, not what
        // the value is. HOME is used because it is the one variable a test can rely on having.
        JkBuild project = project(tmp, "[test]\nenv = [\"HOME\"]\n");
        var env = TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project))
                .extras();

        assertThat(env.get("HOME")).isEqualTo(System.getenv("HOME"));
    }

    @Test
    void a_forwarded_name_the_caller_does_not_have_is_absent_not_empty(@TempDir Path tmp) throws Exception {
        // A suite asking getenv(X) != null has to see what it would see outside jk. Injecting X=""
        // would answer "set" to every such check, which is the opposite of an opt-in escape hatch —
        // and unlike ${VAR}, an unset forward is not an error either.
        JkBuild project = project(tmp, "[test]\nenv = [\"" + UNSET + "\"]\n");
        var env = TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project))
                .extras();

        assertThat(env).doesNotContainKey(UNSET);
    }

    @Test
    void later_entries_win_and_an_unset_forward_removes_an_earlier_value(@TempDir Path tmp) throws Exception {
        // Order is the rule, so a manifest reads top to bottom. The second case is the subtle one:
        // a forward of something the caller does not have must not leave the earlier value standing,
        // or "take the caller's" would silently mean "take the caller's, or mine".
        JkBuild project = project(
                tmp, "[test]\nenv = [{ A = \"first\", B = \"kept\" }, { A = \"second\" }, \"" + UNSET + "\"]\n");
        var env = TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project))
                .extras();

        assertThat(env.get("A")).isEqualTo("second");
        assertThat(env.get("B")).isEqualTo("kept");
        assertThat(env).doesNotContainKey(UNSET);
    }

    @Test
    void a_name_that_looks_like_NAME_equals_VALUE_is_refused_with_the_table_form(@TempDir Path tmp) {
        // The neighbouring formats (.env, `docker run -e`) spell it this way, so someone will try it.
        // Accepting it silently would create a variable literally named "TZ=UTC".
        assertThatThrownBy(() -> project(tmp, "[test]\nenv = [\"TZ=UTC\"]\n"))
                .hasMessageContaining("is not a name")
                .hasMessageContaining("{ TZ = \"UTC\" }");
    }

    @Test
    void a_forwarded_name_may_not_be_a_reference(@TempDir Path tmp) {
        // Enforced by Interpolation's whitelist: test.env[*] is not a slot where ${} expands.
        assertThatThrownBy(() -> project(tmp, "[test]\nenv = [\"${FOO}\"]\n")).hasMessageContaining("not allowed here");
    }

    @Test
    void the_old_table_shape_says_what_to_write_instead(@TempDir Path tmp) {
        assertThatThrownBy(() -> project(tmp, "[test]\nenv = { TZ = \"UTC\" }\n"))
                .hasMessageContaining("[test] env must be an array");
    }

    @Test
    void module_and_target_tokens_expand(@TempDir Path tmp) throws Exception {
        JkBuild project = project(tmp, """
                [test]
                env = [{ A = "${module}/fixtures", B = "${target}/scratch", C = "literal", D = "costs $5" }]
                """);
        var env = TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project))
                .extras();

        assertThat(env.get("A")).isEqualTo(tmp.toAbsolutePath() + "/fixtures");
        assertThat(env.get("B")).isEqualTo(tmp.resolve("target").toAbsolutePath() + "/scratch");
        assertThat(env.get("C")).isEqualTo("literal");
        // A lone $ is not a reference and must not be mangled.
        assertThat(env.get("D")).isEqualTo("costs $5");
    }

    @Test
    void bare_booleans_and_numbers_are_accepted_as_strings(@TempDir Path tmp) throws Exception {
        // TOML users will reach for `false` before `"false"`; both should mean the same thing.
        JkBuild project = project(tmp, """
                [test]
                env = [{ FLAG = false, COUNT = 3 }]
                """);
        assertThat(project.build().testEnv())
                .containsExactly(new EnvDecl.Set("FLAG", "false"), new EnvDecl.Set("COUNT", "3"));
    }

    @Test
    void declared_test_env_takes_part_in_the_test_stamp_key(@TempDir Path tmp) throws Exception {
        // A changed [test] env changes what the suite sees, so it must retest rather than be skipped.
        JkBuild before = project(tmp, "[test]\nenv = [{ MODE = \"a\" }]\n");
        JkBuild after = project(tmp, "[test]\nenv = [{ MODE = \"b\" }]\n");

        assertThat(TestStampInputs.of(TestStampInputs.Facts.of(tmp, before), ClasspathFingerprint.ON_DISK)
                        .extras())
                .isNotEqualTo(TestStampInputs.of(TestStampInputs.Facts.of(tmp, after), ClasspathFingerprint.ON_DISK)
                        .extras());
        assertThat(TestStampInputs.of(TestStampInputs.Facts.of(tmp, before), ClasspathFingerprint.ON_DISK)
                        .extras())
                .contains("test-env:MODE=" + Hashing.sha256Hex("a"))
                .noneMatch(s -> s.endsWith("=a"));
    }

    @Test
    void real_env_references_are_hashed_too_never_literal(@TempDir Path tmp) throws Exception {
        // a non-secret env reference (${HOME}, a CI id) still keys the stamp by VALUE
        // a changed environment retests — but the literal (an absolute path) must not land in a
        // potentially shared key.
        JkBuild project = project(tmp, "[test]\nenv = [{ HOME_DIR = \"${HOME}\" }]\n");
        String home = System.getenv("HOME");
        org.junit.jupiter.api.Assumptions.assumeTrue(home != null && !home.isBlank());

        List<String> extras = TestStampInputs.of(TestStampInputs.Facts.of(tmp, project), ClasspathFingerprint.ON_DISK)
                .extras();

        assertThat(extras).noneMatch(s -> s.contains(home));
        assertThat(extras).anyMatch(s -> s.startsWith("test-env:HOME_DIR="));
    }

    @Test
    void env_sourced_secret_is_hashed_into_the_test_stamp_not_written_verbatim(@TempDir Path tmp) throws Exception {
        // a.env value that participates in the stamp key must be hashed, never literal.
        String secret = "jk-1274-unique-secret-token-xyz";
        Files.writeString(tmp.resolve(".env"), "TOKEN=" + secret + "\n");
        JkBuild project = project(tmp, "[test]\nenv = [{ API_KEY = \"${TOKEN}\" }]\n");

        List<String> extras = TestStampInputs.of(TestStampInputs.Facts.of(tmp, project), ClasspathFingerprint.ON_DISK)
                .extras();
        assertThat(extras).noneMatch(s -> s.contains(secret));
        assertThat(extras).anyMatch(s -> s.startsWith("test-env:API_KEY="));

        // A different secret must retest (different digest).
        Files.writeString(tmp.resolve(".env"), "TOKEN=other-secret-value\n");
        List<String> after = TestStampInputs.of(TestStampInputs.Facts.of(tmp, project), ClasspathFingerprint.ON_DISK)
                .extras();
        assertThat(after).isNotEqualTo(extras);
        assertThat(after).noneMatch(s -> s.contains("other-secret-value"));
    }

    /**
     * The launch path and the cache-key path must agree here: if launch throws, the key path must
     * not swallow the same exception and key on the raw {@code ${VAR}} text. One manifest, one answer.
     */
    @Test
    void an_unset_reference_fails_the_key_path_exactly_as_it_fails_at_launch(@TempDir Path tmp) throws Exception {
        JkBuild project = project(tmp, "[test]\nenv = [{ API_KEY = \"${" + UNSET + "}\" }]\n");
        BuildLayout layout = BuildLayout.of(tmp, project);

        assertThatThrownBy(() -> TestEnv.forModuleUnseeded(project, tmp, layout))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[test].env.API_KEY")
                .hasMessageContaining(UNSET);
        assertThatThrownBy(
                        () -> TestStampInputs.of(TestStampInputs.Facts.of(tmp, project), ClasspathFingerprint.ON_DISK)
                                .extras())
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[test].env.API_KEY")
                .hasMessageContaining(UNSET);
    }

    /**
     * The reproducibility fence: a build's outcome must not be a function of cache state. The
     * manifest is identical in both halves; only the action cache differs.
     */
    @Test
    void a_bad_reference_fails_the_plan_cold_and_with_a_green_marker_present(@TempDir Path tmp) throws Exception {
        JkBuild project = project(tmp, "[test]\nenv = [{ API_KEY = \"${" + UNSET + "}\" }]\n");
        Path lock = tmp.resolve("jk-lock.toml");
        Path classes = Files.createDirectories(tmp.resolve("target/classes"));
        ActionCache cache = new ActionCache(new Cas(tmp.resolve("cas")), tmp.resolve("actions"));

        // Cold: nothing cached for this module.
        assertThatThrownBy(
                        () -> TestStampInputs.of(TestStampInputs.Facts.of(tmp, project), ClasspathFingerprint.ON_DISK)
                                .forecastKey(false, classes, null))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[test].env.API_KEY");

        // Give the variable a value, take the key the build would use and store the green marker
        // under it — "this module's tests are cached" is now true on disk.
        Files.writeString(tmp.resolve(".env"), UNSET + "=a-value-long-enough-to-count\n");
        String key =
                requireNonNull(TestStampInputs.of(TestStampInputs.Facts.of(tmp, project), ClasspathFingerprint.ON_DISK)
                        .forecastKey(false, classes, null));
        cache.storeWithOutputs("run-tests", key, Map.of(), Map.of("tests.total", "1"));
        assertThat(cache.lookup(key)).isPresent();

        // Take the value away again. Same manifest, same marker: the plan must fail as it did cold,
        // not key on the raw ${VAR} text and let the forecast report a skip.
        Files.delete(tmp.resolve(".env"));
        assertThatThrownBy(
                        () -> TestStampInputs.of(TestStampInputs.Facts.of(tmp, project), ClasspathFingerprint.ON_DISK)
                                .forecastKey(false, classes, null))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[test].env.API_KEY");
    }

    @Test
    void by_default_a_test_jvm_inherits_nothing_beyond_the_allow_list(@TempDir Path tmp) throws Exception {
        JkBuild project = project(tmp, "");
        assertThat(TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project))
                        .inherit())
                .isFalse();
    }

    @Test
    void env_vars_reach_the_test_jvm_beneath_test_env_and_the_policy_rides_along(@TempDir Path tmp) throws Exception {
        JkBuild project = project(tmp, """
                [env]
                inherit = true
                vars = [{ TZ = "UTC", LANG = "C" }]

                [test]
                env = [{ TZ = "PST8PDT" }]
                """);
        WorkerEnv env = TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project));

        assertThat(env.inherit()).isTrue();
        assertThat(env.extras()).containsEntry("TZ", "PST8PDT").containsEntry("LANG", "C");
        // Both tables key the run: a changed [env] var must retest as a changed [test] env does.
        assertThat(TestStampInputs.of(TestStampInputs.Facts.of(tmp, project), ClasspathFingerprint.ON_DISK)
                        .extras())
                .contains("test-env:TZ=" + Hashing.sha256Hex("PST8PDT"), "test-env:LANG=" + Hashing.sha256Hex("C"));
    }

    @Test
    void declared_names_reach_the_test_jvm_from_the_request_and_key_the_suite_by_value(@TempDir Path tmp)
            throws Exception {
        JkBuild project = project(tmp, """
                [env]
                require = ["JK_DECLARED_PROBE"]
                optional = ["%s"]
                """.formatted(UNSET));
        Map<String, String> shell = Map.of("PATH", "/bin", "JK_DECLARED_PROBE", "one");
        WorkerEnv env =
                RequestShell.where(shell, () -> TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project)));

        assertThat(env.extras()).containsEntry("JK_DECLARED_PROBE", "one").doesNotContainKey(UNSET);
        List<String> one = RequestShell.where(
                shell, () -> TestStampInputs.of(TestStampInputs.Facts.of(tmp, project), ClasspathFingerprint.ON_DISK)
                        .extras());
        List<String> two =
                RequestShell.where(Map.of("PATH", "/bin", "JK_DECLARED_PROBE", "two"), () -> TestStampInputs.of(
                                TestStampInputs.Facts.of(tmp, project), ClasspathFingerprint.ON_DISK)
                        .extras());
        assertThat(one)
                .anyMatch(s -> s.startsWith("test-env:JK_DECLARED_PROBE="))
                .noneMatch(s -> s.contains("=one"));
        assertThat(one).isNotEqualTo(two);
    }

    private static JkBuild project(Path dir, String extra) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name    = "m"
                version = "1.0.0"

                [java]
                group   = "com.example"
                """ + extra);
        return JkBuildParser.parse(dir.resolve("jk.toml"));
    }
}
