package mapstruct;

import org.mapstruct.Mapper;

@Mapper
public interface Main {
    Item copy(Item item);

    default String word() {
        return "one";
    }
}
