package mig.app;

import mig.lib.Greeter;

public final class Main {
    private Main() {}

    public static void main(String[] args) {
        System.out.println(Greeter.greet("migrated"));
    }
}
