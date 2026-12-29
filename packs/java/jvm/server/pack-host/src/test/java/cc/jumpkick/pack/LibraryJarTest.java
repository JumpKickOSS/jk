// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The jar a member is on another's class path, and what is said when a program is sent out under its coordinate. */
class LibraryJarTest {

    private static final String BOOT = "[java.spring-boot]\nversion = \"4.1.2\"\n";
    private static final String QUARKUS = "[java.quarkus]\nversion = \"4.0.2.1\"\n";

    @TempDir
    Path dir;

    @Test
    void aMemberWhoseJarIsAProgramGivesOthersAJarOfItsClasses() throws Exception {
        Members members = members(Map.of(
                "plain",
                "",
                "war",
                "[java.war]\n",
                "boot",
                BOOT,
                "bootwar",
                BOOT + "\n[java.war]\n",
                "quarkus",
                QUARKUS));
        assertThat(LibraryJar.action(members.get("plain"))).isEqualTo("plain:java:jar");
        assertThat(LibraryJar.action(members.get("war"))).isEqualTo("war:java:jar");
        assertThat(LibraryJar.action(members.get("boot"))).isEqualTo("boot:java:library-jar");
        assertThat(LibraryJar.action(members.get("bootwar"))).isEqualTo("bootwar:java:library-jar");
        assertThat(LibraryJar.action(members.get("quarkus"))).isEqualTo("quarkus:java:library-jar");
    }

    @Test
    void sendingAProgramOutIsSaidAndAWarningWhereALibraryNeedsIt() throws Exception {
        String uses = "[java.dependencies]\nboot.workspace = true\n";
        Members members = members(Map.of("boot", BOOT, "lib", uses, "alone", QUARKUS));

        Map<String, Object> warned = LibraryJar.shipped(members.get("boot"), members, "install");
        assertThat(warned)
                .containsEntry("severity", "warning")
                .containsEntry(
                        "message",
                        "boot: jk install sends out the program [spring-boot] packages, not a library: what depends on"
                                + " lib needs its classes and does not see them. Move them to a member with no"
                                + " [spring-boot] table");
        assertThat(LibraryJar.shipped(members.get("alone"), members, "publish")).containsEntry("severity", "notice");
        assertThat(LibraryJar.shipped(members.get("lib"), members, "publish")).isNull();
        assertThat(LibraryJar.shipped(members.get("boot"), members, "build")).isNull();

        // Another program that uses it holds its classes itself, and a test's edge is no consumer's.
        Members others =
                members(Map.of("boot", BOOT, "top", BOOT + uses, "tests", uses.replace("[java.", "[java.test-")));
        assertThat(LibraryJar.shipped(others.get("boot"), others, "install")).containsEntry("severity", "notice");
    }

    private Members members(Map<String, String> manifests) throws Exception {
        List<Object> workspace = new ArrayList<>();
        for (String name : manifests.keySet()) {
            workspace.add(J.obj("member", name, "name", name, "packs", List.of("java")));
        }
        Files.writeString(
                dir.resolve("jk.toml"),
                "name = \"root\"\n\n[java]\ngroup = \"com.example\"\n\n[workspace]\nmembers = [\""
                        + String.join("\", \"", manifests.keySet()) + "\"]\n");
        Members members = new Members(() -> "s");
        for (Map.Entry<String, String> m : new LinkedHashMap<>(manifests).entrySet()) {
            Path d = Files.createDirectories(dir.resolve(m.getKey()));
            Files.writeString(
                    d.resolve("jk.toml"), "name = \"" + m.getKey() + "\"\n[java]\nversion = 25\n" + m.getValue());
            Map<String, Object> r = members.read(
                    J.obj("member", m.getKey(), "dir", d.toString(), "version", "1.0.0", "workspace", workspace));
            assertThat(J.maps(r, "diagnostics")).as("%s", r.get("diagnostics")).isEmpty();
        }
        return members;
    }
}
