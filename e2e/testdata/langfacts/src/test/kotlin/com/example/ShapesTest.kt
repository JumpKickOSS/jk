package com.example

import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Test

class ShapesTest {
    @Test
    fun totals() {
        val reg = Registry()
        reg.register(Circle(1.0))
        assertEquals(3.14, total(listOf(Circle(1.0))))
        assertEquals(1, reg.count)
    }
}
