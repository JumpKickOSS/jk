package mapstruct;

import org.mapstruct.Mapper;

@Mapper
public interface Extra {
    Item copy(Item item);
}
