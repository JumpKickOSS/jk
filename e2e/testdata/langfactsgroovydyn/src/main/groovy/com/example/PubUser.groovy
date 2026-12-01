package com.example

class PubUser {
    def pub = new Publisher()
    final fixed = new Publisher()

    void go() {
        pub.send("event")
    }

    void later() {
        [1, 2].each { pub.send(it) }
    }

    def relay(p) {
        p.send("x")
    }

    void steady() {
        fixed.send("steady")
    }
}
