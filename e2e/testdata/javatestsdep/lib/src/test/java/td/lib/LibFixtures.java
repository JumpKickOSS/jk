package td.lib;

/** Test support another member's tests read (through kind = "tests"). */
public final class LibFixtures {
    public static int two() {
        return Lib.one() + 1;
    }
}
