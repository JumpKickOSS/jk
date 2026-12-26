// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.facts;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

class FactsIndexTest {

    private static FactsIndex two() {
        return Fixtures.index(Fixtures.util(), Fixtures.hashing(), Fixtures.packageInfo("a/b"));
    }

    @Test
    void classes_are_sorted_by_internal_name_however_they_were_given() {
        assertThat(two().classList())
                .extracting(ClassFacts::name)
                .containsExactly("a/b/Hashing", "a/b/package-info", "a/c/Util");
        assertThat(two().classes().keySet()).containsExactly("a/b/Hashing", "a/b/package-info", "a/c/Util");
        assertThatThrownBy(() -> two().classes().put("x", Fixtures.util()))
                .isInstanceOf(UnsupportedOperationException.class);
    }

    @Test
    void a_class_is_found_by_internal_name_only() {
        assertThat(two().classNamed("a/b/Hashing")).isPresent();
        assertThat(two().classNamed("a.b.Hashing")).isEmpty();
        assertThat(two().classNamed("a/b/Missing")).isEmpty();
    }

    @Test
    void packages_are_the_sorted_set_of_declared_packages() {
        assertThat(two().packages()).containsExactly("a.b", "a.c");
        assertThat(FactsIndex.EMPTY.packages()).isEmpty();
        assertThat(Fixtures.index(Fixtures.cls("Main", List.of())).packages()).containsExactly("");
    }

    @Test
    void with_stamps_keeps_the_classes_and_replaces_the_change_detector() {
        FactsIndex restamped = two().withStamps(Map.of("z.class", "9:9"), "d2");
        assertThat(restamped.classes()).isEqualTo(two().classes());
        assertThat(restamped.stamps()).containsExactly(Map.entry("z.class", "9:9"));
        assertThat(restamped.bodyDigest()).isEqualTo("d2");
        assertThat(two().stamps()).containsExactly(Map.entry("a/b/Hashing.class", "1200:1"));
    }

    @Test
    void the_empty_index_answers_every_query_with_nothing() {
        assertThat(FactsIndex.EMPTY.classList()).isEmpty();
        assertThat(FactsIndex.EMPTY.bodyDigest()).isEmpty();
    }
}
