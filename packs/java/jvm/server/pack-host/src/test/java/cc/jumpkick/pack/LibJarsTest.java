// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compile.LibDirLayout;
import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.PrintStream;
import java.util.List;
import org.junit.jupiter.api.Test;

/** No runtime jar is lost to another of its file name: the program would end in NoClassDefFoundError. */
class LibJarsTest {

    private static Object jar(String packageId, String version, String path) {
        return J.obj("role", "dependency", "name", LibJars.name(packageId, version), "path", path);
    }

    private static List<String> names(boolean versions) throws Exception {
        PrintStream sink = new PrintStream(new ByteArrayOutputStream());
        PackWorkerMain.Exec x = new PackWorkerMain.Exec(
                new Rpc(new ByteArrayInputStream(new byte[0]), sink, sink),
                "e1",
                J.obj(
                        "inputs",
                        J.list(
                                J.obj("role", "jar", "path", "/x/app.jar"),
                                jar("maven:com.a:core", "1.0", "/cas/1/core-1.0.jar"),
                                jar("maven:com.b:core", "1.0", "/cas/2/core-1.0.jar"),
                                jar("maven:io.netty:epoll:linux-x86_64", "4.2", "/cas/3/epoll-4.2-linux-x86_64.jar"),
                                J.obj("role", "dependency", "path", "/out/lib/lib-0.1.0.jar"),
                                J.obj("role", "dependency", "path", "/out/lib/lib-0.1.0.jar"))));
        return LibJars.of(x, versions).stream().map(LibDirLayout.Lib::name).toList();
    }

    @Test
    void two_groups_jars_of_one_name_both_ship() throws Exception {
        assertThat(names(true))
                .containsExactly(
                        "com.a-core-1.0.jar", "com.b-core-1.0.jar", "epoll-4.2-linux-x86_64.jar", "lib-0.1.0.jar");
    }

    @Test
    void lib_versions_false_leaves_the_versions_out() throws Exception {
        assertThat(names(false))
                .containsExactly("com.a-core.jar", "com.b-core.jar", "epoll-linux-x86_64.jar", "lib-0.1.0.jar");
    }
}
