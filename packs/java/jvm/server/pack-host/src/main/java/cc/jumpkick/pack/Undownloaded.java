// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Errors;

/** Why jkd downloaded no JDK for a request that no installed one meets. */
final class Undownloaded {

    private Undownloaded() {}

    /** What follows "none is installed": jk is offline, or what else keeps a download from being made. */
    static String why(String none) {
        return SessionContext.current().config().offlineOr(false)
                ? " and jk is offline (" + Errors.ONLINE_ONCE + " to download it)"
                : " or could be downloaded (toolchain-download refused, or none " + none + " the catalog)";
    }
}
