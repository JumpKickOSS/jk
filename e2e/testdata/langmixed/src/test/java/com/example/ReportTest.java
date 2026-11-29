package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class ReportTest {
    @Test
    void describes() {
        assertEquals("circle 2.0 has area 12.57", Report.describe(2.0));
    }
}
