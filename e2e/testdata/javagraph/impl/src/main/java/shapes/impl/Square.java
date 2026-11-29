package shapes.impl;

import shapes.api.Shape;

public class Square implements Shape {
    private final double side;
    int resized;

    public Square(double side) {
        this.side = side;
    }

    public Square() {
        this(1);
    }

    @Override
    public double area() {
        return side * side;
    }

    Square grow() {
        resized++;
        return new Square(side * 2);
    }
}
