package shapes.api;

import java.util.List;

/** Sums of areas, one overload per way to give them. */
public final class Area {
    private Area() {}

    public static double of(Shape s) {
        return s.area();
    }

    public static double of(Shape a, Shape b) {
        return of(a) + of(b);
    }

    public static double of(List<? extends Shape> shapes) {
        double total = 0;
        for (Shape s : shapes) total += of(s);
        return total;
    }

    public static double of(Shape... shapes) {
        return of(List.of(shapes));
    }

    /** How deep a nesting of n goes, counted by calling itself. */
    public static int depth(int n) {
        return n <= 0 ? 0 : 1 + depth(n - 1);
    }
}
