// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.repo.RepoGroup;
import java.util.List;

/**
 * The repositories the lock of a project being imported will read: the user's and the public ones,
 * with what the project declares ahead of them, each asked as the lock asks it (its login, its
 * mirror, its policy), so what one can read the other can.
 */
@FunctionalInterface
public interface LockRepositories {

    RepoGroup with(List<RepositorySpec> declared);
}
