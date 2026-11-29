package com.example

import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Test

class ShapesTest {
    @Test
    fun areaRounds() {
        assertEquals(3.14, area(Circle(1.0)))
    }

    @Test
    fun seesInternals() {
        assertEquals(42, secret())
    }
}
