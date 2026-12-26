package com.example

import kotlin.reflect.KProperty

const val LIMIT = 3

@JvmInline
value class Money(val cents: Long)

class Once(private val value: String) {
    operator fun getValue(owner: Any?, property: KProperty<*>): String = value
}

class Grid(var side: Int = 1) {
    val name: String by Once("grid")

    var size: Int = LIMIT

    operator fun get(i: Int): Int = i
}

inline fun twice(action: () -> Unit) {
    action()
    action()
}

inline fun <reified T> kindOf(): String = T::class.java.name

fun pad(text: String, width: Int = 8): String = text.padEnd(width)

fun String.shout(): String = uppercase()

fun pay(amount: Money): Long = amount.cents

@JvmName("spelledForJava")
fun spelledInKotlin(): Int = 1
