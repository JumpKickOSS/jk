// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatCode;

import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.model.Scope;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeMap;
import net.jqwik.api.Arbitraries;
import net.jqwik.api.Arbitrary;
import net.jqwik.api.Combinators;
import net.jqwik.api.ForAll;
import net.jqwik.api.Property;
import net.jqwik.api.Provide;
import org.jspecify.annotations.Nullable;

/**
 * Writing the members' locks as a section and reading them back are inverses on any locks, and
 * reading any tree at all fails only with the one typed error.
 */
class LockSectionPropertyTest {

    private static Arbitrary<String> hex(int length) {
        return Arbitraries.strings()
                .withCharRange('a', 'f')
                .withCharRange('0', '9')
                .ofLength(length);
    }

    @Provide
    Arbitrary<Lockfile.Artifact> artifacts() {
        Arbitrary<String> ga = Arbitraries.integers().between(0, 30).map(i -> "g" + (i % 7) + ":a" + i);
        Arbitrary<String> version = Arbitraries.of("1.0", "1.0.1", "2.3.4", "3.0-rc1", "4.0.0.Final", "20240101");
        Arbitrary<String> source = Arbitraries.of("central", "jk-local", "local+file:///srv/repo", "google");
        Arbitrary<String> sha = hex(64).map(h -> "sha256:" + h);
        Arbitrary<Set<Scope>> scopes =
                Arbitraries.of(Scope.class).set().ofMinSize(1).ofMaxSize(3);
        Arbitrary<List<String>> deps = ga.list().ofMaxSize(3);
        Arbitrary<@Nullable String> pinnedBy =
                Arbitraries.of("platform:org.acme:bom", "lock", "manifest").injectNull(0.5);
        Arbitrary<@Nullable String> path =
                Arbitraries.of("libs/a.jar", "../sibling/target/x.jar").injectNull(0.7);
        // Combinators keeps the source shallow: nested flatMap lambdas make palantir-java-format's
        // break search explode (minutes of CPU on this one file during `jk format`).
        return Combinators.combine(ga, version, source, sha.injectNull(0.2), scopes, deps, pinnedBy, path)
                .as((n, v, s, c, sc, d, p, pa) -> new Lockfile.Artifact(n, v, s, c, pa, new ArrayList<>(sc), d, p));
    }

    /** Few names and versions, so members share rows, and differ in them, often. */
    @Provide
    Arbitrary<Map<String, Lockfile>> members() {
        Arbitrary<List<Lockfile.Artifact>> arts =
                artifacts().list().ofMaxSize(6).map(LockSectionPropertyTest::dedupeByName);
        Arbitrary<@Nullable String> kotlin = Arbitraries.of("2.4.10", "2.3.0").injectNull(0.6);
        Arbitrary<@Nullable String> digest = hex(64).injectNull(0.5);
        Arbitrary<List<String>> platforms = Arbitraries.of("linux-amd64", "darwin-arm64", "windows-amd64")
                .list()
                .uniqueElements()
                .ofMaxSize(3);
        Arbitrary<List<Lockfile.Unpublished>> gaps = Arbitraries.of("g:a:jar:mac", "g:b:jar:${x}")
                .list()
                .uniqueElements()
                .ofMaxSize(2)
                .map(names -> names.stream()
                        .map(n -> new Lockfile.Unpublished(n, "1.0", List.of("darwin-arm64"), List.of("g:c:jar:")))
                        .toList());
        Arbitrary<Lockfile> lock = Combinators.combine(arts, kotlin, digest, platforms, gaps)
                .as((a, k, d, on, un) -> new Lockfile(
                        k,
                        null,
                        a,
                        List.of(),
                        List.of(),
                        d == null ? null : new Lockfile.NativeMetadata("0.3.33", "sha256:" + d),
                        null,
                        on,
                        un));
        return Arbitraries.maps(Arbitraries.of(".", "app", "lib", "plugins/x"), lock)
                .ofMaxSize(4);
    }

    private static List<Lockfile.Artifact> dedupeByName(List<Lockfile.Artifact> in) {
        List<Lockfile.Artifact> out = new ArrayList<>();
        for (Lockfile.Artifact a : in) {
            if (out.stream().noneMatch(o -> o.name().equals(a.name()))) out.add(a);
        }
        return out;
    }

    @Property(tries = 300)
    void every_member_reads_back_what_it_locked(@ForAll("members") Map<String, Lockfile> members) {
        Map<String, Object> section = LockSection.of(members);
        Map<String, Lockfile> read = LockSection.members(json(section));

        assertThat(read.keySet()).containsExactlyInAnyOrderElementsOf(members.keySet());
        members.forEach((id, lock) -> assertThat(read.get(id)).isEqualTo(LockSection.canonical(lock)));
        assertThat(MiniJson.write(LockSection.of(read))).isEqualTo(MiniJson.write(section));
    }

    @Property(tries = 500)
    void any_tree_reads_or_fails_with_the_one_typed_error(@ForAll("trees") Map<String, Object> tree) {
        assertThatCode(() -> {
                    try {
                        LockSection.members(tree);
                    } catch (LockSection.Malformed expected) {
                        // the one error: an unknown key, a value of another type, a row's own check
                    }
                })
                .doesNotThrowAnyException();
    }

    /** Trees of the section's own keys, most of them with something wrong. */
    @Provide
    Arbitrary<Map<String, Object>> trees() {
        Arbitrary<Object> scalar = Arbitraries.of("1.0", "g:a:jar:", "sha256:00", "main", 7L, true, List.of("main"));
        Arbitrary<Map<String, Object>> row = Arbitraries.maps(
                        Arbitraries.of(
                                "name", "version", "source", "members", "checksum", "deps", "url", "type", "odd"),
                        scalar)
                .ofMaxSize(6);
        Arbitrary<Object> holders = Arbitraries.of(
                Map.of("app", List.of("main")), Map.of("lib", List.of("nope")), Map.of(), List.of("app"), "app");
        Arbitrary<Map<String, Object>> held = Combinators.combine(row, holders).as((r, h) -> {
            Map<String, Object> out = new TreeMap<>(r);
            out.put("members", h);
            return out;
        });
        Arbitrary<Object> rows = held.list().ofMaxSize(3).map(l -> l);
        Arbitrary<Object> facts = Arbitraries.of(
                Map.of("app", Map.of()), Map.of("app", Map.of("kotlin", "2.4.10")), Map.of("app", "text"), "none");
        return Combinators.combine(rows, rows, rows, facts)
                .as((a, p, t, f) -> Map.of("artifact", a, "plugin", p, "tool", t, "members", f));
    }

    @SuppressWarnings("unchecked")
    private static Map<String, Object> json(Map<String, Object> section) {
        return (Map<String, Object>) Objects.requireNonNull(MiniJson.parse(MiniJson.write(section)));
    }
}
