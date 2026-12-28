// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import org.jspecify.annotations.Nullable;

/** A build's test-class file patterns as jk's class patterns ({@code --class} syntax). */
public final class TestClassPatterns {

    private TestClassPatterns() {}

    private static final String REGEX = "regex:";

    /**
     * An Ant-style pattern over a class or source file's path (Surefire's {@code <includes>},
     * Gradle's test {@code include}) as a class pattern: {@code **}{@code /*PerformanceTest.java} is
     * {@code *PerformanceTest} (that simple name in any package), {@code org/acme/**}{@code /*IT.class}
     * is {@code org.acme.*IT}. A class pattern's {@code *} crosses packages and its dotted form is
     * anchored, so a pattern that means less or more than one can say ({@code **}{@code
     * /perf/SlowTest.java}, {@code org/acme/*IT.java}) is a {@code regex:} over the binary name. Null
     * when the pattern is a regex or uses a wildcard jk has not.
     */
    public static @Nullable String ant(String pattern) {
        String p = pattern;
        if (p.startsWith("%ant[") && p.endsWith("]")) p = p.substring(5, p.length() - 1);
        if (p.startsWith("%regex[") || p.contains("?") || p.contains("[") || p.contains("{") || p.contains("#")) {
            return null;
        }
        p = p.replace('\\', '/');
        if (p.endsWith(".java")) p = p.substring(0, p.length() - ".java".length());
        else if (p.endsWith(".class")) p = p.substring(0, p.length() - ".class".length());
        else if (p.endsWith(".*") && p.indexOf('.', p.lastIndexOf('/') + 1) == p.length() - 2) {
            p = p.substring(0, p.length() - ".*".length()); // a file name's any extension
        }
        if (p.endsWith("/")) p += "**";
        boolean anywhere = false;
        while (p.startsWith("**/")) {
            p = p.substring(3);
            anywhere = true;
        }
        if (p.isEmpty()) return null;
        if (p.equals("**") || p.equals("*")) return "*";
        if (!p.contains("/")) return simpleName(p) ? p : regex(p, true);
        return anywhere || !dotted(p)
                ? regex(p, anywhere)
                : p.replace("**/", "").replace("**", "*").replace('/', '.');
    }

    /** Whether {@code *} in this simple name can only stand for part of a class's name: no package is spelled so. */
    private static boolean simpleName(String p) {
        return !p.contains("**") && p.chars().anyMatch(c -> Character.isUpperCase(c) || c == '$');
    }

    /**
     * Whether a pattern anchored at its first package says the same with dots, where {@code *}
     * crosses them: no wildcard but a closing {@code **}, or a {@code **} before a name that opens
     * with {@code *}.
     */
    private static boolean dotted(String p) {
        int star = p.indexOf('*');
        if (star < 0) return true;
        String wild = p.substring(star);
        if (star == 0 || p.charAt(star - 1) != '/') return false;
        return wild.equals("**") || (wild.startsWith("**/*") && wild.indexOf('*', 4) < 0 && wild.indexOf('/', 3) < 0);
    }

    /** {@code p} over the binary name: {@code **}{@code /} any packages, {@code *} within one name. */
    private static String regex(String p, boolean anywhere) {
        StringBuilder out = new StringBuilder(REGEX);
        if (anywhere) out.append("(.*[.])?");
        for (int i = 0; i < p.length(); i++) {
            char c = p.charAt(i);
            if (p.startsWith("**/", i)) {
                out.append("(.*[.])?");
                i += 2;
            } else if (p.startsWith("**", i)) {
                out.append(".*");
                i++;
            } else if (c == '*') {
                out.append("[^.]*");
            } else if (c == '/' || c == '.') {
                out.append("[.]");
            } else if (c == '$' || c == '+' || c == '(' || c == ')' || c == '^' || c == '|') {
                out.append('[').append(c == '^' ? "\\^" : c).append(']');
            } else {
                out.append(c);
            }
        }
        return out.toString();
    }
}
