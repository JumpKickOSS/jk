package doclinks;

public class Main {
    /** What {@link Extra} is called. */
    @lombok.Getter
    private String name;

    public String word() {
        return "one" + name;
    }
}
