package com.acme.app;

import com.acme.core.Greeter;

public final class Main {
    private Main() {}

    public static String line() {
        return Greeter.greet("app");
    }

    public static void main(String[] args) {
        System.out.println(line());
    }
}
