// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.discovery.JkProbe;
import cc.jumpkick.lock.JdkPin;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class JdkResolutionTest {

    private static final int LATEST_LTS = 25;

    @Test
    void switch_wins_over_everything(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        makeJdk(jdks, "temurin-21.0.5");
        makeJdk(jdks, "temurin-25.0.3");
        var req = req(tmp).switchSpec("21").projectJdkSpec("25").build();

        var r = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.SWITCH);
        assertThat(r.jdkOpt().get().home().getFileName().toString()).isEqualTo("temurin-21.0.5");
    }

    @Test
    void jdk_version_file_beats_lock_and_toml(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        makeJdk(jdks, "temurin-21.0.5");
        makeJdk(jdks, "temurin-25.0.3");
        Files.writeString(tmp.resolve(".jdk-version"), "temurin-25");
        var req = req(tmp).lockJdk("temurin", "21.0.5").projectJdkSpec("21").build();

        var r = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.JDK_VERSION_FILE);
        assertThat(r.jdkOpt().get().home().getFileName().toString()).isEqualTo("temurin-25.0.3");
    }

    @Test
    void the_manifest_jdk_beats_a_lock_suggestion(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        makeJdk(jdks, "temurin-21.0.5");
        makeJdk(jdks, "temurin-25.0.3");
        var req = req(tmp).lockJdk("temurin", "21.0.5").projectJdkSpec("25").build();

        var r = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.PROJECT_TOML);
        assertThat(r.jdkOpt().get().home().getFileName().toString()).isEqualTo("temurin-25.0.3");
    }

    @Test
    void a_manifest_jdk_below_the_suggested_major_is_still_the_choice(@TempDir Path tmp) throws IOException {
        // A workspace member's jdk under the workspace lock's suggestion, which recorded the root's JDK.
        Path jdks = jdks(tmp);
        makeJdk(jdks, "temurin-21.0.5");
        makeJdk(jdks, "temurin-25.0.3");
        var req = req(tmp).lockJdk("temurin", "25.0.3").projectJdkSpec("21").build();

        var r = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.PROJECT_TOML);
        assertThat(r.jdkOpt().get().home().getFileName().toString()).isEqualTo("temurin-21.0.5");
    }

    @Test
    void a_manifest_vendor_beats_a_suggestion_on_the_same_major(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        makeJdk(jdks, "temurin-25.0.3");
        makeJdk(jdks, "corretto-25.0.2");
        var req = req(tmp).lockJdk("temurin", "25.0.3")
                .projectJdkSpec("corretto-25")
                .build();

        var r = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.PROJECT_TOML);
        assertThat(r.jdkOpt().get().home().getFileName().toString()).isEqualTo("corretto-25.0.2");
    }

    @Test
    void a_lock_requirement_beats_the_manifest_jdk(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        makeJdk(jdks, "temurin-21.0.5");
        makeJdk(jdks, "temurin-25.0.3");
        var req = req(tmp).lockJdk(new JdkPin("", "", "temurin", "21.0.5"))
                .projectJdkSpec("25")
                .build();

        var r = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.LOCKFILE);
        assertThat(r.jdkOpt().get().home().getFileName().toString()).isEqualTo("temurin-21.0.5");
    }

    @Test
    void an_uninstalled_manifest_jdk_installs_rather_than_settling_on_the_suggestion(@TempDir Path tmp)
            throws IOException {
        Path jdks = jdks(tmp);
        makeJdk(jdks, "temurin-25.0.3");
        var req = req(tmp).lockJdk("temurin", "25.0.3")
                .projectJdkSpec("corretto-25")
                .build();

        var r = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.wouldInstall()).isTrue();
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.PROJECT_TOML);
        assertThat(r.installSpec()).isEqualTo("corretto-25");
    }

    @Test
    void de_facto_default_when_nothing_pinned_or_set(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        makeJdk(jdks, "temurin-17.0.13");
        makeJdk(jdks, "temurin-21.0.5");
        Path j26 = makeJdk(jdks, "temurin-26.0.1");

        // No pins, no persisted default → policy picks 26 (25 not installed).
        var r = JdkResolution.resolve(req(tmp).build(), reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.DEFAULT);
        assertThat(r.jdkOpt().get().home()).isEqualTo(j26);
    }

    @Test
    void build_signals_install_for_an_uninstalled_pin(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        makeJdk(jdks, "temurin-21.0.5");
        var req = req(tmp).switchSpec("26").build();

        var r = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.jdkOpt()).isEmpty();
        assertThat(r.wouldInstall()).isTrue();
        assertThat(r.installSpec()).isEqualTo("26");
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.SWITCH);
    }

    @Test
    void hook_falls_through_an_uninstalled_pin(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        Path j25 = makeJdk(jdks, "temurin-25.0.3");
        JdkInventory gdj = gdj(tmp);
        gdj.setDefault(new InstalledJdk("temurin-25.0.3", j25));
        // Switch names an uninstalled 99 — the hook must not block; it falls
        // through to the default rather than reporting wouldInstall.
        var req = req(tmp).switchSpec("99").build();

        var r = JdkResolution.resolveForHook(req, reg(jdks), gdj);
        assertThat(r.wouldInstall()).isFalse();
        assertThat(r.jdkOpt().get().home()).isEqualTo(j25);
    }

    @Test
    void java_release_floor_kicks_in_above_latest_lts(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        Path j26 = makeJdk(jdks, "temurin-26.0.1");
        // No jdk pin, project.java = 26 > latest LTS 25 → implied >=26.
        var req = req(tmp).projectJavaRelease(26).build();

        var r = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.JAVA_RELEASE_FLOOR);
        assertThat(r.jdkOpt().get().home()).isEqualTo(j26);
    }

    @Test
    void a_lock_suggestion_below_the_java_release_installs_the_release_rather_than_compiling_on_it(@TempDir Path tmp)
            throws IOException {
        Path jdks = jdks(tmp);
        makeJdk(jdks, "temurin-25.0.3");
        // The lock was written on 25 before any 26 was installed; java = 26 cannot compile on it.
        var req = req(tmp).lockJdk("temurin", "25.0.3").projectJavaRelease(26).build();

        var r = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.jdkOpt()).isEmpty();
        assertThat(r.wouldInstall()).isTrue();
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.JAVA_RELEASE_FLOOR);
        assertThat(r.installSpec()).isEqualTo(">=26");
    }

    @Test
    void a_lock_suggestion_below_the_java_release_settles_on_an_installed_jdk_at_the_release(@TempDir Path tmp)
            throws IOException {
        Path jdks = jdks(tmp);
        makeJdk(jdks, "temurin-25.0.3");
        Path j26 = makeJdk(jdks, "temurin-26.0.1");
        var req = req(tmp).lockJdk("temurin", "25.0.3").projectJavaRelease(26).build();

        var r = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.jdkOpt().orElseThrow().home()).isEqualTo(j26);
    }

    @Test
    void jre_only_home_is_not_accepted_as_current_or_java_home(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        Path real = makeJdk(jdks, "temurin-25.0.3");
        // System package layout: java + release, no javac (Fedora/RHEL headless JRE).
        Path jre = tmp.resolve("java-25-openjdk");
        Files.createDirectories(jre.resolve("bin"));
        Files.writeString(JdkFingerprint.java(jre), "#!/fake");
        Files.writeString(jre.resolve("release"), "JAVA_VERSION=\"25.0.4\"\nIMPLEMENTOR=\"Red Hat, Inc.\"\n");

        JdkInventory gdj = gdj(tmp);
        gdj.setDefault(new InstalledJdk("java-25-openjdk", jre));
        // default points at a JRE → skipped; de-facto default should pick the real JDK.
        var r = JdkResolution.resolve(req(tmp).build(), reg(jdks), gdj, LATEST_LTS);
        assertThat(r.jdkOpt().get().home()).isEqualTo(real);
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.DEFAULT);
    }

    @Test
    void lock_accepts_newer_major_when_locked_install_is_gone(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        Path j26 = makeJdk(jdks, "temurin-26.0.1");
        var req = req(tmp).lockJdk("temurin", "25.0.4").build();

        var r = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.LOCKFILE);
        assertThat(r.jdkOpt().get().home()).isEqualTo(j26);
        assertThat(r.wouldInstall()).isFalse();
    }

    /** jdk = { version = ">=25.0.5", required = true }: a CVE floor binds the JDK on every path. */
    @Test
    void a_required_patch_floor_never_settles_below_it(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        makeJdk(jdks, "temurin-25.0.4");
        Files.writeString(tmp.resolve(".jdk-version"), "temurin-25");
        JdkPin floor = new JdkPin("", "", "", ">=25.0.5");
        var req = req(tmp).lockJdk(floor)
                .projectJdkSpec("25")
                .projectJavaRelease(21)
                .build();

        var built = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(built.jdkOpt()).as("the build does not run on 25.0.4").isEmpty();
        assertThat(built.wouldInstall()).isTrue();
        assertThat(built.installSpec()).as("the major's newest").isEqualTo("25");

        var hook = JdkResolution.resolveForHook(req, reg(jdks), gdj(tmp));
        assertThat(hook.jdkOpt())
                .as("the shell hook exports nothing below the floor")
                .isEmpty();

        Path ok = makeJdk(jdks, "temurin-25.0.6");
        var again = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(again.jdkOpt().map(InstalledJdk::home)).contains(ok);
        assertThat(JdkResolution.resolveForHook(req, reg(jdks), gdj(tmp))
                        .jdkOpt()
                        .map(InstalledJdk::home))
                .contains(ok);
        assertThat(LockPinMatch.installSpec(new JdkPin("", "", "corretto", ">=21.0.4")))
                .isEqualTo("corretto-21");
        assertThat(LockPinMatch.installSpec(new JdkPin("", "", "corretto", "21")))
                .isEqualTo("corretto-21");
    }

    @Test
    void build_would_install_when_a_required_version_is_unmet(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        makeJdk(jdks, "temurin-21.0.5");
        // required-version admits that version and nothing else, so an install is the only answer
        // — it never settles for what happens to be here, and never falls through to a later tier.
        var req = req(tmp).lockJdk(new JdkPin("", "", "temurin", "25.0.4")).build();

        var r = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.jdkOpt()).isEmpty();
        assertThat(r.wouldInstall()).isTrue();
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.LOCKFILE);
        assertThat(r.installSpec()).isEqualTo("temurin-25.0.4");
    }

    @Test
    void an_unmet_suggestion_falls_through_to_an_ambient_jdk_above_the_floor(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        makeJdk(jdks, "temurin-21.0.5");
        Path ambient = makeJdk(Files.createDirectories(tmp.resolve("ambient")), "temurin-26.0.1");
        // Nothing in the registry meets the floor, but JAVA_HOME is a 26 — which satisfies a
        // suggestion of 25.0.4 completely. Downloading here would be answering a question the
        // lock never asked; only a required-* pin insists on a particular install.
        var req = req(tmp).lockJdk("temurin", "25.0.4").javaHome(ambient).build();

        var r = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.wouldInstall()).isFalse();
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.JAVA_HOME);
        assertThat(r.jdkOpt().orElseThrow().home()).isEqualTo(ambient);
    }

    @Test
    void an_ambient_jdk_below_the_floor_does_not_satisfy_the_lock(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        Path ambient = makeJdk(Files.createDirectories(tmp.resolve("ambient")), "temurin-21.0.5");
        // A floor JAVA_HOME can sidestep is not a floor. What jk falls to next depends on the host
        // running these tests, so the property under test is only that this 21 is refused.
        var req = req(tmp).lockJdk("temurin", "25.0.4").javaHome(ambient).build();

        var r = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.tier()).isNotEqualTo(JdkResolution.Tier.JAVA_HOME);
        assertThat(r.jdkOpt().map(InstalledJdk::home)).isNotEqualTo(Optional.of(ambient));
    }

    @Test
    void unknown_vendor_suggestion_settles_on_an_installed_jdk(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        Path j25 = makeJdk(jdks, "temurin-25.0.3");
        var req = req(tmp).lockJdk("nosuchvendor", "99").build();

        var r = JdkResolution.resolve(req, reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(r.wouldInstall()).isFalse();
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.DEFAULT);
        assertThat(r.jdkOpt().orElseThrow().home()).isEqualTo(j25);
    }

    @Test
    void hook_does_not_export_a_too_old_default_for_an_unmet_lock(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        Path j21 = makeJdk(jdks, "temurin-21.0.5");
        JdkInventory gdj = gdj(tmp);
        gdj.setDefault(new InstalledJdk("temurin-21.0.5", j21));
        var req = req(tmp).lockJdk("temurin", "25.0.4").build();

        var r = JdkResolution.resolveForHook(req, reg(jdks), gdj);
        assertThat(r.wouldInstall()).isFalse();
        assertThat(r.jdkOpt()).isEmpty();
        assertThat(r.tier()).isEqualTo(JdkResolution.Tier.NONE);
    }

    // -- helpers -------------------------------------------------------------

    private static Path jdks(Path tmp) throws IOException {
        return Files.createDirectories(tmp.resolve("jdks"));
    }

    private static JdkRegistry reg(Path jdksRoot) {
        return new JdkRegistry(jdksRoot, List.of(new JkProbe(jdksRoot)));
    }

    private static JdkInventory gdj(Path tmp) {
        return new JdkInventory(tmp.resolve("jdks"), tmp.resolve("state/jk-jdks.toml"));
    }

    private static Path makeJdk(Path jdksRoot, String dirName) throws IOException {
        Path home = jdksRoot.resolve(dirName);
        Files.createDirectories(home.resolve("bin"));
        Files.writeString(JdkFingerprint.java(home), "#!/fake");
        Files.writeString(JdkFingerprint.javac(home), "#!/fake");
        String version = dirName.substring(dirName.indexOf('-') + 1);
        String implementor = dirName.startsWith("corretto-") ? "Amazon.com Inc." : "Eclipse Adoptium";
        Files.writeString(
                home.resolve("release"), "JAVA_VERSION=\"" + version + "\"\nIMPLEMENTOR=\"" + implementor + "\"\n");
        JdkOwnership.mark(home);
        return home.toRealPath();
    }

    private static ReqBuilder req(Path projectDir) {
        return new ReqBuilder(projectDir);
    }

    /** Tiny builder so each test only sets the tiers it cares about. */
    private static final class ReqBuilder {
        private final Path projectDir;
        private @Nullable String switchSpec, envSpec, projectJdkSpec;
        private @Nullable JdkPin lockJdk;
        private int projectJavaRelease;
        private final Map<String, @Nullable String> env = new HashMap<>();

        private @Nullable Path javaHome;

        ReqBuilder(Path projectDir) {
            this.projectDir = projectDir;
        }

        ReqBuilder switchSpec(String s) {
            this.switchSpec = s;
            return this;
        }

        ReqBuilder lockJdk(String vendor, String version) {
            this.lockJdk = JdkPin.suggested(vendor, version);
            return this;
        }

        ReqBuilder lockJdk(JdkPin pin) {
            this.lockJdk = pin;
            return this;
        }

        ReqBuilder projectJdkSpec(String s) {
            this.projectJdkSpec = s;
            return this;
        }

        ReqBuilder projectJavaRelease(int r) {
            this.projectJavaRelease = r;
            return this;
        }

        /**
         * The caller's {@code JAVA_HOME}. Typed, not an {@link #env} entry: it does not ride the
         * forwarded environment, so inside the engine an env read would answer with the daemon's.
         */
        ReqBuilder javaHome(Path home) {
            this.javaHome = home;
            return this;
        }

        JdkResolution.Request build() {
            Function<String, @Nullable String> lookup = env::get;
            return new JdkResolution.Request(
                    projectDir, switchSpec, envSpec, lockJdk, projectJdkSpec, projectJavaRelease, javaHome, lookup);
        }
    }

    /** With no JDK named, a module's level takes its own major, newest first, else the nearest above. */
    @Test
    void the_java_release_takes_its_own_major_else_the_nearest_above(@TempDir Path tmp) throws IOException {
        Path jdks = jdks(tmp);
        makeJdk(jdks, "temurin-17.0.9");
        Path newest17 = makeJdk(jdks, "temurin-17.0.13");
        Path j21 = makeJdk(jdks, "temurin-21.0.5");
        makeJdk(jdks, "temurin-25.0.3");

        var same = JdkResolution.resolve(req(tmp).projectJavaRelease(17).build(), reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(same.tier()).isEqualTo(JdkResolution.Tier.LEVEL);
        assertThat(same.jdkOpt().get().home()).isEqualTo(newest17);
        var above = JdkResolution.resolve(req(tmp).projectJavaRelease(18).build(), reg(jdks), gdj(tmp), LATEST_LTS);
        assertThat(above.jdkOpt().get().home()).isEqualTo(j21);
    }
}
