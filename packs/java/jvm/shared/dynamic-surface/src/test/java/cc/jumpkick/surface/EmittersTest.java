// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.surface;

import static cc.jumpkick.surface.DynamicSurface.Kind.REFLECTIVE_MEMBER;
import static cc.jumpkick.surface.DynamicSurface.Kind.SERVICE_IMPLEMENTATION;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.surface.DynamicSurface.Entry;
import java.util.Set;
import org.junit.jupiter.api.Test;

/** One model, two formats — including the kinds where the two disagree. */
class EmittersTest {

    @Test
    void an_initializer_member_has_no_return_type() {
        // Graal's reflect-config lists constructors under `methods` as <init>; `*** <init>;` is
        // not a legal member spec and R8 rejects the whole rule file.
        DynamicSurface surface = DynamicSurface.of(
                new Entry(REFLECTIVE_MEMBER, "com.acme.A", Set.of("<init>", "<clinit>", "run"), "library"));

        assertThat(KeepRuleEmitter.emit(surface))
                .contains("<init>(...);")
                .contains("<clinit>(...);")
                .doesNotContain("*** <init>")
                .doesNotContain("*** <clinit>")
                .contains("*** run;");
    }

    @Test
    void a_member_entry_with_no_members_keeps_the_whole_type() {
        DynamicSurface surface = DynamicSurface.of(Entry.type(REFLECTIVE_MEMBER, "com.acme.A", "x"));

        assertThat(KeepRuleEmitter.emit(surface)).contains("-keep class com.acme.A { *; }");
    }

    @Test
    void the_origin_rides_the_rule_as_a_comment() {
        DynamicSurface surface = DynamicSurface.of(Entry.type(SERVICE_IMPLEMENTATION, "com.acme.S", "index"));

        assertThat(KeepRuleEmitter.emit(surface)).isEqualTo("# index\n-keep class com.acme.S { *; }\n");
    }

    @Test
    void a_run_of_entries_from_one_origin_gets_one_comment() {
        DynamicSurface surface = DynamicSurface.of(
                Entry.type(SERVICE_IMPLEMENTATION, "com.acme.A", "index"),
                Entry.type(SERVICE_IMPLEMENTATION, "com.acme.B", "index"),
                Entry.type(SERVICE_IMPLEMENTATION, "com.acme.C", "user"));

        assertThat(KeepRuleEmitter.emit(surface)).isEqualTo("""
                        # index
                        -keep class com.acme.A { *; }
                        -keep class com.acme.B { *; }
                        # user
                        -keep class com.acme.C { *; }
                        """);
    }
}
