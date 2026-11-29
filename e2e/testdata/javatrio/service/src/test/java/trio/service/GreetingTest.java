package trio.service;

import static org.junit.jupiter.api.Assertions.assertEquals;

import lombok.Value;
import org.junit.jupiter.api.Test;

class GreetingTest {
    /** Lombok in a test source: proves the test compile runs annotation processors too. */
    @Value
    static class Pair {
        String left;
        String right;
    }

    @Test
    void greets() {
        Greeting g = new Greeting("ada");
        assertEquals("ada", g.getName());
        assertEquals("Hello, Ada!", g.text());
        assertEquals("x", new Pair("x", "y").getLeft());
    }
}
