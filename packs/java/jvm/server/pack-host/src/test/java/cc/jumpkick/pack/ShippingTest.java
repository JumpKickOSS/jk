// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.LibDir;
import cc.jumpkick.runtime.InstallPlans;
import cc.jumpkick.wire.runtime.ModuleOutcome;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * What a member ships: the POM outside a jk workspace names its siblings, the verbs ask for the
 * docs pair where jk's did, and an install keeps jk's slot policy over the action's own files.
 */
class ShippingTest {

    @Test
    void aSiblingBecomesADependencyOfThePom() {
        String bare = "<project>\n  <artifactId>b</artifactId>\n</project>\n";
        assertThat(Shipping.withSiblings(bare, List.of("g:a:1.0")))
                .contains("  <dependencies>\n    <dependency>\n      <groupId>g</groupId>\n"
                        + "      <artifactId>a</artifactId>\n      <version>1.0</version>\n    </dependency>\n  </dependencies>\n"
                        + "</project>");
        String withDeps =
                "<project>\n  <dependencies>\n    <dependency><artifactId>x</artifactId></dependency>\n  </dependencies>\n</project>\n";
        String out = Shipping.withSiblings(withDeps, List.of("g:a:1.0"));
        assertThat(out.indexOf("<artifactId>a</artifactId>")).isLessThan(out.indexOf("<artifactId>x</artifactId>"));
        assertThat(out.split("<dependencies>", -1)).hasSize(2);
        assertThat(Shipping.withSiblings(bare, List.of())).isEqualTo(bare);
    }

    @Test
    void eachVerbAsksForWhatJksDid() {
        assertThat(Shipping.Ask.of("publish")).isEqualTo(new Shipping.Ask(true, false, true, false));
        assertThat(Shipping.Ask.of("install")).isEqualTo(new Shipping.Ask(false, true, false, false));
        // A native image takes minutes and gigabytes: only jk native plans one.
        assertThat(Shipping.Ask.of("native")).isEqualTo(new Shipping.Ask(false, false, false, true));
        // A library's sources jar comes with every build, as jk's: build asks for nothing more.
        assertThat(Shipping.Ask.of("build")).isEqualTo(new Shipping.Ask(false, false, false, false));
        assertThat(Planner.Want.of("publish", J.obj()).jar()).isTrue();
        // jk install and jk publish run the tests first, as jk's did, unless -S.
        assertThat(Planner.Want.of("install", J.obj()).runTests()).isTrue();
        assertThat(Planner.Want.of("publish", J.obj("skipTests", true)).runTests())
                .isFalse();
    }

    @Test
    void theLibDirLeavesOutWhatLibExcludeNames() {
        List<Object> deps = List.of(
                J.obj("role", "dependency", "package", "maven:com.squareup.okio:okio", "version", "3.9.0"),
                J.obj("role", "dependency", "package", "maven:org.unwanted:x", "version", "1"),
                J.obj("role", "dependency", "package", "maven:com.example:keep", "version", "2"),
                J.obj("role", "dependency", "action", "lib:java:jar", "output", "jar"));
        var cfg = new LibDir("lib", true, List.of("okio", "org.unwanted:*"));
        assertThat(Shipping.libDirDeps(deps, cfg)).containsExactly(deps.get(2), deps.get(3));
        assertThat(Shipping.libDirDeps(deps, new LibDir("lib", true, List.of())))
                .isEqualTo(deps);
    }

    private static Path file(Path dir, String name, String text) throws IOException {
        Files.createDirectories(dir);
        return Files.writeString(dir.resolve(name), text, StandardCharsets.UTF_8);
    }

    @Test
    void anInstallKeepsJksSlotPolicy(@TempDir Path tmp) throws Exception {
        Path m2 = tmp.resolve("m2");
        Path out = tmp.resolve("out");
        Coordinate release = Coordinate.of("com.example", "lib", "1.0");
        Path jar = file(out, "lib-1.0.jar", "jar one");
        Path sources = file(out, "lib-1.0-sources.jar", "sources one");
        byte[] pom = "<project/>".getBytes(StandardCharsets.UTF_8);

        ModuleOutcome.Installed first = InstallPlans.installToM2(release, jar, pom, List.of(sources), m2);
        Path slot = m2.resolve("com/example/lib/1.0");
        assertThat(first.change()).isEqualTo(ModuleOutcome.Installed.Change.NEW);
        assertThat(slot.resolve("lib-1.0.jar")).hasContent("jar one");
        assertThat(slot.resolve("lib-1.0-sources.jar")).hasContent("sources one");
        assertThat(slot.resolve("lib-1.0.jar.sha1")).exists();
        assertThat(slot.resolve("_remote.repositories")).exists();
        assertThat(InstallPlans.installToM2(release, jar, pom, List.of(sources), m2)
                        .change())
                .isEqualTo(ModuleOutcome.Installed.Change.UNCHANGED);

        // A release is never replaced with other bytes; a snapshot jk wrote is.
        Files.writeString(jar, "jar two");
        assertThatThrownBy(() -> InstallPlans.installToM2(release, jar, pom, List.of(), m2))
                .isInstanceOf(IOException.class);
        Coordinate snapshot = Coordinate.of("com.example", "lib", "2.0-SNAPSHOT");
        Path snap = file(out, "lib-2.0-SNAPSHOT.jar", "snap one");
        InstallPlans.installToM2(snapshot, snap, pom, List.of(), m2);
        Files.writeString(snap, "snap two");
        assertThat(InstallPlans.installToM2(snapshot, snap, pom, List.of(), m2).change())
                .isEqualTo(ModuleOutcome.Installed.Change.REPLACED);

        // A slot another tool wrote is left alone.
        Coordinate foreign = Coordinate.of("com.example", "other", "1.0");
        file(m2.resolve("com/example/other/1.0"), "other-1.0.jar", "maven wrote this");
        Path mine = file(out, "other-1.0.jar", "jk's bytes");
        assertThatThrownBy(() -> InstallPlans.installToM2(foreign, mine, pom, List.of(), m2))
                .isInstanceOf(IOException.class);
        assertThat(m2.resolve("com/example/other/1.0/other-1.0.jar")).hasContent("maven wrote this");
    }
}
