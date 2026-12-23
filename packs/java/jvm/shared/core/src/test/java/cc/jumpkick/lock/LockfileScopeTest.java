// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.Scope;
import java.util.EnumSet;
import java.util.List;
import org.junit.jupiter.api.Test;

class LockfileScopeTest {

    @Test
    void scopes_are_held_in_canonical_order() {
        // Constructor canonicalizes (de-duped, declaration-order via EnumSet).
        Lockfile.Artifact pkg = new Lockfile.Artifact(
                "com.example:widget",
                "1.0",
                "central+x",
                "sha256:abcd",
                null,
                List.of(Scope.TEST, Scope.MAIN, Scope.MAIN),
                List.of());
        // EnumSet returns elements in enum declaration order: MAIN comes first.
        assertThat(pkg.scopes()).containsExactly(Scope.MAIN, Scope.TEST);
    }

    @Test
    void in_any_scope_filters_correctly() {
        Lockfile.Artifact mainOnly = new Lockfile.Artifact(
                "com.foo:a", "1.0", "central+x", "sha256:a", null, List.of(Scope.MAIN), List.of());
        Lockfile.Artifact testOnly = new Lockfile.Artifact(
                "com.foo:b", "1.0", "central+x", "sha256:b", null, List.of(Scope.TEST), List.of());
        Lockfile.Artifact both = new Lockfile.Artifact(
                "com.foo:c", "1.0", "central+x", "sha256:c", null, List.of(Scope.MAIN, Scope.TEST), List.of());

        EnumSet<Scope> mainSet = EnumSet.of(Scope.MAIN);
        assertThat(mainOnly.inAnyScope(mainSet)).isTrue();
        assertThat(testOnly.inAnyScope(mainSet)).isFalse();
        assertThat(both.inAnyScope(mainSet)).isTrue();
    }
}
