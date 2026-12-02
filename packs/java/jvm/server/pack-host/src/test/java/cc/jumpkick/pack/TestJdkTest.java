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
     * chose: nothing downloaded while one is installed); a jdk table's suggested major raises that
     * level, still soft (guava-tests' imported {@code version = "24"} was asked exactly,
     * and with no 24 to be had its tests ran on 17); a required one is that line exactly.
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
                .as("a suggested version raises the tests' line, as a floor")
                .containsExactly("|17", "test|21");
        assertThat(J.maps(read(dir, "[java]\nversion = 8\njdk = { version = \"24\" }\n"), "toolchains"))
                .extracting(t -> J.str(t, "role", "") + "|" + J.str(t, "request"))
                .as("guava-tests: java = 8 and an imported toolchain's 24")
                .containsExactly("|8", "test|24");
        assertThat(J.maps(
                        read(dir, "[java]\nversion = 17\njdk = { version = \"21\", required = true }\n"), "toolchains"))
                .extracting(t -> J.str(t, "role", "") + "|" + J.str(t, "request"))
                .as("a required version is the tests' line, exactly")
                .containsExactly("|17", "test|>=21 <22");
        assertThat(J.maps(
                        read(dir, "[java]\nversion = 8\njdk = { version = \"24\" }\n\n[java.test]\njdk = 17\n"),
                        "toolchains"))
                .extracting(t -> J.str(t, "role", "") + "|" + J.str(t, "request"))
                .as("guava: compiled on the toolchain's 24, tested on Surefire's jdkToolchain line, softly")
                .containsExactly("|8", "test|17");
        assertThat(J.maps(
                        read(
                                dir,
                                "[java]\nversion = 17\njdk = { version = \"21\", required = true }\n\n[java.test]\njdk = 25\n"),
                        "toolchains"))
                .extracting(t -> J.str(t, "role", "") + "|" + J.str(t, "request"))
                .as("[test] jdk names the tests' line apart from a required table")
                .containsExactly("|17", "test|25");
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
     * The test role's binding wins; without one, of the member's JDK and the pack's, the first that
     * meets the tests' line (exactly, when required), never an older one; the plan says which JDK
     * ran whose tests, whose run on a newer line than theirs, and, as an error, whose line nothing
     * met.
     */
    @Test
    @SuppressWarnings("unchecked")
    void theBoundTestJdkServesAndThePlanSaysWhich(@TempDir Path dir) throws Exception {
        Planner.Jdk t17 = jdk(dir, "temurin-17.0.21", 17);
        Planner.Jdk t25 = jdk(dir, "temurin-25.0.5", 25);
        Planner.Jdk t11 = jdk(dir, "temurin-11.0.29", 11);
        Planner.Jdk t26 = jdk(dir, "temurin-26.0.1", 26);
        Members members = new Members(() -> "s");
        member(members, dir, "a", "[java]\nversion = 8\n");
        member(members, dir, "b", "[java]\nversion = 17\n");
        member(members, dir, "c", "[java]\nversion = 17\njdk = { version = \"17\" }\n");
        member(members, dir, "d", "[java]\nversion = 8\njdk = { version = \"24\" }\n");
        member(members, dir, "e", "[java]\nversion = 17\njdk = { version = \"24\", required = true }\n");
        member(members, dir, "f", "[java]\nversion = 17\njdk = { version = \"26\" }\n");
        TestJdk.Runs runs = new TestJdk.Runs();
        assertThat(runs.bound(J.obj("member", "a", "toolchain", t17.toolchain(), "home", t17.home(), "role", "test")))
                .isTrue();
        assertThat(runs.bound(J.obj("member", "a", "toolchain", t25.toolchain(), "home", t25.home())))
                .isFalse();
        assertThat(runs.forMember(members.get("a"), t25, t25)).isEqualTo(t17);
        assertThat(runs.forMember(members.get("b"), t25, t17)).isEqualTo(t25);
        assertThat(runs.forMember(members.get("b"), t11, t25))
                .as("the runner needs 17")
                .isEqualTo(t25);
        assertThat(runs.forMember(members.get("d"), t17, t25))
                .as("guava-tests: a suggested 24 with none bound takes the newer JDK, never the member's 17")
                .isEqualTo(t25);
        assertThat(runs.forMember(members.get("e"), t17, t25))
                .as("a required 24 that nothing meets: the newer, refused by the plan")
                .isEqualTo(t25);
        assertThat(runs.forMember(members.get("f"), t17, t25))
                .as("nothing at 26: the newer")
                .isEqualTo(t25);
        assertThat(runs.forMember(members.get("f"), t26, t25)).isEqualTo(t26);

        runs.ran(members.get("a"), t17);
        runs.ran(members.get("b"), t25);
        runs.ran(members.get("c"), t25);
        runs.ran(members.get("d"), t25);
        runs.ran(members.get("e"), t25);
        assertThat(runs.diagnostics())
                .extracting(d ->
                        J.str((Map<String, Object>) d, "severity") + ": " + J.str((Map<String, Object>) d, "message"))
                .containsExactly(
                        "info: tests run on temurin-17.0.21: a",
                        "info: tests run on temurin-25.0.5: b, c, d, e",
                        "error: e: the tests need JDK 24 (jdk.required), and none is installed or could be downloaded"
                                + " (offline, toolchain-download refused, or none of that line in the catalog): install"
                                + " one with `jk toolchain install jdk 24`, or lower the jdk table's version",
                        "info: b, c: no JDK 17; they run on temurin-25.0.5, the nearest installed above it"
                                + " (jdk.required = true runs them on that line, downloaded when absent)",
                        "info: d: no JDK 24; they run on temurin-25.0.5, the nearest installed above it"
                                + " (jdk.required = true runs them on that line, downloaded when absent)",
                        "info: a: java.base opened to the tests (java = 8, on JDK 17), as the JDKs of their level allowed"
                                + " reflection into it",
                        "info: d: java.base opened to the tests (java = 8, on JDK 25), as the JDKs of their level allowed"
                                + " reflection into it");

        // A folded <jdk> range's requirement (jk import): an installed JDK in it serves,
        // a newer one outside it never does, and nothing in it is an error naming the range and
        // the command that installs one.
        member(
                members,
                dir,
                "g",
                "[java]\nversion = 8\n\n[java.test]\njdk = { version = \"17\", through = \"21\", required = true }\n");
        assertThat(J.maps(
                        read(
                                Files.createDirectories(dir.resolve("g2")),
                                "[java]\nversion = 8\n\n[java.test]\njdk = { version = \"17\", through = \"21\", required = true }\n"),
                        "toolchains"))
                .extracting(t -> J.str(t, "role", "") + "|" + J.str(t, "request") + "|" + J.str(t, "level"))
                .containsExactly("|8|8", "test|>=17 <22|17");
        assertThat(runs.forMember(members.get("g"), t25, t17)).isEqualTo(t17);
        assertThat(runs.forMember(members.get("g"), t26, t25))
                .as("nothing in range: the newer, refused")
                .isEqualTo(t26);
        TestJdk.Runs ranged = new TestJdk.Runs();
        ranged.ran(members.get("g"), t17);
        assertThat(ranged.diagnostics())
                .extracting(d ->
                        J.str((Map<String, Object>) d, "severity") + ": " + J.str((Map<String, Object>) d, "message"))
                .as("on 17, in range: no line about a newer JDK")
                .noneMatch(l -> l.startsWith("error") || l.contains("nearest installed"));
        TestJdk.Runs outside = new TestJdk.Runs();
        outside.ran(members.get("g"), t25);
        assertThat(outside.diagnostics())
                .extracting(d ->
                        J.str((Map<String, Object>) d, "severity") + ": " + J.str((Map<String, Object>) d, "message"))
                .contains("error: g: the tests need JDK 17 to 21 ([java.test] jdk, required), and none is installed or"
                        + " could be downloaded (offline, toolchain-download refused, or none of that line in the"
                        + " catalog): install one with `jk toolchain install jdk '>=17 <22'`, or delete the"
                        + " [java.test] jdk requirement");

        TestJdk.Runs below = new TestJdk.Runs();
        below.ran(members.get("f"), t25);
        assertThat(below.diagnostics())
                .extracting(d -> J.str((Map<String, Object>) d, "severity"))
                .as("a suggested 26 run on 25 is refused, not fallen below")
                .contains("error");
    }

    private static void member(Members members, Path root, String id, String toml) throws Exception {
        Path d = Files.createDirectories(root.resolve(id));
        Files.writeString(d.resolve("jk.toml"), "name = \"" + id + "\"\n" + toml);
        members.read(J.obj("member", id, "dir", d.toString()));
    }
}
