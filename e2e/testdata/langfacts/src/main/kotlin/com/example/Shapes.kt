package com.example

@Deprecated("for the test")
data class Circle(val r: Double) : Shape {
    override fun area(): Double = JavaUtil.round2(Math.PI * r * r)
}

class Registry {
    var count: Int = 0
        private set

    fun register(c: Circle) {
        count += 1
        println("registered ${c.r}")
    }
}

fun total(shapes: List<Shape>): Double = shapes.sumOf { it.area() }
