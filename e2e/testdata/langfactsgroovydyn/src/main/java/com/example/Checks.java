package com.example;

/** Overloads of one name, as assertj's Assertions.assertThat, and a method of its own. */
public final class Checks {
    private Checks() {}

    public static String check(String s) {
        return "string";
    }

    public static String check(CharSequence s) {
        return "chars";
    }

    public static String check(Integer i) {
        return "integer";
    }

    public static String check(Object o) {
        return "object";
    }

    public static String check(String s, Integer times) {
        return "string twice";
    }

    public static String only(String s) {
        return s;
    }
}
