// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.version;

import cc.jumpkick.model.VersionSelector;

/** Whether a version selector asks for releases older than the oldest one jk supports. */
public final class VersionFloors {

    private VersionFloors() {}

    /**
     * True when {@code selector} admits no release at or above {@code floor}: an exact version is
     * older, {@code ^4} ends before 27, and a range ends before the floor. {@code ^2.2} under 2.4.10
     * reaches it, and {@code latest} names no version; both pass.
     */
    public static boolean below(VersionSelector selector, String floor) {
        return switch (selector) {
            case VersionSelector.Exact e -> Versions.compare(e.version(), floor) < 0;
            case VersionSelector.Caret c -> lineBelow(c.version(), floor, 1);
            case VersionSelector.Tilde t -> lineBelow(t.version(), floor, 2);
            case VersionSelector.Range r -> endsBefore(r.raw(), floor);
            case VersionSelector.Latest l -> false;
            case VersionSelector.Snapshot s -> false;
        };
    }

    /** Whether the line of {@code version}, its first {@code segments} numbers, is an older one than {@code floor}'s. */
    private static boolean lineBelow(String version, String floor, int segments) {
        String[] own = Versions.numericCore(version).split("\\.");
        int n = Math.min(segments, own.length);
        return Versions.compare(line(own, n), line(Versions.numericCore(floor).split("\\."), n)) < 0;
    }

    private static String line(String[] numbers, int segments) {
        StringBuilder out = new StringBuilder();
        for (int i = 0; i < segments; i++) {
            if (i > 0) out.append('.');
            out.append(i < numbers.length && !numbers[i].isEmpty() ? numbers[i] : "0");
        }
        return out.toString();
    }

    /** Whether the last bound of {@code range} ({@code >=3,<4}, {@code [3,4)}) leaves out {@code floor} and all above it. */
    private static boolean endsBefore(String range, String floor) {
        String last = range.substring(range.lastIndexOf(',') + 1).trim();
        boolean open = last.endsWith(")") || last.startsWith("<") && !last.startsWith("<=");
        boolean closed = last.endsWith("]") || last.startsWith("<=");
        String end = last.replaceAll("[\\[(<=)\\]\\s]", "");
        if (end.isEmpty() || !open && !closed) return false;
        int at = Versions.compare(end, floor);
        return open ? at <= 0 : at < 0;
    }
}
