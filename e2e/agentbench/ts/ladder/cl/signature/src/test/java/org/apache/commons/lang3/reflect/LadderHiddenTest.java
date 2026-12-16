package org.apache.commons.lang3.reflect;

import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.lang.reflect.AccessibleObject;
import java.lang.reflect.Method;

import org.junit.jupiter.api.Test;

/** The ladder's hidden test: MemberUtils.setAccessibleWorkaround takes a last parameter force. */
class LadderHiddenTest {

    static class Hidden {
        public void m() {
            // a public method of a package-private class
        }
    }

    @Test
    @SuppressWarnings("deprecation")
    void force() throws Exception {
        final Method m = Hidden.class.getMethod("m");
        assertFalse(m.isAccessible());
        assertSame(m, MemberUtils.setAccessibleWorkaround(m, false));
        assertFalse(m.isAccessible());
        assertSame(m, MemberUtils.setAccessibleWorkaround(m, true));
        assertTrue(m.isAccessible());
        assertThrows(NoSuchMethodException.class,
                () -> MemberUtils.class.getDeclaredMethod("setAccessibleWorkaround", AccessibleObject.class));
    }
}
