// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import org.jspecify.annotations.Nullable;

/** A build's test-class file patterns as jk's class patterns ({@code --class} syntax). */
public final class TestClassPatterns {

    private TestClassPatterns() {}

    /**
     * An Ant-style pattern over a class or source file's path (Surefire's {@code <includes>},
     * Gradle's test {@code include}) as a class pattern: {@code **}{@code /*PerformanceTest.java} is
     * {@code *PerformanceTest} (that simple name in any package), {@code org/acme/**}{@code /*IT.class}
     * is {@code org.acme.*IT}. Null when the pattern is a regex or uses a wildcard jk has not.
     */
    public static @Nullable String ant(String pattern) {
        String p = pattern;
        if (p.startsWith("%ant[") && p.endsWith("]")) p = p.substring(5, p.length() - 1);
        if (p.startsWith("%regex[") || p.contains("?") || p.contains("[") || p.contains("{") || p.contains("#")) {
            return null;
        }
        if (p.endsWith(".java")) p = p.substring(0, p.length() - ".java".length());
        else if (p.endsWith(".class")) p = p.substring(0, p.length() - ".class".length());
        while (p.startsWith("**/")) p = p.substring(3);
        p = p.replace("**/", "*").replace("**", "*").replace('/', '.').replace('\\', '.');
        return p.isEmpty() ? null : p;
    }
}
