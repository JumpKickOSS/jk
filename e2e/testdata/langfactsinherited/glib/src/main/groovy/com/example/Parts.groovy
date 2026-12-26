package com.example

trait Labelled {
    String label() { 'x' }
}

class Part {
    String code

    String shown() { code }

    static int total() { 1 }
}

class Bolt extends Part implements Labelled {}

class Box {
    @Delegate Part inner = new Part()
}
