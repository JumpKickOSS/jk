// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

/** Which of a member's three compiles: its main sources, its tests, or its test fixtures. */
enum Part {
    MAIN(""),
    TESTS("test"),
    FIXTURES("fixtures");

    private final String name;

    Part(String name) {
        this.name = name;
    }

    static Part of(boolean tests) {
        return tests ? TESTS : MAIN;
    }

    /** What a name of the compile's begins with before its language: {@code test-kotlin-classes}. */
    String before() {
        return name.isEmpty() ? "" : name + "-";
    }

    /** What a name of the compile's ends with: {@code ksp-test}. */
    String after() {
        return name.isEmpty() ? "" : "-" + name;
    }
}
