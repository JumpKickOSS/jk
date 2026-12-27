// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.util.List;
import java.util.Map;

/**
 * Keeps two cases of one container apart when they show one name: two invocations of a {@code
 * ParameterizedTest(name = "{0}")}, two methods of one {@code DisplayName}. A test id is a
 * container and a case and nothing else, so jkd takes the second for the first run again. The
 * first to end keeps the name; the next adds the last segment of its unique id ({@code apple
 * (#2)}). The names are kept as 64-bit hashes, 16 bytes a slot: a suite may have a million cases.
 */
final class CaseNames {

    /** Pairs at even indexes: the hash of a container and a case, 0 for a free slot, then its unique id's. */
    private long[] slots = new long[2 * 64];

    private int size;

    /** {@code id} ({@link CaseRun#testId}), its case renamed when another unique id of the run has it. */
    synchronized Map<String, Object> apart(Map<String, Object> id, String uniqueId) {
        if (!(id.get("case") instanceof String name)) return id;
        List<?> container = (List<?>) id.get("container");
        long uid = hash(1, uniqueId);
        if (owner(container, name, uid) == uid) return id;
        List<String> segments = CaseIds.segments(uniqueId);
        String own = name + " (" + segments.getLast() + ")";
        owner(container, own, uid);
        return J.obj("container", container, "case", own);
    }

    /** The unique id that has {@code name} in {@code container}: {@code uid} when none had. */
    private long owner(List<?> container, String name, long uid) {
        long key = 1;
        for (Object level : container) key = hash(key, String.valueOf(level));
        key = hash(key, name);
        int at = slot(slots, key);
        if (slots[at] == key) return slots[at + 1];
        slots[at] = key;
        slots[at + 1] = uid;
        if (++size * 3 > slots.length) grow();
        return uid;
    }

    private void grow() {
        long[] old = slots;
        slots = new long[old.length * 2];
        for (int i = 0; i < old.length; i += 2) {
            if (old[i] == 0) continue;
            int at = slot(slots, old[i]);
            slots[at] = old[i];
            slots[at + 1] = old[i + 1];
        }
    }

    /** The index of {@code key}'s pair in {@code in}, or of the free one it goes to. */
    private static int slot(long[] in, long key) {
        int pairs = in.length / 2;
        int i = (int) (key ^ key >>> 32) & pairs - 1;
        while (in[2 * i] != 0 && in[2 * i] != key) i = i + 1 & pairs - 1;
        return 2 * i;
    }

    /** FNV-1a over {@code s}, from {@code seed}; never 0, the free slot. */
    private static long hash(long seed, String s) {
        long h = seed ^ 0xcbf29ce484222325L;
        for (int i = 0; i < s.length(); i++) h = (h ^ s.charAt(i)) * 0x100000001b3L;
        h ^= h >>> 29;
        return h == 0 ? 1 : h;
    }
}
