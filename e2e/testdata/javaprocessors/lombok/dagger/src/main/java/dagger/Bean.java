package dagger;

@lombok.Data
public class Bean {
    private String name;

    @javax.inject.Inject
    Bean() {}
}
