package immutables;

public class Uses {
    Object made() {
        return ImmutableMain.builder().name("a").build();
    }
}
