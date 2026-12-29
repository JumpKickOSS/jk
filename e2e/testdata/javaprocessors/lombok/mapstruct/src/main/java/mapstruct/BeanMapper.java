package mapstruct;

import org.mapstruct.Mapper;

@Mapper
public interface BeanMapper {
    BeanDto map(Bean bean);
}
