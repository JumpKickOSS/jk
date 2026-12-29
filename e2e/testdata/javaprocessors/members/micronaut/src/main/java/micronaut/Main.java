package micronaut;

import jakarta.inject.Singleton;

@Singleton
public class Main {
    private final Extra extra;

    public Main(Extra extra) {
        this.extra = extra;
    }

    public String word() {
        return "one" + extra;
    }
}
