package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class ReportTest {
    @Test
    void describes() {
        assertEquals("report: HELLO, ADA", Report.describe("Ada"));
    }
}
