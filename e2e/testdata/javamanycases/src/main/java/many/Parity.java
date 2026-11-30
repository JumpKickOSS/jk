package many;

public final class Parity {
    private Parity() {}

    public static boolean even(int n) {
        return (n & 1) == 0;
    }
}
