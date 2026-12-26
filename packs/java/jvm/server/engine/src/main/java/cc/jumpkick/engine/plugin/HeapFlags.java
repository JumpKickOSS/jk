// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** The heap flags of a forked command. */
public final class HeapFlags {

    private static final long MIB = 1L << 20;
    private static final long GIB = 1L << 30;

    private static final Pattern XMX = Pattern.compile("^(?:-J)?-Xmx(?<size>\\d+[kKmMgGtT]?)$");
    private static final Pattern MAX_HEAP_SIZE = Pattern.compile("^(?:-J)?-XX:MaxHeapSize=(?<size>\\d+[kKmMgGtT]?)$");

    private HeapFlags() {}

    /** The {@code -Xmx} the command asks for, or {@code -1} when it names none. The last flag wins. */
    public static long parseXmx(List<String> command) {
        long found = -1;
        for (String arg : command) {
            Matcher max = XMX.matcher(arg);
            if (max.matches()) {
                long size = parseSize(max.group("size"));
                if (size > 0) found = size;
                continue;
            }
            Matcher xx = MAX_HEAP_SIZE.matcher(arg);
            if (xx.matches()) {
                long size = parseSize(xx.group("size"));
                if (size > 0) found = size;
            }
        }
        return found;
    }

    /** A HotSpot size token ({@code 512m}, {@code 1g}); {@code -1} when it is not one. */
    static long parseSize(String token) {
        if (token == null || token.isEmpty()) return -1;
        char last = token.charAt(token.length() - 1);
        long mul = 1;
        String digits = token;
        if (last == 'k' || last == 'K') {
            mul = 1024;
            digits = token.substring(0, token.length() - 1);
        } else if (last == 'm' || last == 'M') {
            mul = MIB;
            digits = token.substring(0, token.length() - 1);
        } else if (last == 'g' || last == 'G') {
            mul = GIB;
            digits = token.substring(0, token.length() - 1);
        } else if (last == 't' || last == 'T') {
            mul = GIB * 1024;
            digits = token.substring(0, token.length() - 1);
        }
        try {
            return Long.parseLong(digits) * mul;
        } catch (NumberFormatException e) {
            return -1;
        }
    }
}
