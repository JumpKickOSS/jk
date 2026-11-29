package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Nested;
import org.junit.jupiter.api.Test;

class GreeterTest {
    @Test
    void greets() {
        assertEquals("Hello, World!", new Greeter().greet("world"));
    }

    @Nested
    class Empty {
        @Test
        void greetsNobody() {
            assertEquals("Hello, !", new Greeter().greet(""));
        }
    }
}
