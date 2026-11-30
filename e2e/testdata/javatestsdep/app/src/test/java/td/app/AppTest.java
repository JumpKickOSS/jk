package td.app;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;

class AppTest {
    @Test
    void readsLibsTestClasses() {
        assertEquals(3, new App().value());
        assertEquals(2, td.lib.LibFixtures.two());
    }

    // Tools tell test code from main code by where it loads from (ArchUnit's DoNotIncludeTests
    // matches .*/target/test-classes/.*): a workspace member's tests say so too.
    @Test
    void loadsFromTestClasses() {
        String at = AppTest.class.getProtectionDomain().getCodeSource().getLocation().getPath();
        assertTrue(at.contains("/target/test-classes/"), at);
    }
}
