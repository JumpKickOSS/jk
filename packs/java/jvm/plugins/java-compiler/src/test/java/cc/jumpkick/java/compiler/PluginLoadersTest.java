// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import java.net.URLClassLoader;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Error Prone's class loader is kept from one compile to the next, because its classes and
 * NullAway's are most of what a compile that runs them loads and compiles to machine code. Nothing
 * else is kept: what another plugin, or a check that is not Error Prone's or NullAway's own, leaves
 * in its static fields is not known.
 */
class PluginLoadersTest {

    private static final String REGISTRATION = "META-INF/services/com.sun.source.util.Plugin";
    private static final List<String> ERROR_PRONE = List.of("-Xplugin:ErrorProne -XepDisableAllChecks");

    @AfterEach
    void closeIdle() {
        PluginLoaders.retireIdle();
    }

    @Test
    void the_same_path_is_loaded_once(@TempDir Path tmp) throws Exception {
        Path path = pluginPath(tmp.resolve("ep"));

        PluginLoaders.Lease first = lease(path);
        first.release();
        PluginLoaders.Lease second = lease(path);

        assertThat(first.loader()).isNotNull();
        assertThat(second.loader())
                .as("the next compile reuses the warm loader")
                .isSameAs(first.loader());
        second.release();
    }

    private record Kept(String name, List<String> options, String checkers, boolean kept) {}

    /** Only a compile whose every plugin and check is known to leave nothing behind gets a kept loader. */
    @Test
    void only_error_prone_and_its_known_checks_are_kept(@TempDir Path tmp) throws Exception {
        String nullaway = "com.uber.nullaway.NullAway\n";
        List<Kept> cases = List.of(
                new Kept("Error Prone", List.of("-Xplugin:ErrorProne"), "", true),
                new Kept("with flags", ERROR_PRONE, "", true),
                new Kept("with NullAway", ERROR_PRONE, "# checks\n" + nullaway, true),
                new Kept("with a check of someone else's", ERROR_PRONE, nullaway + "com.acme.OurCheck\n", false),
                new Kept("no plugin", List.of("-nowarn"), "", false),
                new Kept("another plugin", List.of("-Xplugin:Manifold"), "", false),
                new Kept("another of a like name", List.of("-Xplugin:ErrorProneish"), "", false),
                new Kept("another beside it", List.of("-Xplugin:ErrorProne", "-Xplugin:Manifold"), "", false));
        int i = 0;
        for (Kept c : cases) {
            Path path = pluginPath(tmp.resolve("ep" + i++));
            if (!c.checkers().isEmpty()) {
                Files.writeString(
                        path.resolve("META-INF/services/com.google.errorprone.bugpatterns.BugChecker"), c.checkers());
            }
            PluginLoaders.Lease lease = PluginLoaders.leaseFor(List.of(path), c.options());
            assertThat(lease.loader() != null).as(c.name()).isEqualTo(c.kept());
            lease.release();
        }
    }

    /** Two compiles running at once each hold a loader of their own; neither ever sees the other's. */
    @Test
    void compiles_running_at_once_never_share_a_loader(@TempDir Path tmp) throws Exception {
        Path path = pluginPath(tmp.resolve("ep"));

        PluginLoaders.Lease one = lease(path);
        PluginLoaders.Lease two = lease(path);
        assertThat(two.loader()).isNotSameAs(one.loader());
        one.release();
        two.release();

        PluginLoaders.Lease again = lease(path);
        assertThat(again.loader()).as("both stay warm for later compiles").isIn(one.loader(), two.loader());
        again.release();
    }

    @Test
    void a_different_path_gets_its_own_loader(@TempDir Path tmp) throws Exception {
        PluginLoaders.Lease first = lease(pluginPath(tmp.resolve("one")));
        first.release();
        PluginLoaders.Lease second = lease(pluginPath(tmp.resolve("two")));

        assertThat(second.loader()).isNotSameAs(first.loader());
        second.release();
    }

    @Test
    void no_processor_path_keeps_nothing() throws Exception {
        assertThat(PluginLoaders.leaseFor(List.of(), ERROR_PRONE).loader()).isNull();
    }

    /**
     * Compiles share a worker: a loader the cache replaces while one compile still holds it must stay
     * open for that compile, and close once its hold ends.
     */
    @Test
    void a_replaced_loader_stays_open_until_the_compile_holding_it_releases_it(@TempDir Path tmp) throws Exception {
        Path path = pluginPath(tmp.resolve("ep"));
        PluginLoaders.Lease before = lease(path);
        URLClassLoader heldLoader = Objects.requireNonNull(before.loader());
        assertThat(heldLoader.getResource(REGISTRATION))
                .as("a compile finds the plugin")
                .isNotNull();
        before.release();
        PluginLoaders.Lease held = lease(path);
        assertThat(held.loader()).isSameAs(heldLoader);
        Files.writeString(path.resolve("note.txt"), "rewritten");
        PluginLoaders.Lease replacement = lease(path);
        assertThat(replacement.loader()).isNotSameAs(heldLoader);

        assertThat(heldLoader.getResource(REGISTRATION)).as("still open").isNotNull();
        held.release();
        assertThat(heldLoader.getResource(REGISTRATION))
                .as("closed once its last holder released it")
                .isNull();
        replacement.release();
    }

    /**
     * An idle process closes its idle loaders (their static state can hold the last compiles'
     * trees); a loader a compile still holds stays open, and goes back to the pool when that compile
     * ends; a closed one is never handed out again.
     */
    @Test
    void an_idle_process_closes_its_idle_loaders_and_the_next_compile_loads_afresh(@TempDir Path tmp) throws Exception {
        Path path = pluginPath(tmp.resolve("ep"));
        PluginLoaders.Lease idle = lease(path);
        PluginLoaders.Lease held = lease(path);
        idle.release();
        URLClassLoader idleLoader = Objects.requireNonNull(idle.loader());
        URLClassLoader heldLoader = Objects.requireNonNull(held.loader());

        assertThat(PluginLoaders.retireIdle()).isGreaterThanOrEqualTo(1);
        assertThat(PluginLoaders.idleCount()).isZero();
        assertThat(idleLoader.getResource(REGISTRATION))
                .as("the idle loader is closed")
                .isNull();
        assertThat(heldLoader.getResource(REGISTRATION))
                .as("the held one is not")
                .isNotNull();
        held.release();
        PluginLoaders.Lease next = lease(path);
        PluginLoaders.Lease another = lease(path);
        assertThat(next.loader()).isSameAs(heldLoader);
        assertThat(another.loader()).as("loaded afresh").isNotSameAs(idleLoader).isNotSameAs(heldLoader);
        next.release();
        another.release();
    }

    /** The end of a build keeps one idle loader per path, the one a compile returned last, for the next edit. */
    @Test
    void a_trim_keeps_the_latest_idle_loader_of_a_path_and_closes_the_others(@TempDir Path tmp) throws Exception {
        Path path = pluginPath(tmp.resolve("ep"));
        PluginLoaders.Lease older = lease(path);
        PluginLoaders.Lease latest = lease(path);
        older.release();
        latest.release();
        URLClassLoader olderLoader = Objects.requireNonNull(older.loader());
        URLClassLoader latestLoader = Objects.requireNonNull(latest.loader());

        ZincJavaCompiler.trimResident();

        assertThat(olderLoader.getResource(REGISTRATION))
                .as("the older idle loader is closed")
                .isNull();
        PluginLoaders.Lease next = lease(path);
        assertThat(next.loader())
                .as("the next compile gets the latest, still open")
                .isSameAs(latestLoader);
        assertThat(latestLoader.getResource(REGISTRATION)).isNotNull();
        next.release();
    }

    private static PluginLoaders.Lease lease(Path path) throws Exception {
        return PluginLoaders.leaseFor(List.of(path), ERROR_PRONE);
    }

    /** A processor path that registers a plugin; nothing here loads it. */
    private static Path pluginPath(Path dir) throws Exception {
        Path registration = dir.resolve(REGISTRATION);
        Files.createDirectories(registration.getParent());
        Files.writeString(registration, "com.google.errorprone.ErrorProneJavacPlugin\n");
        return dir;
    }
}
