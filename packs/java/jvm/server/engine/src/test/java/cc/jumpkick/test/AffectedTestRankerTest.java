// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.config.TestSelection;
import cc.jumpkick.task.ClassAbi;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class AffectedTestRankerTest {

    @Test
    void body_only_name_match_ranks_foo_test_first() {
        var foo = new ClassAbi.Fingerprint("api");
        var fooNow = new ClassAbi.Fingerprint("api");
        TestClassIndex.Entry test =
                new TestClassIndex.Entry("com.acme.FooTest", Set.of("com.acme.Foo"), Set.of(), Set.of(), "Foo", true);
        AffectedTests r = AffectedTestRanker.rank(new AffectedTestRanker.Inputs(
                Path.of("/ws/api"),
                "com.acme:api",
                Path.of("/ws"),
                TestSelection.DEFAULT,
                List.of("api/src/main/java/com/acme/Foo.java"),
                Map.of("com.acme.Foo", foo),
                Map.of("com.acme.Foo", fooNow),
                List.of(),
                List.of(test),
                Set.of("com.acme.Foo"),
                List.of()));
        assertThat(r.refused()).isFalse();
        assertThat(r.classNames()).containsExactly("com.acme.FooTest");
        assertThat(r.ranked().getFirst().score()).isEqualTo(100);
    }

    @Test
    void abi_import_outranks_unrelated() {
        var prev = new ClassAbi.Fingerprint("api1");
        var now = new ClassAbi.Fingerprint("api2");
        TestClassIndex.Entry importer =
                new TestClassIndex.Entry("com.acme.BarTest", Set.of("com.acme.Foo"), Set.of(), Set.of(), "Bar", true);
        TestClassIndex.Entry other =
                new TestClassIndex.Entry("com.acme.BazTest", Set.of("com.acme.Baz"), Set.of(), Set.of(), "Baz", true);
        AffectedTests r = AffectedTestRanker.rank(new AffectedTestRanker.Inputs(
                Path.of("/ws/api"),
                "com.acme:api",
                Path.of("/ws"),
                TestSelection.DEFAULT,
                List.of("api/src/main/java/com/acme/Foo.java"),
                Map.of("com.acme.Foo", prev),
                Map.of("com.acme.Foo", now),
                List.of(),
                List.of(importer, other),
                Set.of("com.acme.Foo", "com.acme.Baz"),
                List.of()));
        assertThat(r.classNames()).containsExactly("com.acme.BarTest");
        assertThat(r.ranked().getFirst().score()).isEqualTo(90);
    }

    @Test
    void exclude_tag_drops_class() {
        var foo = new ClassAbi.Fingerprint("a");
        var fooNow = new ClassAbi.Fingerprint("a");
        TestClassIndex.Entry slow = new TestClassIndex.Entry(
                "com.acme.FooTest", Set.of("com.acme.Foo"), Set.of("slow"), Set.of("slow"), "Foo", true);
        AffectedTests r = AffectedTestRanker.rank(new AffectedTestRanker.Inputs(
                Path.of("/ws/api"),
                "com.acme:api",
                Path.of("/ws"),
                TestSelection.of(List.of(), false, List.of(), List.of("slow")),
                List.of("api/src/main/java/com/acme/Foo.java"),
                Map.of("com.acme.Foo", foo),
                Map.of("com.acme.Foo", fooNow),
                List.of(),
                List.of(slow),
                Set.of("com.acme.Foo"),
                List.of()));
        assertThat(r.ranked()).isEmpty();
    }

    /** A batch that edits a fast-tier test still ranks the integration classes against its other edits. */
    @Test
    void a_dirty_test_outside_the_selection_leaves_the_rest_ranked() {
        var prev = new ClassAbi.Fingerprint("api1");
        var now = new ClassAbi.Fingerprint("api2");
        TestClassIndex.Entry it = new TestClassIndex.Entry(
                "com.acme.FooIT", Set.of("com.acme.Foo"), Set.of("integration"), Set.of("integration"), "FooI", true);
        AffectedTests r = AffectedTestRanker.rank(new AffectedTestRanker.Inputs(
                Path.of("/ws/api"),
                "com.acme:api",
                Path.of("/ws"),
                TestSelection.of(List.of("integration"), false, List.of(), List.of()),
                List.of("api/src/test/java/com/acme/FooTest.java", "api/src/main/java/com/acme/Foo.java"),
                Map.of("com.acme.Foo", prev),
                Map.of("com.acme.Foo", now),
                List.of(),
                List.of(it),
                Set.of("com.acme.Foo"),
                List.of()));
        assertThat(r.refused()).isFalse();
        assertThat(r.classNames()).containsExactly("com.acme.FooIT");
    }

    @Test
    void a_class_with_a_record_ranks_by_it_and_one_without_by_its_imports() {
        var prev = new ClassAbi.Fingerprint("api1");
        var now = new ClassAbi.Fingerprint("api2");
        List<TestClassIndex.Entry> tests = List.of(
                new TestClassIndex.Entry(
                        "com.acme.ImportsButNeverRanIt", Set.of("com.acme.Foo"), Set.of(), Set.of(), "", true),
                new TestClassIndex.Entry("com.acme.RanIt", Set.of(), Set.of(), Set.of(), "", true),
                new TestClassIndex.Entry("com.acme.NoRecord", Set.of("com.acme.Foo"), Set.of(), Set.of(), "", true),
                new TestClassIndex.Entry("com.acme.ReachesIt", Set.of(), Set.of(), Set.of(), "", true));
        AffectedTests r = AffectedTestRanker.rank(new AffectedTestRanker.Inputs(
                Path.of("/ws/api"),
                "com.acme:api",
                Path.of("/ws"),
                TestSelection.DEFAULT,
                List.of("api/src/main/java/com/acme/Foo.java"),
                Map.of("com.acme.Foo", prev),
                Map.of("com.acme.Foo", now),
                List.of(),
                tests,
                Set.of("com.acme.Foo"),
                List.of(),
                Map.of(),
                Map.of(
                        "com.acme.ImportsButNeverRanIt", "",
                        "com.acme.RanIt", "cone-ran:com.acme.Foo",
                        "com.acme.ReachesIt", "cone:com.acme.Foo")));
        assertThat(r.ranked())
                .extracting(AffectedTests.Row::className, AffectedTests.Row::reason)
                .containsExactly(
                        tuple("com.acme.RanIt", "cone-ran:com.acme.Foo"),
                        tuple("com.acme.NoRecord", "abi-import:com.acme.Foo"),
                        tuple("com.acme.ReachesIt", "cone:com.acme.Foo"));
    }

    @Test
    void a_recorded_read_of_a_changed_resource_ranks_instead_of_refusing() {
        TestClassIndex.Entry reader =
                new TestClassIndex.Entry("com.acme.ReadsIt", Set.of(), Set.of(), Set.of(), "", true);
        AffectedTests r = AffectedTestRanker.rank(new AffectedTestRanker.Inputs(
                Path.of("/ws/api"),
                "com.acme:api",
                Path.of("/ws"),
                TestSelection.DEFAULT,
                List.of("api/src/test/resources/orders.json"),
                Map.of(),
                Map.of(),
                List.of(),
                List.of(reader),
                Set.of(),
                List.of(),
                Map.of(),
                Map.of("com.acme.ReadsIt", "reads:api/src/test/resources/orders.json")));
        assertThat(r.refused()).isFalse();
        assertThat(r.classNames()).containsExactly("com.acme.ReadsIt");
    }

    @Test
    void production_package_named_test_is_not_a_test_source() {
        assertThat(AffectedTestRanker.isTestSource("src/main/java/cc/jumpkick/test/Foo.java"))
                .isFalse();
        assertThat(AffectedTestRanker.isMainSource("src/main/java/cc/jumpkick/test/Foo.java"))
                .isTrue();
        assertThat(AffectedTestRanker.isTestSource("src/test/java/cc/jumpkick/test/FooTest.java"))
                .isTrue();
    }

    @Test
    void dirty_main_in_test_package_name_matches_not_test_src() {
        TestClassIndex.Entry test =
                new TestClassIndex.Entry("cc.jumpkick.test.FooTest", Set.of(), Set.of(), Set.of(), "Foo", true);
        AffectedTests r = AffectedTestRanker.rank(new AffectedTestRanker.Inputs(
                Path.of("/ws/engine"),
                "cc.jumpkick:engine",
                Path.of("/ws"),
                TestSelection.DEFAULT,
                List.of("engine/src/main/java/cc/jumpkick/test/Foo.java"),
                Map.of(),
                Map.of(),
                List.of(),
                List.of(test),
                Set.of(),
                List.of()));
        assertThat(r.refused()).isFalse();
        assertThat(r.classNames()).containsExactly("cc.jumpkick.test.FooTest");
        assertThat(r.ranked().getFirst().reason()).startsWith("name-");
        assertThat(r.ranked().getFirst().reason()).doesNotContain("test-src");
    }

    @Test
    void dirty_test_source_ranks_through_its_entry() {
        TestClassIndex.Entry test =
                new TestClassIndex.Entry("com.acme.FooTest", Set.of(), Set.of(), Set.of(), "Foo", true);
        AffectedTests r = rankDirtyTest(TestSelection.DEFAULT, List.of(test));
        assertThat(r.refused()).isFalse();
        assertThat(r.classNames()).containsExactly("com.acme.FooTest");
        assertThat(r.ranked().getFirst().reason()).isEqualTo("test-src");
        assertThat(r.ranked().getFirst().score()).isEqualTo(110);
    }

    /** The callers leave out what tags and {@code [java.test] exclude-classes} keep from the run. */
    @Test
    void dirty_test_source_without_an_entry_is_not_ranked() {
        AffectedTests r = rankDirtyTest(TestSelection.DEFAULT, List.of());
        assertThat(r.refused()).isFalse();
        assertThat(r.ranked()).isEmpty();
    }

    @Test
    void dirty_test_source_of_a_class_with_no_tests_is_not_ranked() {
        TestClassIndex.Entry helper =
                new TestClassIndex.Entry("com.acme.FooTest", Set.of(), Set.of(), Set.of(), "Foo", false);
        AffectedTests r = rankDirtyTest(TestSelection.DEFAULT, List.of(helper));
        assertThat(r.refused()).isFalse();
        assertThat(r.ranked()).isEmpty();
    }

    @Test
    void dirty_test_source_an_excluded_tag_drops_is_not_ranked() {
        TestClassIndex.Entry slow = new TestClassIndex.Entry(
                "com.acme.FooTest", Set.of(), Set.of("integration"), Set.of("integration"), "Foo", true);
        AffectedTests r =
                rankDirtyTest(TestSelection.of(List.of(), false, List.of(), List.of("integration")), List.of(slow));
        assertThat(r.refused()).isFalse();
        assertThat(r.ranked()).isEmpty();
    }

    private static AffectedTests rankDirtyTest(TestSelection selection, List<TestClassIndex.Entry> tests) {
        return AffectedTestRanker.rank(new AffectedTestRanker.Inputs(
                Path.of("/ws/api"),
                "com.acme:api",
                Path.of("/ws"),
                selection,
                List.of("api/src/test/java/com/acme/FooTest.java"),
                Map.of(),
                Map.of(),
                List.of(),
                tests,
                Set.of(),
                List.of()));
    }

    @Test
    void dirty_main_name_matches_source_test_without_class_files() {
        TestClassIndex.Entry test =
                new TestClassIndex.Entry("com.acme.FooTest", Set.of(), Set.of(), Set.of(), "Foo", true);
        AffectedTests r = AffectedTestRanker.rank(new AffectedTestRanker.Inputs(
                Path.of("/ws/api"),
                "com.acme:api",
                Path.of("/ws"),
                TestSelection.DEFAULT,
                List.of("api/src/main/java/com/acme/Foo.java"),
                Map.of(),
                Map.of(),
                List.of(),
                List.of(test),
                Set.of(),
                List.of()));
        assertThat(r.refused()).isFalse();
        assertThat(r.classNames()).containsExactly("com.acme.FooTest");
    }

    @Test
    void foreign_abi_change_ranks_a_dependents_importer() {
        // Module B is a clean dependent: no local dirty paths, but its test imports a type
        // module A classified as ABI-changed.
        TestClassIndex.Entry importer = new TestClassIndex.Entry(
                "com.acme.b.BarTest", Set.of("com.acme.a.Foo"), Set.of(), Set.of(), "Bar", true);
        AffectedTests r = AffectedTestRanker.rank(new AffectedTestRanker.Inputs(
                Path.of("/ws/b"),
                "com.acme:b",
                Path.of("/ws"),
                TestSelection.DEFAULT,
                List.of(),
                Map.of(),
                Map.of(),
                List.of(),
                List.of(importer),
                Set.of("com.acme.a.Foo", "com.acme.b.Bar"),
                List.of(new AffectedTests.ModuleRow("b", "com.acme:b", "dependent")),
                Map.of("com.acme.a.Foo", ClassAbi.Kind.ABI)));
        assertThat(r.refused()).isFalse();
        assertThat(r.classNames()).containsExactly("com.acme.b.BarTest");
        assertThat(r.ranked().getFirst().score()).isEqualTo(90);
        assertThat(r.ranked().getFirst().reason()).isEqualTo("abi-import:com.acme.a.Foo");
        assertThat(r.modules().getFirst().why()).isEqualTo("dependent");
    }

    @Test
    void foreign_body_change_ranks_importer_at_body_import() {
        TestClassIndex.Entry importer = new TestClassIndex.Entry(
                "com.acme.b.BarTest", Set.of("com.acme.a.Foo"), Set.of(), Set.of(), "Bar", true);
        AffectedTests r = AffectedTestRanker.rank(new AffectedTestRanker.Inputs(
                Path.of("/ws/b"),
                "com.acme:b",
                Path.of("/ws"),
                TestSelection.DEFAULT,
                List.of(),
                Map.of(),
                Map.of(),
                List.of(),
                List.of(importer),
                Set.of("com.acme.a.Foo"),
                List.of(),
                Map.of("com.acme.a.Foo", ClassAbi.Kind.BODY)));
        assertThat(r.classNames()).containsExactly("com.acme.b.BarTest");
        assertThat(r.ranked().getFirst().score()).isEqualTo(80);
    }

    @Test
    void foreign_change_name_matches_a_dependents_test() {
        TestClassIndex.Entry named =
                new TestClassIndex.Entry("com.acme.b.FooTest", Set.of(), Set.of(), Set.of(), "Foo", true);
        AffectedTests r = AffectedTestRanker.rank(new AffectedTestRanker.Inputs(
                Path.of("/ws/b"),
                "com.acme:b",
                Path.of("/ws"),
                TestSelection.DEFAULT,
                List.of(),
                Map.of(),
                Map.of(),
                List.of(),
                List.of(named),
                Set.of(),
                List.of(),
                Map.of("com.acme.a.Foo", ClassAbi.Kind.BODY)));
        assertThat(r.classNames()).containsExactly("com.acme.b.FooTest");
        assertThat(r.ranked().getFirst().reason()).isEqualTo("name-body:com.acme.a.Foo");
    }

    @Test
    void local_changed_outranks_the_same_foreign_type() {
        var prev = new ClassAbi.Fingerprint("api1");
        var now = new ClassAbi.Fingerprint("api1");
        TestClassIndex.Entry test =
                new TestClassIndex.Entry("com.acme.FooTest", Set.of("com.acme.Foo"), Set.of(), Set.of(), "Foo", true);
        AffectedTests r = AffectedTestRanker.rank(new AffectedTestRanker.Inputs(
                Path.of("/ws/api"),
                "com.acme:api",
                Path.of("/ws"),
                TestSelection.DEFAULT,
                List.of("api/src/main/java/com/acme/Foo.java"),
                Map.of("com.acme.Foo", prev),
                Map.of("com.acme.Foo", now),
                List.of(),
                List.of(test),
                Set.of("com.acme.Foo"),
                List.of(),
                Map.of("com.acme.Foo", ClassAbi.Kind.ABI)));
        // Local classification (BODY) wins over the stale foreign ABI vote for the same FQC.
        assertThat(r.ranked().getFirst().score()).isEqualTo(100);
        assertThat(r.ranked().getFirst().reason()).isEqualTo("name-body:com.acme.Foo");
    }

    @Test
    void compact_layout_derives_full_fqcs(@TempDir Path ws) throws Exception {
        // Compact (simple) layout: main under src/<pkg>, tests under test/src/<pkg>. The string
        // heuristics dropped the first package segment; root resolution must not.
        Path module = ws.resolve("api");
        Files.writeString(
                Files.createDirectories(module).resolve("jk.toml"),
                "name = \"api\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.acme\"\nlayout = \"simple\"\n");
        Files.createDirectories(module.resolve("src/com/acme"));
        Files.createDirectories(module.resolve("test/src/com/acme"));

        TestClassIndex.Entry test =
                new TestClassIndex.Entry("com.acme.FooTest", Set.of("com.acme.Foo"), Set.of(), Set.of(), "Foo", true);
        var prev = new ClassAbi.Fingerprint("api");
        var now = new ClassAbi.Fingerprint("api");
        AffectedTests r = AffectedTestRanker.rank(new AffectedTestRanker.Inputs(
                module,
                "com.acme:api",
                ws,
                TestSelection.DEFAULT,
                List.of("api/src/com/acme/Foo.java", "api/test/src/com/acme/FooTest.java"),
                Map.of("com.acme.Foo", prev),
                Map.of("com.acme.Foo", now),
                List.of(),
                List.of(test),
                Set.of("com.acme.Foo"),
                List.of()));
        assertThat(r.refused()).isFalse();
        // The dirty test ranks under its real FQCN, and the body-only main edit name-matches it.
        assertThat(r.classNames()).containsExactly("com.acme.FooTest");
        assertThat(r.ranked().getFirst().reason()).isEqualTo("test-src");
    }

    @Test
    void compact_layout_dirty_integration_test_outside_the_selection_is_not_ranked(@TempDir Path ws) throws Exception {
        Path module = ws.resolve("api");
        Files.writeString(
                Files.createDirectories(module).resolve("jk.toml"),
                "name = \"api\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.acme\"\nlayout = \"simple\"\n");
        Files.createDirectories(module.resolve("integration/src/com/acme"));

        AffectedTests r = AffectedTestRanker.rank(new AffectedTestRanker.Inputs(
                module,
                "com.acme:api",
                ws,
                TestSelection.DEFAULT,
                List.of("api/integration/src/com/acme/FooIT.java"),
                Map.of(),
                Map.of(),
                List.of(),
                List.of(),
                Set.of(),
                List.of()));
        assertThat(r.refused()).isFalse();
        assertThat(r.ranked()).isEmpty();
    }

    @Test
    void every_candidate_is_ranked_and_the_capped_view_keeps_twenty() {
        var prev = new ClassAbi.Fingerprint("a");
        var now = new ClassAbi.Fingerprint("a");
        List<TestClassIndex.Entry> tests = new ArrayList<>();
        for (int i = 0; i < 25; i++) {
            tests.add(new TestClassIndex.Entry(
                    "com.acme.T" + i + "Test", Set.of("com.acme.Foo"), Set.of(), Set.of(), "T" + i, true));
        }
        AffectedTests r = AffectedTestRanker.rank(new AffectedTestRanker.Inputs(
                Path.of("/ws/api"),
                "com.acme:api",
                Path.of("/ws"),
                TestSelection.DEFAULT,
                List.of("api/src/main/java/com/acme/Foo.java"),
                Map.of("com.acme.Foo", prev),
                Map.of("com.acme.Foo", now),
                List.of(),
                tests,
                Set.of("com.acme.Foo"),
                List.of()));
        assertThat(r.ranked()).hasSize(25);
        assertThat(r.capped().ranked()).hasSize(20);
        assertThat(r.capped().candidateCount()).isEqualTo(25);
    }
}
