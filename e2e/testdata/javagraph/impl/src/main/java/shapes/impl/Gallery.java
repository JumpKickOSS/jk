package shapes.impl;

import java.util.List;
import shapes.api.Area;
import shapes.api.Shape;

/** Uses every overload of {@link Area#of(Shape)} and calls through the interface. */
public final class Gallery {
    public static double total() {
        Shape c = new Circle(2);
        Shape s = new Square(3);
        double one = Area.of(c);
        double two = Area.of(c, s);
        double list = Area.of(List.of(c, s));
        double many = Area.of(c, s, new Square());
        Shape unit = new Shape() {
            @Override
            public double area() {
                return 1;
            }
        };
        return one + two + list + many + unit.area() + s.area();
    }
}
