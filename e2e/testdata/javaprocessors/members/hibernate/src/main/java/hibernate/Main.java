package hibernate;

import jakarta.persistence.Entity;
import jakarta.persistence.Id;

@Entity
public class Main {
    @Id
    private long id;

    public String word() {
        return "one";
    }
}
