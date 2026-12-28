// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.lock.Lockfile;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class BehindTest {

    /**
     * Members of a workspace whose root has no jk.toml: one that runs what it uses, and one whose tests
     * alone do. The warning speaks of both, and its data tells them apart.
     */
    @Test
    void a_member_whose_tests_alone_stay_behind_is_told_apart(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        read(members, dir, "lib", "");
        read(members, dir, "app", "[java.dependencies]\nlib.workspace = true\n");
        read(members, dir, "tests", "[java.test-dependencies]\nlib.workspace = true\n");
        Map<String, Resolutions.Resolved> solved = new LinkedHashMap<>();
        solved.put("lib", resolved(List.of(pkg("1.1.0")), List.of(), List.of()));
        solved.put("app", resolved(List.of(), List.of(pkg("1.0.0")), List.of(pkg("1.0.0"))));
        solved.put("tests", resolved(List.of(), List.of(), List.of(pkg("1.0.0"))));

        Map<String, Object> said = Behind.warning(Behind.of(Set.of("app", "tests"), members, solved, Map.of()));

        assertThat(J.str(said, "message", "")).contains("it, or its tests, can fail when run");
        assertThat(J.maps(J.map(said, "data"), "behind"))
                .extracting(b -> b.get("member") + " " + b.get("testsOnly"))
                .containsExactly("app false", "tests true");
    }

    private static Resolutions.Pkg pkg(String version) {
        return new Resolutions.Pkg("maven:g:ranged:jar:", version, "", "ranged.jar", null, null, "", 1, null);
    }

    private static Resolutions.Resolved resolved(
            List<Resolutions.Pkg> compile, List<Resolutions.Pkg> runtime, List<Resolutions.Pkg> tests) {
        return new Resolutions.Resolved(
                Lockfile.EMPTY,
                compile,
                compile,
                tests,
                List.of(),
                List.of(),
                List.of(),
                runtime,
                runtime,
                List.of(),
                false,
                false);
    }

    private static void read(Members members, Path dir, String name, String deps) throws Exception {
        Path d = Files.createDirectories(dir.resolve(name));
        Files.writeString(
                d.resolve("jk.toml"),
                "name = \"" + name + "\"\nversion = \"1.0.0\"\n[java]\nversion = 17\ngroup = \"g\"\n" + deps);
        List<Object> workspace = List.of(ws("lib"), ws("app"), ws("tests"));
        Map<String, Object> r =
                members.read(J.obj("member", name, "dir", d.toString(), "version", "1.0.0", "workspace", workspace));
        assertThat(J.maps(r, "diagnostics")).isEmpty();
    }

    private static Object ws(String name) {
        return J.obj("member", name, "name", name, "packs", List.of("java"));
    }
}
