// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import java.util.Optional;

/**
 * {@code [java.test] jdk}: the Java lines a member's tests run on. Soft by default ({@code jdk = 17}:
 * the nearest installed JDK at or above 17); {@code required = true} makes it a requirement: the
 * tests run on a JDK of exactly that line ({@code jdk = { version = "17", required = true }}), or,
 * with {@code through}, of any line from {@code version} to {@code through}
 * ({@code jdk = { version = "17", through = "21", required = true }}), downloaded when none is
 * installed. {@code jk import} writes the range when it folds in a Maven profile activated by a
 * {@code <jdk>} range: the imported build is the one Maven reads only on JDKs of that range.
 *
 * <p>{@link BuildBlock#testJdk()} holds it {@link #encoded()}: {@code "17"} soft, {@code "17..21"}
 * required (an exact line is {@code "17..17"}).
 *
 * @param low the lowest line (the soft request's line)
 * @param high the highest line a requirement admits ({@link #OPEN} for a soft request)
 * @param required whether lines outside {@code low..high} are refused
 */
public record TestJdkSpec(int low, int high, boolean required) {

    /** A soft request's upper end: no upper end. */
    public static final int OPEN = Integer.MAX_VALUE;

    public TestJdkSpec {
        if (low <= 0) throw new IllegalArgumentException("a JDK line is positive: " + low);
        if (!required) high = OPEN;
        if (high < low) throw new IllegalArgumentException("through " + high + " is below version " + low);
    }

    /** A soft request for {@code line}. */
    public static TestJdkSpec soft(int line) {
        return new TestJdkSpec(line, OPEN, false);
    }

    /** A requirement of a line from {@code low} through {@code high}. */
    public static TestJdkSpec range(int low, int high) {
        return new TestJdkSpec(low, high, true);
    }

    /** {@link BuildBlock#testJdk()} read back; empty when unset. */
    public static Optional<TestJdkSpec> parse(String encoded) {
        String s = encoded == null ? "" : encoded.strip();
        if (s.isEmpty()) return Optional.empty();
        int dots = s.indexOf("..");
        if (dots < 0) return Optional.of(soft(Integer.parseInt(s)));
        return Optional.of(range(Integer.parseInt(s.substring(0, dots)), Integer.parseInt(s.substring(dots + 2))));
    }

    /** The form {@link BuildBlock#testJdk()} holds. */
    public String encoded() {
        return required ? low + ".." + high : Integer.toString(low);
    }

    /** The manifest value: {@code 17}, or the table a requirement takes. */
    public String toml() {
        if (!required) return Integer.toString(low);
        return "{ version = \"" + low + "\"" + (high == low ? "" : ", through = \"" + high + "\"")
                + ", required = true }";
    }

    /** The manifest value of {@link BuildBlock#testJdk()} {@code encoded}; empty when unset. */
    public static String tomlOf(String encoded) {
        return parse(encoded).map(TestJdkSpec::toml).orElse("");
    }

    /** Whether the tests may run on a JDK of {@code feature}. */
    public boolean admits(int feature) {
        return feature >= low && (!required || feature <= high);
    }

    /**
     * The toolchain request for the tests' JDK: the line, softly ({@code 17}); a requirement's range
     * ({@code >=17 <22}), which binds an installed JDK in it or downloads one.
     */
    public String request() {
        return required ? ">=" + low + " <" + (high + 1) : Integer.toString(low);
    }

    /** {@code JDK 17}, {@code JDK 17 to 21}, {@code JDK 17 or later}. */
    public String describe() {
        if (!required) return "JDK " + low + " or later";
        return high == low ? "JDK " + low : "JDK " + low + " to " + high;
    }
}
