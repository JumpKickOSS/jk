package org.apache.commons.lang3;

import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;

/** The ladder's hidden test: StringUtils.isEmpty is now isNullOrEmpty, with its behaviour. */
class LadderHiddenTest {

    @Test
    void renamed() {
        assertTrue(StringUtils.isNullOrEmpty(null));
        assertTrue(StringUtils.isNullOrEmpty(""));
        assertFalse(StringUtils.isNullOrEmpty(" "));
        assertFalse(StringUtils.isNullOrEmpty("bob"));
        assertThrows(NoSuchMethodException.class, () -> StringUtils.class.getMethod("isEmpty", CharSequence.class));
    }

    @Test
    void callersKeepTheirBehaviour() {
        assertTrue(StringUtils.isAnyEmpty("a", ""));
        assertFalse(StringUtils.isNotEmpty(""));
        assertTrue(CharSetUtils.count("", "a") == 0);
    }
}
