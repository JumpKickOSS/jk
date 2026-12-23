// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.orchestrator;

import java.util.Set;

/**
 * The JUnit tags a test class carries, as read without running it: {@code classLevel} on the class
 * itself, which every test in it inherits, and {@code all}, those plus every method's. Tags a
 * superclass or a composed annotation adds are not seen; the runner's discovery is the authority.
 */
public record ClassTags(Set<String> classLevel, Set<String> all) {

    public ClassTags {
        classLevel = Set.copyOf(classLevel);
        all = Set.copyOf(all);
    }
}
