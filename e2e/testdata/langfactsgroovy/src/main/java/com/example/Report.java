package com.example;

public final class Report {
    private Report() {}

    public static String describe(String name) {
        return "report: " + new Greeter().greet(name);
    }
}
