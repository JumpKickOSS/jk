package dagger;

import dagger.Component;
import javax.inject.Inject;

public class Main {
    @Inject
    Main() {}

    public String word() {
        return "one";
    }

    @Component
    interface App {
        Main main();
    }
}
