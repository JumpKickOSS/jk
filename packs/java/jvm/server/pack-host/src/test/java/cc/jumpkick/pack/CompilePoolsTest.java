// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class CompilePoolsTest {

    private static final int HOST = Runtime.version().feature();

    private static Map<String, Object> read(Members members, Path dir, String toml) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"app\"\n" + toml);
        return members.read(J.obj("member", ".", "dir", dir.toString()));
    }

    private static List<String> asked(Path dir, String toml) throws Exception {
        return J.maps(read(new Members(() -> "s"), dir, toml), "toolchains").stream()
                .map(t -> J.str(t, "role", "") + "|" + J.str(t, "request"))
                .toList();
    }

    /** A level the host's JDK knows compiles where it always did; a newer one on the member's own JDK. */
    @Test
    void onlyALevelAboveTheHostsLeavesIt() {
        assertThat(CompilePools.javac(8)).isEqualTo("javac");
        assertThat(CompilePools.javac(HOST)).isEqualTo("javac");
        assertThat(CompilePools.javac(HOST + 1)).isEqualTo("javac-member");
        assertThat(CompilePools.langs(HOST)).isEqualTo("langs");
        assertThat(CompilePools.langs(HOST + 1)).isEqualTo("langs-member");
    }

    /**
     * A third JDK is asked for only when a level is above both the host's and the member's own: the
     * member's request (its {@code [java] version}) covers every other compile.
     */
    @Test
    void aMemberAsksForACompileJdkOnlyAboveItsOwnAndTheHosts(@TempDir Path dir) throws Exception {
        int newer = HOST + 1;
        int newest = HOST + 2;
        assertThat(asked(dir, "[java]\nversion = 17\n")).containsExactly("|17", "test|17");
        assertThat(asked(dir, "[java]\nversion = " + newer + "\n"))
                .as("its own JDK compiles it")
                .containsExactly("|" + newer, "test|" + newer);
        assertThat(asked(dir, "[java]\nversion = 17\n\n[java.multi-release]\n" + HOST + " = { src = [\"src/n\"] }\n"))
                .as("the host knows the entry's level")
                .containsExactly("|17", "test|17");
        assertThat(asked(dir, "[java]\nversion = 17\n\n[java.multi-release]\n" + newer + " = { src = [\"src/n\"] }\n"))
                .contains("|17", "compile|" + newer)
                .hasSize(3);
        assertThat(asked(dir, "[java]\nversion = " + newer + "\n\n[java.javac.test]\nrelease = " + newest + "\n"))
                .contains("|" + newer, "compile|" + newest)
                .hasSize(3);
    }

    /** No JDK of the level: one sentence naming it, the command that installs one, and the key to lower. */
    @Test
    void aLevelNoJdkKnowsIsSaidPlainly(@TempDir Path dir) throws Exception {
        int newer = HOST + 1;
        Path home = Files.createDirectories(dir.resolve("temurin-" + HOST));
        Files.writeString(home.resolve("release"), "JAVA_VERSION=\"" + HOST + ".0.1\"\n");
        Planner.Jdk host = new Planner.Jdk("toolchain:jdk:temurin-" + HOST, home.toString());
        Members members = new Members(() -> "s");
        read(members, dir, "[java]\nversion = " + newer + "\n");
        assertThat(CompilePools.unknownLevel(members.get("."), host))
                .startsWith("app: not built: it compiles for Java " + newer + ", and no JDK " + newer)
                .contains("`jk toolchain install jdk " + newer + "`", "lower [java] version");
        Members known = new Members(() -> "s");
        read(known, dir, "[java]\nversion = " + HOST + "\n");
        assertThat(CompilePools.unknownLevel(known.get("."), host)).isNull();
    }
}
