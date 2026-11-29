package trio.lib;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class NamesTest {
    @Test
    void titles() {
        assertEquals("Ada", Names.title("ada"));
    }
}
