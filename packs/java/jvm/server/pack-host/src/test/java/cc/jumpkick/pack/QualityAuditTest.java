// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compile.AuditVex;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** {@code jk audit} asks once for a release, with every class path of every member that has it. */
class QualityAuditTest {

    @Test
    void a_release_one_member_runs_and_anothers_processor_has_is_present(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        List<Object> workspace = List.of(
                J.obj("member", "gen", "name", "gen", "packs", List.of("java")),
                J.obj("member", "app", "name", "app", "packs", List.of("java")));
        List<Quality.Locked> locked = new ArrayList<>();
        for (String name : List.of("gen", "app")) {
            Path d = Files.createDirectories(dir.resolve(name));
            Files.writeString(
                    d.resolve("jk.toml"), "name = \"" + name + "\"\nversion = \"1\"\n[java]\ngroup = \"g\"\n");
            members.read(J.obj("member", name, "dir", d.toString(), "version", "1", "workspace", workspace));
            Scope scope = name.equals("gen") ? Scope.PROCESSOR : Scope.RUNTIME;
            locked.add(new Quality.Locked(
                    members.get(name), LockRows.lock(LockRows.jar("org.demo:lib", "1.0", "a".repeat(64), scope))));
        }

        for (List<Quality.Locked> order : List.of(locked, locked.reversed())) {
            Map<String, Object> step = J.maps(J.obj("steps", Quality.audit(order, Map.of(), "code")), "steps")
                    .getFirst();
            Lockfile asked = Quality.lock(J.map(J.map(J.map(step, "run"), "worker"), "spec"));
            assertThat(asked.artifacts()).hasSize(1);
            assertThat(AuditVex.present(asked, "org.demo:lib", "1.0")).isTrue();
        }
    }
}
