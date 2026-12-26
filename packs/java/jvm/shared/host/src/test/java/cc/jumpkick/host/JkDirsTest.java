// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.testing.ShortTempDirs;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;

class JkDirsTest {

    private static final Map<String, String> NO_ENV = Map.of();

    private static JkDirs linux(Map<String, String> env) {
        return JkDirs.of(env::get, "/home/me", "Linux");
    }

    /**
     * Host-absolute override fixture under {@link ShortTempDirs#path()} ({@code ~/.jk-test-tmp}).
     * Never {@code /opt} or a drive root.
     */
    private static Path tmp(String name) {
        return ShortTempDirs.path().resolve(name);
    }

    @Test
    void every_root_hangs_off_the_home_dir() {
        JkDirs dirs = linux(NO_ENV);
        Path home = Path.of("/home/me/.jk");

        assertThat(dirs.homeDir()).isEqualTo(home);
        assertThat(dirs.cacheDir()).isEqualTo(home.resolve("cache"));
        assertThat(dirs.stateDir()).isEqualTo(home.resolve("state"));
        assertThat(dirs.storeDir()).isEqualTo(home.resolve("store"));
        assertThat(dirs.userConfigFilePath()).isEqualTo(home.resolve("config.toml"));
    }

    @Test
    void derived_paths_hang_off_their_root() {
        JkDirs dirs = linux(NO_ENV);
        assertThat(dirs.libraryRegistryFile()).isEqualTo(dirs.storeDir().resolve(JkDirs.LIBRARY_REGISTRY_FILE));
        assertThat(dirs.templatesDir()).isEqualTo(dirs.storeDir().resolve(JkDirs.TEMPLATES_DIR));
        assertThat(dirs.toolsDir()).isEqualTo(dirs.storeDir().resolve(JkDirs.TOOLS_DIR));
        assertThat(dirs.tmpDir()).isEqualTo(dirs.stateDir().resolve("tmp"));
    }

    /** Nothing may reintroduce a platform read for jk's own directories. */
    @Test
    void no_platform_or_xdg_variable_is_consulted() {
        Map<String, String> env = new HashMap<>(Map.of(
                "XDG_CONFIG_HOME", "/x/config",
                "XDG_CACHE_HOME", "/x/cache",
                "XDG_STATE_HOME", "/x/state",
                "XDG_DATA_HOME", "/x/data",
                "XDG_BIN_HOME", "/x/bin",
                "LOCALAPPDATA", "D:\\Local",
                "APPDATA", "D:\\Roaming"));
        JkDirs polluted = JkDirs.of(env::get, "/home/me", "Windows 11");
        JkDirs clean = JkDirs.of(NO_ENV::get, "/home/me", "Windows 11");

        assertThat(polluted.cacheDir()).isEqualTo(clean.cacheDir());
        assertThat(polluted.stateDir()).isEqualTo(clean.stateDir());
        assertThat(polluted.storeDir()).isEqualTo(clean.storeDir());
        assertThat(polluted.userConfigFilePath()).isEqualTo(clean.userConfigFilePath());
    }

    /** A resolver reads only the five names it documents. */
    @Test
    void only_five_environment_names_are_read() {
        List<String> seen = new ArrayList<>();
        Function<String, @Nullable String> recording = name -> {
            seen.add(name);
            return null;
        };
        JkDirs dirs = JkDirs.of(recording, "/home/me", "Linux");
        dirs.homeDir();
        dirs.cacheDir();
        dirs.stateDir();
        dirs.storeDir();
        dirs.userConfigFilePath();
        dirs.tmpDir();
        dirs.toolsDir();
        dirs.templatesDir();
        dirs.libraryRegistryFile();
        dirs.jdksDir();

        assertThat(seen).containsOnly("JK_HOME", "JK_CACHE_DIR", "JK_STATE_DIR", "JK_STORE_DIR", "JK_JDKS_DIR");
    }

    @Test
    void jk_home_relocates_every_root_but_not_jdks() {
        Path home = tmp("jk-home");
        JkDirs dirs = linux(Map.of("JK_HOME", home.toString()));
        assertThat(dirs.cacheDir()).isEqualTo(home.resolve("cache"));
        assertThat(dirs.stateDir()).isEqualTo(home.resolve("state"));
        assertThat(dirs.storeDir()).isEqualTo(home.resolve("store"));
        assertThat(dirs.userConfigFilePath()).isEqualTo(home.resolve("config.toml"));
        // Shared IntelliJ root — not $JK_HOME/jdks
        assertThat(dirs.jdksDir()).isEqualTo(Path.of("/home/me/.jdks"));
    }

    @Test
    void the_global_config_file_sits_at_the_home_root_not_inside_the_config_dir() {
        Path home = tmp("jk-home");
        JkDirs dirs = linux(Map.of("JK_HOME", home.toString()));
        assertThat(dirs.userConfigFilePath()).isEqualTo(home.resolve("config.toml"));
    }

    @Test
    void macos_puts_managed_jdks_in_the_shared_library_root() {
        JkDirs dirs = JkDirs.of(NO_ENV::get, "/Users/me", "Mac OS X");
        assertThat(dirs.jdksDir()).isEqualTo(Path.of("/Users/me/Library/Java/JavaVirtualMachines"));
    }

    @Test
    void linux_and_windows_put_managed_jdks_in_the_shared_intellij_root() {
        assertThat(JkDirs.of(NO_ENV::get, "/home/me", "Linux").jdksDir()).isEqualTo(Path.of("/home/me/.jdks"));
        Path winHome = Path.of("C:\\Users\\me");
        assertThat(JkDirs.of(NO_ENV::get, winHome.toString(), "Windows 11").jdksDir())
                .isEqualTo(winHome.resolve(".jdks"));
    }

    @Test
    void jk_jdks_dir_required_for_a_hermetic_jdk_root_under_jk_home() {
        Path cold = tmp("cold");
        JkDirs dirs = linux(Map.of(
                "JK_HOME", cold.toString(), "JK_JDKS_DIR", cold.resolve("jdks").toString()));
        assertThat(dirs.jdksDir()).isEqualTo(cold.resolve("jdks"));
    }

    @Test
    void the_three_large_roots_win_over_jk_home() {
        Path home = tmp("jk-home");
        Path cache = tmp("jk-cache");
        Path store = tmp("jk-store");
        Path state = tmp("jk-state");
        Map<String, String> env = Map.of(
                "JK_HOME",
                home.toString(),
                "JK_CACHE_DIR",
                cache.toString(),
                "JK_STORE_DIR",
                store.toString(),
                "JK_STATE_DIR",
                state.toString());
        JkDirs dirs = linux(env);
        assertThat(dirs.cacheDir()).isEqualTo(cache);
        assertThat(dirs.storeDir()).isEqualTo(store);
        assertThat(dirs.stateDir()).isEqualTo(state);
    }

    @Test
    void store_children_follow_the_store_when_only_store_is_overridden() {
        Path store = tmp("jk-store");
        JkDirs dirs = linux(Map.of("JK_STORE_DIR", store.toString()));
        assertThat(dirs.libraryRegistryFile()).isEqualTo(store.resolve(JkDirs.LIBRARY_REGISTRY_FILE));
        assertThat(dirs.templatesDir()).isEqualTo(store.resolve(JkDirs.TEMPLATES_DIR));
        assertThat(dirs.toolsDir()).isEqualTo(store.resolve(JkDirs.TOOLS_DIR));
    }

    @Test
    void state_children_follow_the_state_root_when_only_state_is_overridden() {
        Path state = tmp("jk-state");
        JkDirs dirs = linux(Map.of("JK_STATE_DIR", state.toString()));
        assertThat(dirs.tmpDir()).isEqualTo(state.resolve("tmp"));
    }

    /**
     * Provisioned build tools are artifacts, not cache. They lived under the cache root until the
     * retention pass — which deletes every top-level cache entry its table does not name, and the
     * table never named {@code tools} — started reclaiming an 83 MB Kotlin distribution an hour
     * after it landed. The relationship, not the spelling, is what must not regress.
     */
    @Test
    void provisioned_tools_live_under_the_store_and_never_under_the_cache() {
        JkDirs dirs = linux(Map.of("JK_HOME", tmp("jk-home").toString()));
        assertThat(dirs.toolsDir().startsWith(dirs.storeDir())).isTrue();
        assertThat(dirs.toolsDir().startsWith(dirs.cacheDir()))
                .as("the cache sweep reclaims unknown top-level entries; tools must be out of its reach")
                .isFalse();
    }

    /**
     * {@code JK_CACHE_DIR} isolates the action cache. It must not move a fetched distribution,
     * which is the coupling that put seven Groovy jars and a Kotlin compiler inside the sweep's
     * scope in the first place.
     */
    @Test
    void jk_cache_dir_does_not_move_the_tools_root() {
        Path home = tmp("jk-home");
        JkDirs plain = linux(Map.of("JK_HOME", home.toString()));
        JkDirs relocated = linux(Map.of(
                "JK_HOME",
                home.toString(),
                "JK_CACHE_DIR",
                tmp("isolated-cache").toString()));
        assertThat(relocated.cacheDir()).isNotEqualTo(plain.cacheDir());
        assertThat(relocated.toolsDir()).isEqualTo(plain.toolsDir());
    }

    @Test
    void blank_env_values_are_ignored() {
        Map<String, String> env = new HashMap<>();
        env.put("JK_HOME", "  ");
        env.put("JK_CACHE_DIR", "");
        JkDirs dirs = linux(env);
        assertThat(dirs.homeDir()).isEqualTo(Path.of("/home/me/.jk"));
        assertThat(dirs.cacheDir()).isEqualTo(Path.of("/home/me/.jk/cache"));
    }

    @Test
    void every_root_override_must_be_absolute() {
        assertThatThrownBy(() -> linux(Map.of("JK_HOME", "relative")).homeDir())
                .isInstanceOf(IllegalArgumentException.class);
        assertThatThrownBy(() -> linux(Map.of("JK_CACHE_DIR", "relative")).cacheDir())
                .isInstanceOf(IllegalArgumentException.class);
        assertThatThrownBy(() -> linux(Map.of("JK_STATE_DIR", "relative")).stateDir())
                .isInstanceOf(IllegalArgumentException.class);
        assertThatThrownBy(() -> linux(Map.of("JK_STORE_DIR", "relative")).storeDir())
                .isInstanceOf(IllegalArgumentException.class);
        assertThatThrownBy(() -> linux(Map.of("JK_JDKS_DIR", "relative")).jdksDir())
                .isInstanceOf(IllegalArgumentException.class);
    }

    // ---- the overlay over the environment ----------------------------------

    private static JkDirs layered(Map<String, String> overlay, Map<String, String> env) {
        return JkDirs.of(overlay::get, env::get, "/home/me");
    }

    /**
     * The incident this pins: a test overlays its throwaway home while the shell that started the
     * gate exports {@code JK_STORE_DIR} for the real one. The store, cache and state of an overlay
     * home are the overlay's — the environment's overrides describe another home and never reach in.
     */
    @Test
    void an_overlay_home_takes_no_root_from_the_environment() {
        Path overlayHome = tmp("jk-overlay-home");
        Path sentinel = tmp("jk-shell-store");
        JkDirs dirs = layered(
                Map.of("JK_HOME", overlayHome.toString()),
                Map.of(
                        "JK_HOME", tmp("jk-shell-home").toString(),
                        "JK_STORE_DIR", sentinel.toString(),
                        "JK_CACHE_DIR", tmp("jk-shell-cache").toString(),
                        "JK_STATE_DIR", tmp("jk-shell-state").toString()));

        assertThat(dirs.homeDir()).isEqualTo(overlayHome);
        assertThat(dirs.storeDir()).isEqualTo(overlayHome.resolve("store")).isNotEqualTo(sentinel);
        assertThat(dirs.cacheDir()).isEqualTo(overlayHome.resolve("cache"));
        assertThat(dirs.stateDir()).isEqualTo(overlayHome.resolve("state"));
    }

    @Test
    void an_overlay_root_relocates_its_root_under_an_overlay_home() {
        Path overlayHome = tmp("jk-overlay-home");
        Path overlayStore = tmp("jk-overlay-store");
        JkDirs dirs = layered(
                Map.of("JK_HOME", overlayHome.toString(), "JK_STORE_DIR", overlayStore.toString()),
                Map.of("JK_STORE_DIR", tmp("jk-shell-store").toString()));

        assertThat(dirs.storeDir()).isEqualTo(overlayStore);
        assertThat(dirs.stateDir()).isEqualTo(overlayHome.resolve("state"));
    }

    /** The per-method isolation of one root: an overlay root over an environment home. */
    @Test
    void an_overlay_root_alone_relocates_that_root_under_the_environments_home() {
        Path shellHome = tmp("jk-shell-home");
        Path overlayState = tmp("jk-overlay-state");
        JkDirs dirs = layered(
                Map.of("JK_STATE_DIR", overlayState.toString()),
                Map.of(
                        "JK_HOME",
                        shellHome.toString(),
                        "JK_STORE_DIR",
                        tmp("jk-shell-store").toString()));

        assertThat(dirs.homeDir()).isEqualTo(shellHome);
        assertThat(dirs.stateDir()).isEqualTo(overlayState);
        assertThat(dirs.storeDir())
                .as("the environment's store still belongs to the environment's home")
                .isEqualTo(tmp("jk-shell-store"));
    }

    /** {@code JK_HOME=/scratch JK_STORE_DIR=~/.jk/store} in one shell keeps sharing the store. */
    @Test
    void an_environment_home_keeps_the_environments_root_overrides() {
        Path shellHome = tmp("jk-shell-home");
        Path shared = tmp("jk-shared-store");
        JkDirs dirs = layered(Map.of(), Map.of("JK_HOME", shellHome.toString(), "JK_STORE_DIR", shared.toString()));

        assertThat(dirs.homeDir()).isEqualTo(shellHome);
        assertThat(dirs.storeDir()).isEqualTo(shared);
    }

    @Test
    void the_managed_jdk_root_reads_the_overlay_over_the_environment() {
        Path overlayJdks = tmp("jk-overlay-jdks");
        assertThat(layered(Map.of("JK_JDKS_DIR", overlayJdks.toString()), Map.of("JK_JDKS_DIR", tmp("x").toString()))
                        .jdksDir())
                .isEqualTo(overlayJdks);
        assertThat(layered(Map.of(), Map.of("JK_JDKS_DIR", tmp("jk-shell-jdks").toString()))
                        .jdksDir())
                .isEqualTo(tmp("jk-shell-jdks"));
    }

    /**
     * The home follows {@code $HOME}, as the shell does: a JVM's {@code user.home} comes from the
     * password database, so {@code HOME=/x jk} resolved the client and the engine it spawned to
     * different homes. Windows takes {@code %USERPROFILE%}; an in-process change of {@code
     * user.home} and a {@code jk.env.HOME} override win. Named by nothing, there is no home.
     */
    @Test
    void the_user_home_is_dollar_home_where_the_shell_sets_it() {
        Function<String, @Nullable String> none = n -> null;
        Function<String, @Nullable String> scratch = n -> "HOME".equals(n) ? "/scratch" : null;

        assertThat(JkDirs.userHome(none, scratch, "/home/real", "/home/real", "Linux"))
                .isEqualTo("/scratch");
        assertThat(JkDirs.userHome(none, scratch, "/home/real", "/home/real", "Mac OS X"))
                .isEqualTo("/scratch");
        assertThat(JkDirs.userHome(
                        none,
                        n -> "USERPROFILE".equals(n) ? "D:\\scratch" : "/scratch",
                        "C:\\Users\\real",
                        "C:\\Users\\real",
                        "Windows 11"))
                .as("Windows: the profile directory the environment names")
                .isEqualTo("D:\\scratch");
        assertThatThrownBy(() -> JkDirs.userHome(none, none, "/home/real", "/home/real", "Linux"))
                .as("no HOME: never the account's")
                .hasMessage("no home directory: HOME is not set to an absolute path");
        assertThatThrownBy(() -> JkDirs.userHome(
                        none, n -> "HOME".equals(n) ? "relative" : null, "/home/real", "/home/real", "Linux"))
                .as("a relative HOME is no home")
                .hasMessage("no home directory: HOME is not set to an absolute path");
        assertThatThrownBy(() -> JkDirs.userHome(none, scratch, "C:\\Users\\real", "C:\\Users\\real", "Windows 11"))
                .as("Windows with HOME alone")
                .hasMessage("no home directory: USERPROFILE is not set to an absolute path");
        assertThat(JkDirs.userHome(none, scratch, "/tmp/fake", "/home/real", "Linux"))
                .as("user.home changed in process")
                .isEqualTo("/tmp/fake");
        assertThat(JkDirs.userHome(
                        n -> "HOME".equals(n) ? "/over" : null, scratch, "/home/real", "/home/real", "Linux"))
                .isEqualTo("/over");
    }
}
