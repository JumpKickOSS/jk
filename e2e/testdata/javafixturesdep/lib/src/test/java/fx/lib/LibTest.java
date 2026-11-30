package fx.lib;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class LibTest {
    @Test
    void readsItsOwnFixture() {
        assertEquals(2, LibFixture.two());
    }
}
