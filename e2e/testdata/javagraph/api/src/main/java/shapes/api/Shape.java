package shapes.api;

/** A plane figure. */
public interface Shape {
    /** Its area. */
    double area();

    default String describe() {
        return getClass().getSimpleName() + " of area " + area();
    }
}
