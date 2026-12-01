package com.example.lib

class Holder {
    def pub = new Publisher()
    final fixed = new Publisher()

    def go() {
        pub.send("event")
    }

    def steady() {
        fixed.send("steady")
    }
}
