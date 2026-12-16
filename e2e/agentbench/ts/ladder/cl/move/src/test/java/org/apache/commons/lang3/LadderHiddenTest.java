package org.apache.commons.lang3;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.nio.file.Files;
import java.nio.file.Paths;

import org.apache.commons.lang3.util.ArraySorter;
import org.junit.jupiter.api.Test;

/** The ladder's hidden test: ArraySorter now lives in org.apache.commons.lang3.util, and only there. */
class LadderHiddenTest {

    @Test
    void moved() {
        assertArrayEquals(new int[] {1, 2, 3}, ArraySorter.sort(new int[] {3, 1, 2}));
        assertArrayEquals(new String[] {"a", "b"}, ArraySorter.sort(new String[] {"b", "a"}));
        // The test classpath also holds a released commons-lang3 (through commons-text): look at this build's classes.
        assertTrue(Files.exists(Paths.get("target/classes/org/apache/commons/lang3/util/ArraySorter.class")));
        assertFalse(Files.exists(Paths.get("target/classes/org/apache/commons/lang3/ArraySorter.class")));
    }
}
