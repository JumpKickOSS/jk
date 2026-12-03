// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.lock.JdkPin;
import org.jspecify.annotations.Nullable;

/** The Java jk's lock's {@code [jdk]}, which a translation into this jk's lock does not carry. */
final class OldLockJdk {

    private OldLockJdk() {}

    /**
     * What the Java jk's lock said of the JDK ({@code [jdk]}), which the translation does not carry,
     * as a note with the reason and the command that pins it here; null when it said nothing. Its
     * {@code suggested-*} was the JDK that jk happened to lock with, not a choice: this jk's key names
     * the Java level only, and any JDK of that line builds (a pin is a preference, written when asked
     * for). A {@code required-*} was a choice, and {@code --exact} keeps it.
     */
    static @Nullable String note(@Nullable JdkPin jdk) {
        if (jdk == null) return null;
        StringBuilder b = new StringBuilder();
        if (!jdk.suggestedVersion().isEmpty()) {
            b.append("the Java jk's lock suggested the JDK ")
                    .append(identity(jdk.suggestedVendor(), jdk.suggestedVersion()))
                    .append("; this lock does not carry it: a member's [java] version picks any JDK of that line;")
                    .append(" to prefer that one, `jk toolchain pin jdk ")
                    .append(identity(jdk.suggestedVendor(), jdk.suggestedVersion()))
                    .append('`');
        }
        if (!jdk.requiredVersion().isEmpty()) {
            if (!b.isEmpty()) b.append(". ");
            b.append("the Java jk's lock required the JDK ")
                    .append(identity(jdk.requiredVendor(), jdk.requiredVersion()))
                    .append("; this lock does not carry it: to require it again, `jk toolchain pin jdk ")
                    .append(identity(jdk.requiredVendor(), jdk.requiredVersion()))
                    .append(" --exact`");
        }
        return b.isEmpty() ? null : b.toString();
    }

    /** A JDK as `jk toolchain pin` names one: {@code <vendor>-<version>}, or the version alone. */
    private static String identity(String vendor, String version) {
        return vendor.isEmpty() ? version : vendor + "-" + version;
    }
}
