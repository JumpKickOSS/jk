// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import cc.jumpkick.repo.LruMemo;
import org.jspecify.annotations.Nullable;

/**
 * Content identity → what was extracted from that content (an ABI token, a source file's digest),
 * for the life of this JVM. Keyed by {@link ClasspathFingerprint#entry}, never path or mtime: the
 * same jar bytes at two paths share one extract. A miss is the caller's to extract.
 */
final class AbiMemo {

    private static final int MAX_ENTRIES = 32_768;

    private static final LruMemo<String, String> MEMO = new LruMemo<>(MAX_ENTRIES, token -> 1);

    private AbiMemo() {}

    /** The token remembered for {@code key}, or {@code null}. */
    static @Nullable String get(String key) {
        return MEMO.get(key);
    }

    /** Remembers {@code token} for {@code key}, dropping the least recently used past the bound. */
    static void put(String key, String token) {
        MEMO.put(key, token);
    }

    /** Test seam: forget every token. */
    static void reset() {
        MEMO.clear();
    }
}
