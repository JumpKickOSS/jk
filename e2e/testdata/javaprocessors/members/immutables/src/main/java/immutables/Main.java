package immutables;

import org.immutables.value.Value;

@Value.Immutable
public interface Main {
    String name();

    @Value.Default
    default String word() {
        return "one";
    }
}
