// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

/**
 * The bounds on {@code java}, the {@code --release} a module compiles for. jk's floor is {@link
 * #FLOOR}, the oldest level it builds and tests for by default; a level below it is not refused,
 * since the toolchain JDK cross-compiles for it; the place for it is a module whose sources or
 * dependencies still need an API a later JDK removed. Below {@link #OLDEST} no current javac has a
 * {@code --release}, so the manifest refuses it.
 */
public final class JavaRelease {

    /** The lowest {@code java} jk builds for without a word; {@code jk import} keeps a lower declared level. */
    public static final int FLOOR = 17;

    /** The oldest {@code --release} a current javac accepts. */
    public static final int OLDEST = 8;

    private JavaRelease() {}
}
