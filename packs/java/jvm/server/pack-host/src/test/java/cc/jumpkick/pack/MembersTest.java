// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class MembersTest {

    @Test
    void aMemberInJkdsFormatReadsWithTheRootsJavaTable(@TempDir Path dir) throws Exception {
        Files.writeString(
                dir.resolve("jk.toml"),
                "name = \"app\"\n[java]\nversion = 21\ngroup = \"g\"\n"
                        + "[java.dependencies]\ncommons-lang3 = \"3.21.0\"\n[java.test]\nfixtures = true\n");
        Members members = new Members(() -> "s");
        Map<String, Object> r = members.read(J.obj("member", ".", "dir", dir.toString(), "version", "1.0"));
        assertThat(J.maps(r, "diagnostics")).isEmpty();
        assertThat(J.maps(r, "packages"))
                .extracting(p -> p.get("package"))
                .containsExactly("maven:org.apache.commons:commons-lang3");
        Members.Member m = members.get(".");
        assertThat(m.release()).isEqualTo(21);
        assertThat(m.group()).isEqualTo("g");
        assertThat(m.build().build().fixtures()).isNotNull();
    }

    @Test
    void anAnswerIsKeptWhileTheStampHolds(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"app\"\n[java]\nversion = 25\n");
        AtomicReference<String> stamp = new AtomicReference<>("a");
        Members members = new Members(stamp::get);
        Map<String, Object> p = J.obj("member", ".", "dir", dir.toString());
        Map<String, Object> first = members.read(p);
        assertThat(members.read(p)).isSameAs(first);
        Files.writeString(dir.resolve("jk.toml"), "name = \"app\"\n[java]\nversion = 21\n");
        stamp.set("b");
        assertThat(members.read(p)).isNotSameAs(first);
        assertThat(members.get(".").release()).isEqualTo(21);
    }

    /**
     * Packages come in scope order, whatever order the model's map iterates in: that map is an
     * immutable copy whose order changes from one JVM to the next, and jkd compares a cached
     * member/read with a restarted host's answer (a difference re-plans everything).
     */
    @Test
    void packagesComeInScopeOrder(@TempDir Path dir) throws Exception {
        Files.writeString(
                dir.resolve("jk.toml"),
                "name = \"app\"\n[java]\nversion = 21\ngroup = \"g\"\n"
                        + "[java.processor-dependencies]\nlombok = \"1.18.48\"\n"
                        + "[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n"
                        + "[java.runtime-dependencies]\nslf4j-simple = \"2.0.17\"\n"
                        + "[java.dependencies]\ncommons-lang3 = \"3.21.0\"\n");
        Map<String, Object> r =
                new Members(() -> "s").read(J.obj("member", ".", "dir", dir.toString(), "version", "1.0"));
        assertThat(J.maps(r, "packages"))
                .extracting(p -> J.strs(p, "roles").getFirst())
                .containsExactly("dependencies", "runtime-dependencies", "test-dependencies", "processor-dependencies");
    }
}
