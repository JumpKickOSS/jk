package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class NormTest {
    @Test
    void manhattan() {
        assertEquals(7, Norm.manhattan(new Point(3, -4)));
    }
}
