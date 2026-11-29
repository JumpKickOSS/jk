package com.acme.shapes;

import java.util.ArrayList;
import java.util.List;

/** Shapes groups the shape types. Second sentence. */
public final class Shapes {
  public static final double EPSILON = 1e-9;
  private final List<Shape> all = new ArrayList<>();

  public Shapes() {}

  Shapes(Shape first) {
    this();
    add(first);
  }

  /** Adds one shape. */
  public void add(Shape s) {
    all.add(s);
  }

  public void add(Shape a, Shape b) {
    add(a);
    this.add(b);
  }

  public <T extends Shape> T largest(List<T> xs) {
    T best = null;
    for (T x : xs) {
      if (best == null || x.area() > best.area()) {
        best = x;
      }
    }
    return best;
  }

  public interface Shape {
    double area();

    default String label() {
      return "shape";
    }
  }

  public record Circle(double r) implements Shape {
    public Circle {
      if (r < 0) throw new IllegalArgumentException();
    }

    @Override
    public double area() {
      return Math.PI * r * r;
    }
  }

  static class Square implements Shape {
    private final double side;

    Square(double side) {
      this.side = side;
    }

    @Override
    public double area() {
      return side * side;
    }

    static class Builder {
      private double side;

      Builder side(double s) {
        side = s;
        return this;
      }

      Square build() {
        return new Square(side);
      }
    }
  }

  enum Color {
    RED,
    GREEN("g") {
      @Override
      String code() {
        return "G";
      }
    };

    private final String c;

    Color() {
      this("r");
    }

    Color(String c) {
      this.c = c;
    }

    String code() {
      return c;
    }
  }

  @interface Tag {
    String value() default "";

    int weight() default 1;
  }
}
