// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import cc.jumpkick.host.JkDirs;
import cc.jumpkick.repo.M2Dirs;
import cc.jumpkick.repo.PomRuntimeClasspath;
import cc.jumpkick.runtime.base.TestStorePool;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.List;
import java.util.Map;

/**
 * The flags a test JVM gets when its module's {@code [test] env} sandboxes it: CLI integration
 * tests use FFM ({@code EngineClient}, {@code MemoryProbe}) and JUnit autodetection of {@code
 * EngineTestExtension}, and a sandbox {@code JK_HOME} still reaches the host's shared caches.
 */
public final class SandboxJvmFlags {

    private SandboxJvmFlags() {}

    /**
     * {@link #of} for a test JVM on {@code classpath}: the temp-dir factory where its class is on
     * it.
     */
    public static List<String> forClasspath(Map<String, String> extras, Collection<Path> classpath) {
        return of(extras, ShortTempDirClasspath.carries(classpath));
    }

    /**
     * The flags for a test JVM whose environment adds {@code extras}; none when it adds nothing.
     * {@code shortTempDirFactory} says whether the temp-dir factory is on the test classpath.
     */
    static List<String> of(Map<String, String> extras, boolean shortTempDirFactory) {
        if (extras.isEmpty()) return List.of();
        List<String> flags = new ArrayList<>();
        flags.add("--enable-native-access=ALL-UNNAMED");
        flags.add("-Djunit.jupiter.extensions.autodetection.enabled=true");
        // The short-path factory, only where its class is: JUnit logs a stack trace per @TempDir for a
        // factory it cannot load. Cleanup stays ALWAYS: NEVER left tens of thousands of dirs on tmpfs
        // /tmp until the next @TempDir could not allocate an inode.
        if (shortTempDirFactory) {
            flags.add("-Djunit.jupiter.tempdir.factory.default=cc.jumpkick.testing.ShortTempDirFactory");
        }
        flags.add("-Djunit.jupiter.tempdir.cleanup.mode.default=always");
        String jkHome = extras.get("JK_HOME");
        if (jkHome != null && !jkHome.isBlank()) {
            // Sibling of the sandbox home: <slot>/test-shared-cache (TestCaches).
            Path jkHomeParent = Path.of(jkHome).getParent();
            if (jkHomeParent != null) {
                flags.add("-Djk.test.cache.dir=" + jkHomeParent.resolve("test-shared-cache"));
            }
            // The host pool of verified downloads every sandbox shares (TestCaches.pooled).
            flags.add("-D" + TestStorePool.PROPERTY + "=" + TestStorePool.root());
            // Sandbox JK_HOME hides the product store; first-party workers still resolve
            // Zinc from the host engine's store.
            flags.add("-D"
                    + PomRuntimeClasspath.HOST_STORE_PROPERTY
                    + "="
                    + JkDirs.store().toAbsolutePath().normalize());
            // The host store's Central artifacts live in the host's Maven local repository, not
            // in the sandbox's.
            flags.add("-D"
                    + PomRuntimeClasspath.HOST_M2_PROPERTY
                    + "="
                    + M2Dirs.localRepository().toAbsolutePath().normalize());
        }
        return flags;
    }
}
