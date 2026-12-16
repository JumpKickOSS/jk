package org.apache.commons.lang3;

import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;

/** The ladder's hidden test: StringUtils.isBlank counts the zero-width space as blank. */
class LadderHiddenTest {

    @Test
    void zeroWidthSpace() {
        assertTrue(StringUtils.isBlank("​"));
        assertTrue(StringUtils.isBlank(" ​\t"));
        assertFalse(StringUtils.isBlank("​a"));
        assertFalse(StringUtils.isNotBlank("​"));
        assertTrue(StringUtils.isBlank(null));
    }
}
