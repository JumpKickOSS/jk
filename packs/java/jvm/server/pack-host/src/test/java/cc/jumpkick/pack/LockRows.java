// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Scope;
import java.util.List;

/** Lock rows of Maven Central jars, for tests of what reads them. */
final class LockRows {

    static final String CENTRAL = "central+https://repo.maven.apache.org/maven2/";

    private LockRows() {}

    /** {@code ga}'s jar at {@code version} in {@code scope}, its edges {@code deps}. */
    static Lockfile.Artifact jar(String ga, String version, String sha256, Scope scope, String... deps) {
        return new Lockfile.Artifact(
                ga + ":jar:", version, CENTRAL, "sha256:" + sha256, null, List.of(scope), List.of(deps));
    }

    static Lockfile lock(Lockfile.Artifact... rows) {
        return new Lockfile(List.of(rows));
    }
}
