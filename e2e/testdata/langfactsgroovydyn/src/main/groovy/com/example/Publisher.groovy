package com.example

class Publisher {
    def subscribers = []

    def send(event) {
        subscribers.each { it.receive(event) }
    }
}
