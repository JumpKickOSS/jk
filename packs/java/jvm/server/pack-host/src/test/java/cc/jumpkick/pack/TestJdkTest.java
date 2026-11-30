// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class TestJdkTest {

    private static Map<String, Object> read(Path dir, String toml) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"app\"\n" + toml);
        Members members = new Members(() -> "s");
        return members.read(J.obj("member", ".", "dir", dir.toString()));
    }

    /**
     * A member asks for two JDKs: its own (a floor) and, role test, its tests' level, never below
     * the runner's 17, as a soft request (the nearest installed JDK at or above it, as jk's engine
     * chose: nothing downloaded while one is installed); the jdk table's major, when it declares
     * one, exactly.
     */
    @Test
    void aMemberAsksForItsTestsLineBesideItsOwnJdk(@TempDir Path dir) throws Exception {
        assertThat(J.maps(read(dir, "[java]\nversion = 17\n"), "toolchains"))
                .extracting(t -> J.str(t, "role", "") + "|" + J.str(t, "request") + "|" + J.str(t, "level"))
                .containsExactly("|17|17", "test|17|17");
        assertThat(J.maps(read(dir, "[java]\nversion = 8\n"), "toolchains"))
                .extracting(t -> J.str(t, "role", "") + "|" + J.str(t, "request"))
                .as("a level below the runner's runs its tests on 17, as jk's engine raised it")
                .containsExactly("|8", "test|17");
        assertThat(J.maps(read(dir, "[java]\nversion = 17\njdk = { version = \"21\" }\n"), "toolchains"))
                .extracting(t -> J.str(t, "role", "") + "|" + J.str(t, "request"))
                .as("the jdk table names the tests' line, exactly")
                .containsExactly("|17", "test|>=21 <22");
    }

    /** Tests of a level that let code reflect into the JDK (8 to 15) get java.base opened on 16 and later. */
    @Test
    void java8TestsOnALaterJdkGetJavaBaseOpened() {
        assertThat(TestJdk.opensBase(8, 17)).isTrue();
        assertThat(TestJdk.opensBase(11, 25)).isTrue();
        assertThat(TestJdk.opensBase(15, 16)).isTrue();
        assertThat(TestJdk.opensBase(17, 17)).isFalse();
        assertThat(TestJdk.opensBase(16, 25)).isFalse();
        assertThat(TestJdk.opensBase(8, 8)).isFalse();
        List<String> opens = TestJdk.baseOpens(Path.of(System.getProperty("java.home")));
        assertThat(opens)
                .contains("--add-opens=java.base/java.util=ALL-UNNAMED", "--add-opens=java.base/java.lang=ALL-UNNAMED")
                .allMatch(o -> o.startsWith("--add-opens=java.base/") && o.endsWith("=ALL-UNNAMED"))
                .noneMatch(o -> o.contains("java.sql"));
        assertThat(TestJdk.baseOpens(Path.of("/nonexistent-jdk"))).isEmpty();
    }

    private static Planner.Jdk jdk(Path root, String identity, int feature) throws Exception {
        Path home = Files.createDirectories(root.resolve(identity));
        Files.writeString(home.resolve("release"), "JAVA_VERSION=\"" + feature + ".0.1\"\n");
        return new Planner.Jdk("toolchain:jdk:" + identity, home.toString());
    }

    /**
     * The test role's binding wins; without one the member's JDK serves, or the pack's when the
     * member's is older than the runner; the plan says which JDK ran whose tests, whose run on the
     * nearest installed line, and whose declared line could not be had.
     */
    @Test
    @SuppressWarnings("unchecked")
    void theBoundTestJdkServesAndThePlanSaysWhich(@TempDir Path dir) throws Exception {
        Planner.Jdk t17 = jdk(dir, "temurin-17.0.21", 17);
        Planner.Jdk t25 = jdk(dir, "temurin-25.0.5", 25);
        Planner.Jdk t11 = jdk(dir, "temurin-11.0.29", 11);
        TestJdk.Runs runs = new TestJdk.Runs();
        assertThat(runs.bound(J.obj("member", "a", "toolchain", t17.toolchain(), "home", t17.home(), "role", "test")))
                .isTrue();
        assertThat(runs.bound(J.obj("member", "a", "toolchain", t25.toolchain(), "home", t25.home())))
                .isFalse();
        assertThat(runs.forMember("a", t25, t25)).isEqualTo(t17);
        assertThat(runs.forMember("b", t25, t17)).isEqualTo(t25);
        assertThat(runs.forMember("c", t11, t25)).as("the runner needs 17").isEqualTo(t25);

        Path a = Files.createDirectories(dir.resolve("a"));
        Files.writeString(a.resolve("jk.toml"), "name = \"a\"\n[java]\nversion = 8\n");
        Path b = Files.createDirectories(dir.resolve("b"));
        Files.writeString(b.resolve("jk.toml"), "name = \"b\"\n[java]\nversion = 17\n");
        Members members = new Members(() -> "s");
        members.read(J.obj("member", "a", "dir", a.toString()));
        members.read(J.obj("member", "b", "dir", b.toString()));
        Path c = Files.createDirectories(dir.resolve("c"));
        Files.writeString(c.resolve("jk.toml"), "name = \"c\"\n[java]\nversion = 17\njdk = { version = \"17\" }\n");
        members.read(J.obj("member", "c", "dir", c.toString()));
        runs.ran(members.get("a"), t17);
        runs.ran(members.get("b"), t25);
        runs.ran(members.get("c"), t25);
        assertThat(runs.diagnostics())
                .extracting(d ->
                        J.str((Map<String, Object>) d, "severity") + ": " + J.str((Map<String, Object>) d, "message"))
                .containsExactly(
                        "info: tests run on temurin-17.0.21: a",
                        "info: tests run on temurin-25.0.5: b, c",
                        "warning: c: no JDK 17; they run on temurin-25.0.5 (offline, or no JDK of that line could be downloaded)",
                        "info: b: no JDK 17; they run on temurin-25.0.5, the nearest installed (a jdk table's version"
                                + " runs them on that line, downloaded when absent)",
                        "info: a: java.base opened to the tests (java = 8, on JDK 17), as the JDKs of their level allowed"
                                + " reflection into it");
    }
}
