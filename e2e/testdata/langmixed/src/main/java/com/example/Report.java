package com.example;

/** Java that calls Kotlin. */
public final class Report {
    private Report() {}

    public static String describe(double r) {
        return "circle " + r + " has area " + ShapesKt.area(new Circle(r));
    }
}
