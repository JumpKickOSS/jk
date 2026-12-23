// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import java.util.List;

/**
 * One {@code [java.multi-release]} entry: the module-relative source roots compiled at {@code --release
 * release} against the main classes, whose classes the jar carries under {@code
 * META-INF/versions/<release>/}.
 *
 * @param include globs over a source's path under its root ({@code module-info.java}, {@code
 *     com/acme/**}) naming the sources the entry compiles, as a Maven execution's {@code
 *     <includes>}; empty for every {@code .java} file under the roots
 */
public record ReleaseSources(int release, List<String> src, List<String> include) {

    /** The lowest release a JDK reads from {@code META-INF/versions/}. */
    public static final int FLOOR = 9;

    public ReleaseSources {
        if (release < FLOOR) {
            throw new IllegalArgumentException(
                    "a multi-release entry is for Java " + FLOOR + " or newer, got " + release);
        }
        src = src == null ? List.of() : List.copyOf(src);
        include = include == null ? List.of() : List.copyOf(include);
    }

    /** Every {@code .java} file under {@code src}. */
    public ReleaseSources(int release, List<String> src) {
        this(release, src, List.of());
    }
}
