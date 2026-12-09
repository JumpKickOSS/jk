package com.acme.app;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class MainTest {
    @Test
    void printsTheGreeting() {
        assertEquals("Hello, app!", Main.line());
    }
}
