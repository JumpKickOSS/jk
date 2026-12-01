package mig.lib;

import org.apache.commons.lang3.StringUtils;

public final class Greeter {
    private Greeter() {}

    public static String greet(String who) {
        return "hello, " + StringUtils.capitalize(who);
    }
}
