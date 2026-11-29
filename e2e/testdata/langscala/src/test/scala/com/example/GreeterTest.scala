package com.example

import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Test

class GreeterTest:
  @Test
  def greetsByName(): Unit =
    assertEquals("Hello, Ada!", Greeter.greet("Ada"))
