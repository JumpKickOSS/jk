package com.example.app

import com.example.lib.Holder
import com.example.lib.Publisher

/** Another member's code, writing lib's Holder.pub through its setter and by name. */
class Loud extends Publisher {
    def send(event) {
        "LOUD " + event
    }
}

class Rewire {
    static void through(Holder h) {
        h.setPub(new Loud())
    }

    static void byName(h) {
        h.pub = new Loud()
    }
}
