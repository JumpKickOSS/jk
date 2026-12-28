// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.runtime.base.IdeOps;
import cc.jumpkick.runtime.base.ProvidedJars;
import cc.jumpkick.testing.FakeJdk;
import cc.jumpkick.wire.protocol.IdeWireModel;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The model of modules a host read itself ({@link IdeOps#ideModel(Path, JkBuild, boolean, Map,
 * IdeOps.Sources, Path, ProvidedJars)}): the locks, jars, JDK and siblings it hands in are what
 * the model lists, and nothing is read from jk's own store, locks or JDK registry.
 */
class IdeOpsSourcesTest {

    private static final String HEX = "a".repeat(64);

    @Test
    void the_hosts_locks_jars_jdk_and_siblings_are_the_model(@TempDir Path tmp) throws Exception {
        Path jdk = FakeJdk.create(tmp.resolve("somewhere/temurin-25.0.1"), "25.0.1");
        Path ws = tmp.resolve("ws");
        Path out = tmp.resolve("out");
        Path lib = Files.createDirectories(ws.resolve("lib"));
        Path app = Files.createDirectories(ws.resolve("app"));
        Files.writeString(
                lib.resolve("jk.toml"), "name = \"lib\"\nversion = \"1\"\n\n[java]\ngroup = \"g\"\nversion = 21\n");
        Files.writeString(app.resolve("jk.toml"), "name = \"app\"\nversion = \"1\"\n\n[java]\ngroup = \"g\"\n");
        Map<Path, JkBuild> modules = new LinkedHashMap<>();
        modules.put(lib, JkBuildParser.parse(lib.resolve("jk.toml")));
        modules.put(app, JkBuildParser.parse(app.resolve("jk.toml")));
        Path jar = Files.writeString(
                Files.createDirectories(tmp.resolve("pkgs")).resolve("commons-lang3-3.21.0.jar"), "jar");
        Lockfile.Artifact row = new Lockfile.Artifact(
                "org.apache.commons:commons-lang3",
                "3.21.0",
                "central",
                "sha256:" + HEX,
                null,
                List.of(Scope.MAIN),
                List.of(),
                null);
        // The tests' own version of what main has is on no class path; the processors' is on theirs.
        Path tool = Files.writeString(tmp.resolve("pkgs/commons-lang3-3.0.jar"), "tool");
        Lockfile lock = new Lockfile(List.of(
                other("3.0", "b", Scope.PROCESSOR),
                other("3.1", "c", Scope.TEST),
                row,
                other("1.0", "d", Scope.PLUGIN)));

        IdeOps.Sources sources = new IdeOps.Sources() {
            @Override
            public @Nullable Lockfile lock(Path dir, JkBuild module) {
                return dir.equals(lib) ? lock : null;
            }

            @Override
            public @Nullable Path jar(Lockfile.Artifact pkg) {
                return HEX.equals(pkg.checksumHex()) ? jar : tool;
            }

            @Override
            public @Nullable Path sources(Lockfile.Artifact pkg) {
                return null;
            }

            @Override
            public Path javaHome(Path dir, JkBuild module) {
                return jdk;
            }

            @Override
            public Path outputs(Path dir) {
                return out.resolve(ws.relativize(dir));
            }

            @Override
            public List<String[]> siblings(Path dir, JkBuild module, Map<Path, JkBuild> all) {
                return dir.equals(app)
                        ? List.<String[]>of(new String[] {"lib", IdeWireModel.SCOPE_COMPILE})
                        : List.of();
            }
        };
        Path pointers = tmp.resolve("pointers");
        IdeWireModel m = IdeOps.ideModel(ws, modules.get(lib), true, modules, sources, pointers, ProvidedJars.NONE);

        assertThat(m.error()).isNull();
        assertThat(m.names()).containsExactly("lib", "app");
        assertThat(m.workspace()).isTrue();
        // The build's outputs are where its host says; what an IDE compiles stays under the module.
        assertThat(m.classesDirs())
                .containsExactly(
                        out.resolve("lib/classes").toString(),
                        out.resolve("app/classes").toString());
        assertThat(m.testClassesDirs())
                .containsExactly(
                        out.resolve("lib/test-classes").toString(),
                        out.resolve("app/test-classes").toString());
        assertThat(m.jdtClassesDirs().getFirst()).startsWith(lib.toString());
        assertThat(m.libJars()).containsExactly(jar.toString(), tool.toString());
        assertThat(m.libEntries()).containsExactly("0|org.apache.commons:commons-lang3:3.21.0|MAIN");
        assertThat(m.processorJars()).containsExactly("0|" + tool);
        assertThat(m.siblingRefs()).containsExactly("1|lib|COMPILE");
        assertThat(m.sdkLevels()).containsExactly("21", "25");
        // The SDK is a stable pointer under the directory given, aimed at the host's JDK.
        assertThat(m.sdkHomes().getFirst()).startsWith(pointers.toString());
        assertThat(Path.of(m.sdkHomes().getFirst()).toRealPath()).isEqualTo(jdk.toRealPath());
    }

    private static Lockfile.Artifact other(String version, String hex, Scope scope) {
        return new Lockfile.Artifact(
                "org.apache.commons:commons-lang3",
                version,
                "central",
                "sha256:" + hex.repeat(64),
                null,
                List.of(scope),
                List.of(),
                null);
    }
}
