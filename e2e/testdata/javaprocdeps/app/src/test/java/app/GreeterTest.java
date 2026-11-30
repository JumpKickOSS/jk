package app;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class GreeterTest {
    @Test
    void greetsWithTheGeneratedStamp() {
        assertEquals("hello formatted", Greeter.greet(generated.TestStamp.VALUE));
    }
}
