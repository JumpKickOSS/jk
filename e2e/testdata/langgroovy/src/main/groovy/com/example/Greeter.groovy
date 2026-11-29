package com.example

class Greeter {
    static String greet(String name) {
        "Hello, ${name?.trim() ?: 'nobody'}!"
    }
}
