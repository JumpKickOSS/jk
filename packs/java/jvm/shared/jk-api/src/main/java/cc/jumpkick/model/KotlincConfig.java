// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * {@code [java.kotlinc]}: {@code args} are kotlinc arguments appended after jk's own, one an entry
 * ({@code ["-opt-in", "kotlin.contracts.ExperimentalContracts"]}, or with {@code =}).
 *
 * <p>{@code test} is the {@code [java.kotlinc.test]} table: when present it replaces this one for the
 * tests' Kotlin compile, as {@code [java.javac.test]} does javac's; an empty one leaves the tests
 * without arguments. Absent, the tests compile with the main ones.
 */
public record KotlincConfig(List<String> args, @Nullable KotlincConfig test) {

    public static final KotlincConfig EMPTY = new KotlincConfig(List.of(), null);

    public KotlincConfig {
        args = List.copyOf(args);
    }

    /** {@code main} and {@code test}, one table where they are the same. */
    public static KotlincConfig of(List<String> main, List<String> test) {
        return new KotlincConfig(main, main.equals(test) ? null : new KotlincConfig(test, null));
    }

    /** What the tests' Kotlin compiles with: the {@code [java.kotlinc.test]} table when declared, else this one. */
    public KotlincConfig forTests() {
        return test == null ? this : test;
    }
}
