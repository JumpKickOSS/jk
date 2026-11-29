package com.example

data class Greeting(val name: String)

object Greeter {
    fun greet(name: String): String = "Hello, ${name.ifBlank { "nobody" }}!"
}
