package com.example

data class Circle(val r: Double)

fun area(c: Circle): Double = JavaUtil.round2(Math.PI * c.r * c.r)

internal fun secret(): Int = 42
