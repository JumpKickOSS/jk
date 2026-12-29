// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** What an edit of a source changes of what an annotation processor sees of it. */
class DeclaredTest {

    private static final String SOURCE = """
            package a;

            import b.Other;

            @Marked("text")
            public class A<T extends Bound> extends Base implements b.Named {
                private Field field = make("seen");
                { int initial = 1; }
                static { int first = 1; }

                /** Says it. */
                A(Param one) throws Thrown { super(one); }

                Returned<Argument> say(int times) {
                    class Local {}
                    return new Hidden("body");
                }

                record Inner(Component part) {}
            }

            enum Second { ONE }
            """;

    @TempDir
    Path dir;

    private Declared of(String text) throws Exception {
        Path file = dir.resolve("A.java");
        Files.writeString(file, text);
        return Objects.requireNonNull(Declared.read(List.of(file), List.of()).get(file));
    }

    @ParameterizedTest
    @CsvSource(delimiter = '|', textBlock = """
            "body"            | "other"          | true
            int initial = 1   | int initial = 2  | true
            int first = 1     | int first = 2    | true
            class Local {}    | class Near {}    | true
            super(one);       | super(one, 2);   | true
            "seen"            | "other"          | false
            "text"            | "other"          | false
            Says it.          | Told.            | false
            Param one         | Param two        | false
            Component part    | Component whole  | false
            ONE               | ONE, TWO         | false
            """)
    void an_edit_of_a_body_alone_declares_the_same(String old, String now, boolean same) throws Exception {
        Declared before = of(SOURCE);
        Declared after = of(SOURCE.replace(old, now));
        assertThat(after.content()).isNotEqualTo(before.content());
        assertThat(after.declarations().equals(before.declarations())).isEqualTo(same);
    }

    @Test
    void the_names_are_those_the_declarations_spell() throws Exception {
        Declared d = of(SOURCE);
        assertThat(d.names())
                .contains("Other", "Bound", "Base", "Named", "Field", "Param", "Thrown", "Returned", "Argument")
                .contains("Component", "Marked")
                .doesNotContain("Hidden", "Local");
        assertThat(d.annotations()).containsExactly("Marked");
        assertThat(d.types()).containsExactlyInAnyOrder("A", "Second");
    }

    @Test
    void a_source_that_does_not_parse_declares_all_its_words() throws Exception {
        Declared d = of("package a; class A { void f() { Hidden");
        assertThat(d.names()).contains("Hidden");
        assertThat(d.types()).containsExactly("A");
    }
}
