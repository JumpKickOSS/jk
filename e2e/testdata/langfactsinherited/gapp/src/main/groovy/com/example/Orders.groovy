package com.example

import groovy.transform.CompileStatic

@CompileStatic
class Orders {
    String checked(Bolt b, Box x) {
        b.shown()
        b.label()
        x.shown()
        return b.code
    }
}

class Loose {
    void go() {
        new Bolt().shown()
        Bolt.total()
    }
}
