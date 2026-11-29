package shapes.impl;

import shapes.api.Measured;
import shapes.api.Shape;

@Measured(unit = "mm")
public record Circle(double radius) implements Shape {
    @Override
    public double area() {
        return Math.PI * radius * radius;
    }
}
