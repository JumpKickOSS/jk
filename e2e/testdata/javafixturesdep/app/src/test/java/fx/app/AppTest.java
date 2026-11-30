package fx.app;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class AppTest {
    @Test
    void readsLibsFixture() {
        assertEquals(3, new App().value());
        assertEquals(2, fx.lib.LibFixture.two());
    }
}
