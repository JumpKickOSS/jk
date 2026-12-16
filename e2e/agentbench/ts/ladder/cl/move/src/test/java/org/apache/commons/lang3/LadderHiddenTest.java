/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements.  See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License.  You may obtain a copy of the License at
 *
 *      http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */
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
