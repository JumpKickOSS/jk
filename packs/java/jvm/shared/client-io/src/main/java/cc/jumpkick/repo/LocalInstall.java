// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import cc.jumpkick.model.RepositorySpec;
import java.nio.file.Path;
import java.util.Optional;
import org.jspecify.annotations.Nullable;

/**
 * This machine's installs as a lock row's source: the Maven local repository and jk's {@code
 * repos/jk-local} shelf, the two places {@code jk install} writes. A row one of them served says
 * {@code source = "local-install"} and no directory, since each machine keeps its installs where
 * it keeps them; it is read from whichever of them holds the bytes the row pins.
 *
 * <p>An install changes under a lock: the other project is rebuilt and installed again, or the
 * machine never had it. A lock whose such row no longer has its bytes here is stale, as one {@code
 * jk.toml} moved past is, so the build re-locks and reads the install again, and {@code jk explain}
 * says the same before it runs.
 */
public final class LocalInstall {

    /** The bare lockfile source of a row an install served. */
    public static final String SOURCE = RepositorySpec.LOCAL_INSTALL;

    private LocalInstall() {}

    /** True when {@code source} is {@link #SOURCE}. */
    public static boolean isSource(@Nullable String source) {
        return SOURCE.equals(source);
    }

    /**
     * {@code relativePath} with the digest {@code sha256} in one of this machine's installs: the
     * Maven local repository, then the shelf under {@code storeRoot}.
     */
    public static Optional<Path> locate(Path storeRoot, String relativePath, String sha256) {
        Path m2 = M2Dirs.localRepository().toAbsolutePath().normalize();
        // Read as the Maven local repository it is (not under SOURCE, which names the resolver's copy).
        Optional<Path> found = RepoArtifactStore.forRepository(storeRoot, "maven-local", m2.toUri())
                .locate(relativePath, sha256);
        if (found.isEmpty()) {
            found = RepoArtifactStore.forStoreId(storeRoot, RepositorySpec.JK_LOCAL)
                    .locate(relativePath, sha256);
        }
        return found.map(p -> p.toAbsolutePath().normalize());
    }
}
