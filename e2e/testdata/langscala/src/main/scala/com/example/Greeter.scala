package com.example

object Greeter:
  def greet(name: String): String = s"Hello, ${if name.isBlank then "nobody" else name}!"
