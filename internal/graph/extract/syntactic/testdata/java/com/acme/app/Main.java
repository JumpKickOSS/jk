package com.acme.app;

import com.acme.shapes.Shapes;
import com.acme.shapes.Shapes.Circle;

public class Main extends Base {
  public static void main(String[] args) {
    Shapes shapes = new Shapes();
    Circle c = new Circle(2);
    shapes.add(c);
    double a = c.area();
    Helper.run(a);
    new Main().greet();
    hello();
  }
}

class Base {
  void greet() {}

  void hello() {}
}
