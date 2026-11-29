package com.example

import groovy.transform.CompileStatic

@CompileStatic
class Norm {
    static int manhattan(Point p) {
        Math.abs(p.getX()) + Math.abs(p.getY())
    }

    static String loud(String s) {
        JavaUtil.shout(s)
    }
}
