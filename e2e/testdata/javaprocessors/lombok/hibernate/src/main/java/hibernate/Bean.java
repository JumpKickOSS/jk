package hibernate;

import jakarta.persistence.Entity;
import jakarta.persistence.Id;

@lombok.Data
@Entity
public class Bean {
    @Id
    private long id;
    private String name;
}
