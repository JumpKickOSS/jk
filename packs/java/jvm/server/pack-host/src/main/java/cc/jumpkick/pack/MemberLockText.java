// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import org.jspecify.annotations.Nullable;

/** A member's lock text in jkd's lock ({@code [pack.java.members]}), as {@link Resolutions} answers it. */
final class MemberLockText {

    private MemberLockText() {}

    /**
     * True when {@code a} and {@code b} are the same lock text but for the writer lines ({@code
     * generated-by…}): the lock keeps {@code a}, so jk lock after jk self update is no diff in the
     * user's repository.
     */
    static boolean sameButWriter(@Nullable String a, String b) {
        return a != null && withoutWriter(a).equals(withoutWriter(b));
    }

    private static String withoutWriter(String text) {
        StringBuilder out = new StringBuilder(text.length());
        for (String line : text.split("\\r?\\n", -1)) {
            if (!line.startsWith("generated-by")) out.append(line).append('\n');
        }
        return out.toString();
    }
}
