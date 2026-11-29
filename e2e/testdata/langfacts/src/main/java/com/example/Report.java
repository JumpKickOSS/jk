package com.example;

import java.util.List;

/** Java that calls Kotlin. */
public final class Report {
    private Report() {}

    public static String describe(double r) {
        Registry reg = new Registry();
        reg.register(new Circle(r));
        return "total " + ShapesKt.total(List.of(new Circle(r))) + " of " + reg.getCount();
    }
}
