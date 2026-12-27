// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.TestJdkSpec;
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
                .as("[java.test] jdk names the tests' line apart from a required table")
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
        assertThat(runs.forMember(members.get("a"), t25, t25, ClassLevels.Need.NONE))
                .isEqualTo(t17);
        assertThat(runs.forMember(members.get("b"), t25, t17, ClassLevels.Need.NONE))
                .isEqualTo(t25);
        assertThat(runs.forMember(members.get("b"), t11, t25, ClassLevels.Need.NONE))
                .as("the runner needs 17")
                .isEqualTo(t25);
        assertThat(runs.forMember(members.get("d"), t17, t25, ClassLevels.Need.NONE))
                .as("guava-tests: a suggested 24 with none bound takes the newer JDK, never the member's 17")
                .isEqualTo(t25);
        assertThat(runs.forMember(members.get("e"), t17, t25, ClassLevels.Need.NONE))
                .as("a required 24 that nothing meets: the newer, refused by the plan")
                .isEqualTo(t25);
        assertThat(runs.forMember(members.get("f"), t17, t25, ClassLevels.Need.NONE))
                .as("nothing at 26: the newer")
                .isEqualTo(t25);
        assertThat(runs.forMember(members.get("f"), t26, t25, ClassLevels.Need.NONE))
                .isEqualTo(t26);

        runs.ran(members.get("a"), t17, ClassLevels.Need.NONE);
        runs.ran(members.get("b"), t25, ClassLevels.Need.NONE);
        runs.ran(members.get("c"), t25, ClassLevels.Need.NONE);
        runs.ran(members.get("d"), t25, ClassLevels.Need.NONE);
        runs.ran(members.get("e"), t25, ClassLevels.Need.NONE);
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
                        "info: a: java.base opened to the tests ([java] version = 8, on JDK 17), as the JDKs of their"
                                + " level allowed reflection into it",
                        "info: d: java.base opened to the tests ([java] version = 8, on JDK 25), as the JDKs of their"
                                + " level allowed reflection into it");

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
        assertThat(runs.forMember(members.get("g"), t25, t17, ClassLevels.Need.NONE))
                .isEqualTo(t17);
        assertThat(runs.forMember(members.get("g"), t26, t25, ClassLevels.Need.NONE))
                .as("nothing in range: the newer, refused")
                .isEqualTo(t26);
        TestJdk.Runs ranged = new TestJdk.Runs();
        ranged.ran(members.get("g"), t17, ClassLevels.Need.NONE);
        assertThat(ranged.diagnostics())
                .extracting(d ->
                        J.str((Map<String, Object>) d, "severity") + ": " + J.str((Map<String, Object>) d, "message"))
                .as("on 17, in range: no line about a newer JDK")
                .noneMatch(l -> l.startsWith("error") || l.contains("nearest installed"));
        TestJdk.Runs outside = new TestJdk.Runs();
        outside.ran(members.get("g"), t25, ClassLevels.Need.NONE);
        assertThat(outside.diagnostics())
                .extracting(d ->
                        J.str((Map<String, Object>) d, "severity") + ": " + J.str((Map<String, Object>) d, "message"))
                .contains("error: g: the tests need JDK 17 to 21 ([java.test] jdk, required), and none is installed or"
                        + " could be downloaded (offline, toolchain-download refused, or none of that line in the"
                        + " catalog): install one with `jk toolchain install jdk '>=17 <22'`, or delete the"
                        + " [java.test] jdk requirement");

        TestJdk.Runs below = new TestJdk.Runs();
        below.ran(members.get("f"), t25, ClassLevels.Need.NONE);
        assertThat(below.diagnostics())
                .extracting(d -> J.str((Map<String, Object>) d, "severity"))
                .as("a suggested 26 run on 25 is refused, not fallen below")
                .contains("error");
    }

    /**
     * A jar on the test class path built for a newer line than the tests' raises their soft line to
     * it (analysis-ik's ik-core: java = 17, Lucene built for 21, JDK-17 tests failed loading it): the
     * bound 17 does not serve, the first of the member's and the pack's at or above 21 does, and the
     * plan names the jar; a requirement is not widened, and a JDK below the jar's line is an error
     * naming the jar.
     */
    @Test
    @SuppressWarnings("unchecked")
    void aTestClassPathJarForANewerLineRaisesTheTestsJdk(@TempDir Path dir) throws Exception {
        Planner.Jdk t17 = jdk(dir, "temurin-17.0.21", 17);
        Planner.Jdk t21 = jdk(dir, "temurin-21.0.9", 21);
        Planner.Jdk t25 = jdk(dir, "temurin-25.0.5", 25);
        Members members = new Members(() -> "s");
        member(members, dir, "ik", "[java]\nversion = 17\n");
        member(
                members,
                dir,
                "held",
                "[java]\nversion = 17\n\n[java.test]\njdk = { version = \"17\", required = true }\n");
        ClassLevels.Need lucene = new ClassLevels.Need(21, "lucene-core-9.12.1.jar");
        ClassLevels.Need older = new ClassLevels.Need(11, "commons-io-2.16.1.jar");
        TestJdk.Runs runs = new TestJdk.Runs();
        runs.bound(J.obj("member", "ik", "toolchain", t17.toolchain(), "home", t17.home(), "role", "test"));
        runs.bound(J.obj("member", "held", "toolchain", t17.toolchain(), "home", t17.home(), "role", "test"));
        assertThat(runs.forMember(members.get("ik"), t17, t25, ClassLevels.Need.NONE))
                .isEqualTo(t17);
        assertThat(runs.forMember(members.get("ik"), t17, t25, older))
                .as("a jar for an older line changes nothing")
                .isEqualTo(t17);
        assertThat(runs.forMember(members.get("ik"), t17, t25, lucene)).isEqualTo(t25);
        assertThat(runs.forMember(members.get("ik"), t21, t25, lucene))
                .as("the member's own when it is at or above the jar's line")
                .isEqualTo(t21);
        assertThat(runs.forMember(members.get("held"), t17, t25, lucene))
                .as("a requirement is not widened: the bound JDK of its line, refused by the plan")
                .isEqualTo(t17);
        runs.ran(members.get("ik"), t25, lucene);
        runs.ran(members.get("held"), t17, lucene);
        assertThat(runs.diagnostics())
                .extracting(d ->
                        J.str((Map<String, Object>) d, "severity") + ": " + J.str((Map<String, Object>) d, "message"))
                .contains(
                        "info: ik: their test class path needs JDK 21 (lucene-core-9.12.1.jar is built for Java 21);"
                                + " they run on temurin-25.0.5",
                        "error: held: the tests are held to JDK 17 ([java.test] jdk, required), and their class"
                                + " path's lucene-core-9.12.1.jar is built for Java 21: raise the requirement to 21 or"
                                + " later, or delete the [java.test] jdk requirement")
                .noneMatch(l -> l.contains("nearest installed"));
        assertThat(TestJdk.effective(members.get("ik"), lucene)).isEqualTo(TestJdkSpec.soft(21));

        // jkd is asked for the JDK nearest the raised line, which it was not told when it bound 17.
        Map<String, Object> raised = TestJdk.raised(members.get("ik"), t25, lucene);
        assertThat(J.map(raised, "request"))
                .containsEntry("role", "test")
                .containsEntry("request", TestJdkSpec.soft(21).request())
                .containsEntry("level", "21")
                .doesNotContainKey("stage");
        assertThat(TestJdk.raised(members.get("ik"), t21, lucene))
                .as("they run on that line already")
                .isNull();
        assertThat(TestJdk.raised(members.get("ik"), t17, older))
                .as("nothing raised it")
                .isNull();
        assertThat(TestJdk.raised(members.get("held"), t17, lucene))
                .as("a requirement is not widened")
                .isNull();
        TestJdk.Runs cold = new TestJdk.Runs();
        cold.unread.put("far.jar", "offline");
        assertThat(cold.diagnostics())
                .singleElement()
                .satisfies(d ->
                        assertThat(J.str((Map<String, Object>) d, "message")).contains("far.jar", "offline"));

        TestJdk.Runs none = new TestJdk.Runs();
        none.ran(members.get("ik"), t17, lucene);
        assertThat(none.diagnostics())
                .extracting(d ->
                        J.str((Map<String, Object>) d, "severity") + ": " + J.str((Map<String, Object>) d, "message"))
                .as("nothing at or above the jar's line: an error naming the jar, never a run that cannot load it")
                .contains("error: ik: the tests need JDK 21 or later (their class path's lucene-core-9.12.1.jar is"
                        + " built for Java 21), and none is installed or could be downloaded (offline,"
                        + " toolchain-download refused, or none of that line in the catalog): install one with"
                        + " `jk toolchain install jdk 21`");
    }

    private static void member(Members members, Path root, String id, String toml) throws Exception {
        Path d = Files.createDirectories(root.resolve(id));
        Files.writeString(d.resolve("jk.toml"), "name = \"" + id + "\"\n" + toml);
        members.read(J.obj("member", id, "dir", d.toString()));
    }
}
