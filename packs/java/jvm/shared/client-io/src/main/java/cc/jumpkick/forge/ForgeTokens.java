// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.forge;

import java.util.Optional;

/**
 * Whoever holds the user's forge logins, asked for one by forge and host. The logins are not read in
 * this process: the program that serves it keeps them.
 */
@FunctionalInterface
public interface ForgeTokens {

    /** No forge login is held for this process. */
    ForgeTokens NONE = (kind, host) -> Optional.empty();

    /**
     * The token for {@code kind} at {@code host}.
     *
     * @throws RuntimeException when a login is stored and may not be used, naming its file
     */
    Optional<String> token(ForgeKind kind, String host);
}
