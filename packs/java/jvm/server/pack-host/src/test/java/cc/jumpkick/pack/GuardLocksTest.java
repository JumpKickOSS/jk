// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Hashing;
import com.sun.net.httpserver.HttpServer;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.concurrent.CopyOnWriteArrayList;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The rule pack pins of a resolve ({@link GuardLocks}): when a pack is asked for again. */
class GuardLocksTest {

    private static final byte[] JAR = "a rule pack".getBytes(UTF_8);

    @Test
    void an_update_that_holds_every_member_of_a_root_leaves_its_packs_alone(@TempDir Path dir) throws Exception {
        List<String> asked = new CopyOnWriteArrayList<>();
        HttpServer http = HttpServer.create(new InetSocketAddress(InetAddress.getLoopbackAddress(), 0), 0);
        http.createContext("/", x -> {
            String path = x.getRequestURI().getPath();
            asked.add(path);
            byte[] body = path.endsWith(".jar")
                    ? JAR
                    : path.endsWith(".jar.sha256") ? Hashing.sha256Hex(JAR).getBytes(UTF_8) : new byte[0];
            x.sendResponseHeaders(body.length > 0 ? 200 : 404, body.length > 0 ? body.length : -1);
            x.getResponseBody().write(body);
            x.close();
        });
        http.start();
        try {
            Path ws = Files.createDirectories(dir.resolve("ws"));
            Files.writeString(
                    ws.resolve("jk.toml"),
                    "[java.repositories.corp]\nurl = \"http://127.0.0.1:"
                            + http.getAddress().getPort() + "/\"\ngroups = [\"com.rules\"]\n");
            Files.writeString(ws.resolve("jk-guards.toml"), "[guards]\nextends = [\"com.rules:held:1.0\"]\n");
            Members members = new Members(() -> "s");
            for (String name : List.of("app", "lib")) {
                Path d = Files.createDirectories(ws.resolve(name));
                Files.writeString(d.resolve("jk.toml"), "name = \"" + name + "\"\n[java]\nversion = 25\n");
                assertThat(J.maps(members.read(J.obj("member", name, "dir", d.toString())), "diagnostics"))
                        .isEmpty();
            }
            GuardLocks locks = new GuardLocks(new Resolutions(members), members);
            List<String> ids = List.of("app", "lib");
            List<Object> diags = new ArrayList<>();
            List<Object> pinned = locks.rows(Map.of(), ids, "lock", Set.of(), false, diags);
            assertThat(diags).isEmpty();
            assertThat(pinned).hasSize(1);
            assertThat(asked).contains("/com/rules/held/1.0/held-1.0.jar");
            Map<String, Object> section = J.obj("guards", pinned);

            asked.clear();
            assertThat(locks.rows(section, ids, "update", Set.of("app", "lib"), false, diags))
                    .isEqualTo(pinned);
            assertThat(asked).isEmpty();

            // Over a pin of bytes the repository no longer serves, one that moves a member takes
            // what it serves now; one that holds them all keeps the pin.
            Map<String, Object> older = new TreeMap<>(J.maps(section, "guards").getFirst());
            older.put("sha256", "ab".repeat(32));
            Map<String, Object> before = J.obj("guards", J.list(older));
            assertThat(locks.rows(before, ids, "update", Set.of("app", "lib"), false, new ArrayList<>()))
                    .isEqualTo(J.list(older));
            assertThat(locks.rows(before, ids, "update", Set.of("app"), false, diags))
                    .isEqualTo(pinned);
            assertThat(diags).isEmpty();
        } finally {
            http.stop(0);
        }
    }
}
