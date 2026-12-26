// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.EnumSource;

/** Which orders of an action's inputs key it: one row per kind of input, its inputs in each order. */
class InputOrderTest {

    private static final Object A = J.obj("role", "classpath", "action", "a:java:compile", "output", "classes");
    private static final Object B = J.obj("role", "classpath", "action", "b:java:compile", "output", "classes");
    private static final Object P1 = J.obj("role", "classpath", "package", "maven:g:p", "version", "1");
    private static final Object P2 = J.obj("role", "classpath", "package", "maven:g:p", "version", "2");
    private static final Object Q = J.obj("role", "classpath", "package", "maven:g:q", "version", "1");

    enum Row {
        SIBLINGS(true, List.of(A, B), List.of(B, A)),
        PACKAGES(true, List.of(P1, Q), List.of(Q, P1)),
        A_SIBLING_AND_A_PACKAGE(true, List.of(A, Q), List.of(Q, A)),
        PROVIDED_TOOLS(true, List.of(tool("ide"), tool("libraries")), List.of(tool("libraries"), tool("ide"))),
        /** The package's own content is an input of the key already; its place in the order is not new. */
        A_VERSION_IN_ITS_PLACE(true, List.of(P1, Q), List.of(P2, Q)),
        SOURCES(false, List.of(glob("a"), glob("b")), List.of(glob("b"), glob("a"))),
        EDGES_THAT_WAIT(false, List.of(after("a"), after("b")), List.of(after("b"), after("a"))),
        STATE(false, List.of(state("a"), state("b")), List.of(state("b"), state("a"))),
        /** Each role is a list of its own: how the roles are laid out between each other says nothing. */
        ROLES(false, List.of(A, B, after("a")), List.of(after("a"), A, B)),
        ONE_ENTRY(false, List.of(A, glob("a")), List.of(glob("a"), A));

        final boolean moves;
        final List<Object> one;
        final List<Object> other;

        Row(boolean moves, List<Object> one, List<Object> other) {
            this.moves = moves;
            this.one = one;
            this.other = other;
        }

        private static Object tool(String name) {
            return J.obj("role", PluginProvided.ROLE, "name", name, "digest", "sha256:ab");
        }

        private static Object glob(String dir) {
            return J.obj("role", "source", "glob", dir + "/**");
        }

        private static Object after(String id) {
            return J.obj("role", "after", "action", id, "output", "jar");
        }

        private static Object state(String id) {
            return J.obj("role", "producer-state", "action", id, "state", true);
        }
    }

    @ParameterizedTest
    @EnumSource
    void theOrderIsKeyedWhereTheActionReadsIt(Row row) {
        assertThat(keyed(row.one)).as("the same plan twice").isEqualTo(keyed(row.one));
        if (row.moves) assertThat(keyed(row.other)).isNotEqualTo(keyed(row.one));
        else assertThat(keyed(row.other)).isEqualTo(keyed(row.one));
    }

    @Test
    void aSelectionsWholeSuiteIsKeyedOnItsOwnOrder() {
        Map<String, Object> whole = action(List.of(A, B));
        Map<String, Object> selection = action(List.of(A));
        selection.put("tests", J.obj("whole", whole));
        InputOrder.key(List.of(selection));
        assertThat(J.maps(J.map(whole, "key"), "material"))
                .extracting(m -> m.get("name"))
                .contains(InputOrder.MATERIAL);
        assertThat(J.maps(J.map(selection, "key"), "material")).hasSize(1);
    }

    private static Object keyed(List<Object> inputs) {
        Map<String, Object> action = action(inputs);
        InputOrder.key(List.of(action));
        return action.get("key");
    }

    private static Map<String, Object> action(List<Object> inputs) {
        return J.obj("id", "x", "inputs", inputs, "key", Planner.key("sha256:c0de"));
    }
}
