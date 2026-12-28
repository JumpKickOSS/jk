// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.version;

/**
 * The compilers of the JVM languages beside Java that a manifest names by version ({@code kotlin},
 * {@code groovy}, {@code scala} of {@code [java]}): the oldest release jk drives, the one a project
 * that names none compiles with, and the one a manifest below the oldest is told to write.
 */
public enum LanguageCompiler {
    /**
     * Two reasons stack for the floor, which is therefore a patch version:
     *
     * <ul>
     *   <li>The Kotlin compile path runs the Build Tools API's operation builders, which only exist
     *       in 2.4.0+ (2.3 has the {@code KotlinToolchains} entry point without them).
     *   <li>2.4.0 itself is unusable for jk: its K2 frontend cannot compile a script using {@code
     *       @file:Import} ({@code Expected FirResolvedTypeRef with ConeKotlinType but was
     *       FirUserTypeRefImpl}), which build logic needs in order to split a large script without
     *       compiling several. Reproduced against Kotlin's own {@code main.kts} definition, so it is
     *       the compiler and not jk's wiring. 2.4.10 fixes it.
     * </ul>
     *
     * A project below it moves as little as it can: it is told to write the floor.
     */
    KOTLIN("kotlin", "2.4.10", "2.5.0", "2.4.10"),

    /** jk's compiler worker runs the Groovy 5 compiler APIs. */
    GROOVY("groovy", "5.0", "6.0.2", "6.0.2"),

    /**
     * Scala 3's published sbt bridge matches the compiler version Zinc loads. A compiler before 3.1.2
     * cannot read the class files of the JDK jk compiles on ({@code error while loading ElementType}).
     */
    SCALA("scala", "3.1.2", "3.10.1", "3.10.1");

    private final String key;
    private final String floor;
    private final String standard;
    private final String advised;

    LanguageCompiler(String key, String floor, String standard, String advised) {
        this.key = key;
        this.floor = floor;
        this.standard = standard;
        this.advised = advised;
    }

    /** Its key in {@code [java]}. */
    public String key() {
        return key;
    }

    /** The oldest release jk drives. */
    public String floor() {
        return floor;
    }

    /** The release a project that names no version compiles with. */
    public String standard() {
        return standard;
    }

    /** The release to write in place of one below the floor. */
    public String advised() {
        return advised;
    }

    /** True when {@code version} sorts below the floor as a Maven version, a pre-release of the floor included. */
    public boolean belowFloor(String version) {
        return Versions.compare(version.trim(), floor) < 0;
    }

    /** What to do about a version below the floor, ending the sentence that names it. */
    public String tooOld() {
        return " is older than " + floor + ", the oldest release jk supports here — set " + key + " = \"" + advised
                + "\"";
    }
}
