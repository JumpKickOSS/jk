package com.example;

/** Java that Kotlin calls. */
public final class JavaUtil {
    private JavaUtil() {}

    public static double round2(double x) {
        return Math.round(x * 100.0) / 100.0;
    }
}
