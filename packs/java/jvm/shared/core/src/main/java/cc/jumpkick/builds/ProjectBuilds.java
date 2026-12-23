// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.builds;

import java.nio.file.Path;

/** Which project a checkout belongs to, and the lock a file several engines rewrite is written under. */
public final class ProjectBuilds {

    private ProjectBuilds() {}

    /**
     * The lock beside a whole-file ledger ({@code <ledger>.lock}): every writer that reads,
     * folds and replaces the file holds it, so two engines on one home cannot lose each
     * other's rows.
     */
    public static Path ledgerLock(Path ledger) {
        return ledger.resolveSibling(ledger.getFileName() + ".lock");
    }

    /** Opaque project id for this checkout ({@link ProjectIdentity#resolve(Path)}). */
    public static String key(Path projectDir) {
        return ProjectIdentity.resolve(projectDir).id();
    }
}
