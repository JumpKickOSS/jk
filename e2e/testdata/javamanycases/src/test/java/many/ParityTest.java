package many;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.util.stream.IntStream;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.MethodSource;

/**
 * 100,000 cases in one suite, each named at length with a character outside Latin-1, as
 * commons-lang's 85,502 are (31 MB of results): held in the pack's test driver, they ran it out of
 * heap.
 */
class ParityTest {
    static final String PADDING = "parity of a number checked against its remainder by two, one case of a"
            + " hundred thousand, named at length as a parameterized suite's cases often are, so that the"
            + " results the driver collects for the suite add up to tens of megabytes";

    static IntStream numbers() {
        return IntStream.range(0, 100_000);
    }

    @ParameterizedTest(name = "{index} \u2192 " + PADDING + " {0}")
    @MethodSource("numbers")
    void evenEveryOther(int n) {
        assertEquals(n % 2 == 0, Parity.even(n));
    }
}
