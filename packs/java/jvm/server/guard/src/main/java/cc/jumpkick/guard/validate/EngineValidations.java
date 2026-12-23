// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.validate;

import cc.jumpkick.guard.schema.Lane;
import java.util.List;
import java.util.Set;

/** The validations each lane runs beside its rules, and how they present. */
public final class EngineValidations {

    /** What {@code jk guard explain} says about a validation. */
    public record Info(String code, String lanes, String what, String why) {}

    public static final List<Info> ALL = List.of(new Info(
            TierPartition.CODE,
            "model, module",
            "the root's tag suites ([test.suites.*]) partition the tag vocabulary, and every @Tag the project wrote is a tag a tier owns",
            "a tag no tier runs is a test that never executes; a tag no tier owns runs in the fast tier by default"));

    /** Reserved codes: a user rule may not take one. */
    public static final Set<String> CODES = Set.of(TierPartition.CODE);

    private EngineValidations() {}

    public static boolean applies(Lane lane) {
        return lane == Lane.MODEL || lane == Lane.MODULE;
    }
}
