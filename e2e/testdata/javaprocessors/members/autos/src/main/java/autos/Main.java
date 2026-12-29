package autos;

import com.google.auto.value.AutoValue;

@AutoValue
public abstract class Main {
    public abstract String name();

    public String word() {
        return "one";
    }
}
