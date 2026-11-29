package shapes.impl;

import shapes.api.Area;

/** Shapes the tests share. */
public final class Shapes {
    private Shapes() {}

    public static double unitSquares(int n) {
        double total = 0;
        for (int i = 0; i < n; i++) total += Area.of(new Square());
        return total;
    }
}
