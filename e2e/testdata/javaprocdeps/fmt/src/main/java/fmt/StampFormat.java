package fmt;

/** The processor's helper, in a jar of its own (as JMH's generator core is in jmh-core). */
public final class StampFormat {
    private StampFormat() {}

    public static String source(String value) {
        return "package generated;\n\npublic final class TestStamp {\n    public static final String VALUE = \"" + value + "\";\n}\n";
    }
}
