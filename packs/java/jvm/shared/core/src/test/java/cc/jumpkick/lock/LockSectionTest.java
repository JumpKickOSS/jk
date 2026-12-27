// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Scope;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.TreeMap;
import java.util.function.Consumer;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.Arguments;
import org.junit.jupiter.params.provider.MethodSource;

/** The lock's Java section as data: exact for each member, one text for one meaning, strict to read. */
class LockSectionTest {

    private static final String CENTRAL = "central+https://repo.maven.apache.org/maven2/";
    private static final String A = "a".repeat(64);
    private static final String B = "b".repeat(64);

    private static final Lockfile.Artifact WIDGET = new Lockfile.Artifact(
                    "com.example:widget:jar:",
                    "1.2.3",
                    CENTRAL,
                    "sha256:" + A,
                    null,
                    List.of(Scope.MAIN, Scope.TEST),
                    List.of("com.example:base:jar:@1.0", "com.example:other:jar:@2.0"),
                    "com.example:bom:3.0",
                    List.of("com.example:gone by com.example:widget"))
            .withLicenses(List.of("Apache-2.0"))
            .withAddedBy(List.of("com.example:base when com.example:other"))
            .withPlatforms(List.of("darwin-arm64"));

    private static final Lockfile.PluginEntry PLUGIN = new Lockfile.PluginEntry(
            "cc.jumpkick:asyncapi", "1.0", "sha256:" + A, CENTRAL, List.of("com.example:lib:1.0 sha256:" + B));

    private static final ToolEntry TOOL = ToolEntry.single(Coordinate.parse("org.example:tool:1.0"), A);

    private static final Lockfile.Unpublished LACKED = new Lockfile.Unpublished(
            "com.example:ssl:jar:osx-aarch_64", "1.0", List.of("darwin-arm64"), List.of("com.example:widget:jar:"));

    /** A lock with every kind of row and fact. */
    private static final Lockfile FULL = new Lockfile(
            "2.4.10",
            "3.7.1",
            List.of(WIDGET),
            List.of(PLUGIN),
            List.of(
                    TOOL,
                    ToolEntry.atUrl("https://example.com/tool.zip", B),
                    ToolEntry.closureOf(
                            Coordinate.parse("org.example:cli:1.0"),
                            List.of(Coordinate.parse("org.example:extra:1.0")),
                            "org.example:bom:1.0",
                            List.of(
                                    ClosureJar.parse("org.example:extra:1.0"),
                                    ClosureJar.parse("org.example:native:1.0:linux for linux-amd64,linux-arm64"),
                                    ClosureJar.parse("org.example:cli:1.0"))),
                    new ToolEntry(
                            "org.example:native.bin",
                            "1.0",
                            "exe",
                            null,
                            null,
                            Map.of("linux-x86_64", A, "osx.aarch_64", B)),
                    ToolEntry.resolved(
                            "asyncapi/runtime",
                            null,
                            "cc.jumpkick:asyncapi@1.0",
                            B,
                            Map.of(Coordinate.parse("org.example:run:1.0"), A))),
            new Lockfile.NativeMetadata("0.3.33", "sha256:" + B),
            new Lockfile.VariantJdk(17, 11, 20),
            List.of("darwin-arm64", "linux-amd64"),
            List.of(LACKED));

    @Test
    void every_fact_of_a_member_reads_back() {
        Lockfile read = Objects.requireNonNull(read(Map.of("app", FULL)).get("app"));
        assertThat(read.artifacts()).containsExactly(WIDGET);
        assertThat(read.plugins()).containsExactly(PLUGIN);
        assertThat(read.tools()).containsExactlyInAnyOrderElementsOf(FULL.tools());
        assertThat(read.kotlin()).isEqualTo("2.4.10");
        assertThat(read.scala()).isEqualTo("3.7.1");
        assertThat(read.nativeMetadata()).isEqualTo(FULL.nativeMetadata());
        assertThat(read.variants()).isEqualTo(FULL.variants());
        assertThat(read.platforms()).isEqualTo(FULL.platforms());
        assertThat(read.unpublished()).containsExactly(LACKED);
        assertThat(read).isEqualTo(LockSection.canonical(FULL));
    }

    /**
     * The layout, written out: jk-lock.toml holds it in every project. A change of it moves
     * release.Form and release.ReadsSince (docs/design/project-form.md, "What moves the form").
     */
    @Test
    void the_layout_is_the_one_projects_hold() {
        String want = """
                {"artifact":[{"added-by":["com.example:base when com.example:other"],"checksum":"sha256:A",
                "deps":["com.example:base:jar:@1.0","com.example:other:jar:@2.0"],
                "excluded-by":["com.example:gone by com.example:widget"],"licenses":["Apache-2.0"],
                "members":{"app":["main","test"]},"name":"com.example:widget:jar:","pinned-by":"com.example:bom:3.0",
                "platforms":["darwin-arm64"],"source":"central+https://repo.maven.apache.org/maven2/","version":"1.2.3"}],
                "members":{"app":{"digest":"sha256:e44594f364ebd4b536b2a394cb72bc951827b2aeeadf0cef557f6a51f629ed5f","kotlin":"2.4.10","native":{"checksum":"sha256:B","metadata-repository":"0.3.33"},
                "scala":"3.7.1","variants":{"jdk":17,"jdk-highest":20,"jdk-lowest":11}},"lib":{"digest":"sha256:c17f1d0037bc414c89fa99824a46cf547d2ec9280326113f69ffb9cc70dd9c76","platforms":[]}},
                "platforms":["darwin-arm64","linux-amd64"],
                "plugin":[{"checksum":"sha256:A","closure":["com.example:lib:1.0 sha256:B"],"members":["app"],
                "name":"cc.jumpkick:asyncapi","source":"central+https://repo.maven.apache.org/maven2/","version":"1.0"}],
                "tool":[{"checksum":"sha256:A","members":["app"],"name":"org.example:tool","version":"1.0"}],
                "unpublished":[{"members":["app"],"name":"com.example:ssl:jar:osx-aarch_64","needed-by":["com.example:widget:jar:"],
                "platforms":["darwin-arm64"],"version":"1.0"}]}
                """.replace("\n", "").replace("sha256:A", "sha256:" + A).replace("sha256:B", "sha256:" + B);
        assertThat(MiniJson.write(LockSection.of(Map.of("app", FULL.withTools(List.of(TOOL)), "lib", Lockfile.EMPTY))))
                .isEqualTo(want);
    }

    @Test
    void a_member_with_nothing_to_lock_is_still_a_locked_member() {
        assertThat(LockSection.of(Map.of("app", Lockfile.EMPTY)))
                .isEqualTo(Map.of(
                        "platforms",
                        List.of(),
                        "members",
                        Map.of("app", Map.of("digest", "sha256:" + Hashing.sha256Hex("{\"platforms\":[]}")))));
        assertThat(read(Map.of("app", Lockfile.EMPTY))).containsExactly(Map.entry("app", Lockfile.EMPTY));
        assertThat(LockSection.members(Map.of())).isEmpty();
    }

    /**
     * The section says once which platforms it was made for, all of its members'; a member made for
     * fewer says its own.
     */
    @Test
    void platforms_are_written_once_and_a_narrower_members_beside_it() {
        Lockfile all = new Lockfile(List.of(WIDGET)).withPlatforms(List.of("linux-amd64", "darwin-arm64"), List.of());
        Lockfile one = all.withPlatforms(List.of("linux-amd64"), List.of());
        Map<String, Lockfile> members = new TreeMap<>(Map.of("a", all, "b", one, "c", all));

        Map<String, Object> section = LockSection.of(members);

        assertThat(section.get("platforms")).isEqualTo(List.of("darwin-arm64", "linux-amd64"));
        assertThat(table(section, "a")).doesNotContainKey("platforms");
        assertThat(table(section, "b").get("platforms")).isEqualTo(List.of("linux-amd64"));
        assertThat(read(members)).isEqualTo(members);
    }

    /**
     * What git merges without a conflict from two branches of one lock: each side's lines are whole,
     * and the member both touched by halves is refused.
     */
    @Test
    void a_clean_merge_of_two_platform_lists_or_gaps_is_refused() {
        List<String> two = List.of("darwin-arm64", "linux-amd64");
        List<String> three = List.of("darwin-arm64", "linux-amd64", "windows-amd64");
        Lockfile plain = new Lockfile(List.of(WIDGET));
        // One branch adds windows-amd64 for the members it knows, the other adds lib for two platforms.
        Map<String, Object> wider =
                parse(MiniJson.write(LockSection.of(Map.of("app", plain.withPlatforms(three, List.of())))));
        Map<String, Object> joined = LockSection.of(
                Map.of("app", plain.withPlatforms(two, List.of()), "lib", plain.withPlatforms(two, List.of())));
        members(wider).put("lib", table(joined, "lib"));
        rows(wider, "artifact")
                .getFirst()
                .put("members", rows(joined, "artifact").getFirst().get("members"));
        assertRefused(wider, "the rows of lib are not the ones jk wrote");

        // One branch records a gap of a parent's, the other takes the parent away.
        Map<String, Object> gap =
                parse(MiniJson.write(LockSection.of(Map.of("app", plain.withPlatforms(two, List.of(LACKED))))));
        Map<String, Object> without = LockSection.of(Map.of("app", Lockfile.EMPTY.withPlatforms(two, List.of())));
        for (Object table : List.of(table(gap, "app"), table(without, "app"))) {
            Map<String, Object> merged = new TreeMap<>(gap);
            merged.remove("artifact");
            merged.put("members", Map.of("app", table));
            assertRefused(merged, "the rows of app are not the ones jk wrote");
        }
    }

    /** One row for the members that resolve an artifact alike, whatever scopes each takes it in. */
    @Test
    void members_that_resolve_an_artifact_alike_share_its_row() {
        Lockfile main = new Lockfile(List.of(WIDGET.withScopes(List.of(Scope.MAIN))));
        Lockfile test = new Lockfile(List.of(WIDGET.withScopes(List.of(Scope.TEST))));
        Map<String, Object> section = LockSection.of(Map.of("app", main, "lib", test));

        assertThat(rows(section, "artifact"))
                .singleElement()
                .satisfies(row -> assertThat(row.get("members"))
                        .isEqualTo(Map.of("app", List.of("main"), "lib", List.of("test"))));
        assertThat(LockSection.members(section)).containsExactly(Map.entry("app", main), Map.entry("lib", test));
    }

    /** Two members on two versions, or with one edge pruned in one of them, each keep their own. */
    @Test
    void members_that_resolve_a_module_differently_stay_exact() {
        Lockfile newer = new Lockfile(List.of(change(r -> r.put("version", "1.3.0"))));
        Lockfile pruned = new Lockfile(List.of(change(r -> r.put("deps", List.of("com.example:base:jar:@1.0")))));
        Lockfile plain = new Lockfile(List.of(WIDGET));
        Map<String, Lockfile> members = new TreeMap<>(Map.of("a", plain, "b", newer, "c", pruned, "d", plain));

        Map<String, Object> section = LockSection.of(members);

        assertThat(rows(section, "artifact")).hasSize(3);
        assertThat(read(members)).isEqualTo(members);
    }

    /** What a solve met first, or a merge put first, says nothing: one meaning has one text. */
    @Test
    void the_order_of_rows_edges_and_members_changes_nothing() {
        Lockfile.Artifact shuffled = new Lockfile.Artifact(
                        WIDGET.name(),
                        WIDGET.version(),
                        WIDGET.source(),
                        WIDGET.checksum(),
                        null,
                        List.of(Scope.TEST, Scope.MAIN),
                        List.of("com.example:other:jar:@2.0", "com.example:base:jar:@1.0"),
                        WIDGET.pinnedBy(),
                        WIDGET.excludedBy())
                .withLicenses(WIDGET.licenses())
                .withAddedBy(WIDGET.addedBy())
                .withPlatforms(WIDGET.platforms());
        Lockfile.Artifact base =
                new Lockfile.Artifact("com.example:base:jar:", "1.0", CENTRAL, "sha256:" + B, null, List.of());
        List<ToolEntry> tools = new ArrayList<>(FULL.tools());
        Collections.reverse(tools);
        Lockfile one = with(FULL, List.of(base, WIDGET), FULL.plugins(), FULL.tools());
        Lockfile other = with(FULL, List.of(shuffled, base), FULL.plugins(), tools);

        assertThat(digest(other)).isEqualTo(digest(one));
        assertThat(LockSection.canonical(other)).isEqualTo(LockSection.canonical(one));

        Map<String, Lockfile> forwards = new LinkedHashMap<>();
        forwards.put("a", one);
        forwards.put("b", FULL);
        Map<String, Lockfile> backwards = new LinkedHashMap<>();
        backwards.put("b", FULL);
        backwards.put("a", other);
        assertThat(MiniJson.write(LockSection.of(backwards))).isEqualTo(MiniJson.write(LockSection.of(forwards)));

        Map<String, Object> merged = new TreeMap<>(LockSection.of(forwards));
        merged.replaceAll((k, v) -> {
            if (!(v instanceof List<?> rows)) return v;
            List<Object> reversed = new ArrayList<>(rows);
            Collections.reverse(reversed);
            return reversed;
        });
        assertThat(LockSection.members(merged)).isEqualTo(LockSection.members(LockSection.of(forwards)));
    }

    /** Anything a build may depend on is in the digest a key is made from. */
    @ParameterizedTest(name = "{0}")
    @MethodSource
    void a_changed_fact_changes_the_digest(String what, Lockfile changed) {
        assertThat(digest(changed)).isNotEqualTo(digest(FULL));
        assertThat(LockSection.canonical(changed)).isNotEqualTo(LockSection.canonical(FULL));
    }

    static Stream<Arguments> a_changed_fact_changes_the_digest() {
        return Stream.of(
                row("version", r -> r.put("version", "1.2.4")),
                row("digest", r -> r.put("checksum", "sha256:" + B)),
                row("no digest", r -> r.remove("checksum")),
                row("repository", r -> r.put("source", "google+https://maven.google.com/")),
                row("classifier", r -> r.put("name", "com.example:widget:jar:linux-x86_64")),
                row("type", r -> r.put("name", "com.example:widget:aar:")),
                row("file", r -> r.put("path", "widget.aar")),
                row("edge", r -> r.put("deps", List.of("com.example:base:jar:@1.0"))),
                row("exclusion", r -> r.remove("excluded-by")),
                row("what pinned it", r -> r.remove("pinned-by")),
                row("what added it", r -> r.remove("added-by")),
                row("licences", r -> r.put("licenses", List.of("MIT"))),
                row("platforms", r -> r.remove("platforms")),
                row("scope", r -> r.put("members", Map.of("", List.of("main")))),
                Arguments.of("a row gone", with(FULL, List.of(), FULL.plugins(), FULL.tools())),
                plugin(
                        "plugin version",
                        new Lockfile.PluginEntry(
                                "cc.jumpkick:asyncapi", "1.1", "sha256:" + A, CENTRAL, PLUGIN.closure())),
                plugin(
                        "plugin digest",
                        new Lockfile.PluginEntry(
                                "cc.jumpkick:asyncapi", "1.0", "sha256:" + B, CENTRAL, PLUGIN.closure())),
                plugin(
                        "plugin repository",
                        new Lockfile.PluginEntry("cc.jumpkick:asyncapi", "1.0", "sha256:" + A, null, PLUGIN.closure())),
                plugin(
                        "plugin closure",
                        new Lockfile.PluginEntry("cc.jumpkick:asyncapi", "1.0", "sha256:" + A, CENTRAL, List.of())),
                Arguments.of("plugin gone", with(FULL, FULL.artifacts(), List.of(), FULL.tools())),
                Arguments.of(
                        "tool digest",
                        with(
                                FULL,
                                FULL.artifacts(),
                                FULL.plugins(),
                                Stream.concat(
                                                Stream.of(
                                                        ToolEntry.single(Coordinate.parse("org.example:tool:1.0"), B)),
                                                FULL.tools().stream().skip(1))
                                        .toList())),
                Arguments.of(
                        "kotlin compiler",
                        new Lockfile(
                                "2.4.0",
                                FULL.scala(),
                                FULL.artifacts(),
                                FULL.plugins(),
                                FULL.tools(),
                                FULL.nativeMetadata(),
                                FULL.variants(),
                                FULL.platforms(),
                                FULL.unpublished())),
                Arguments.of(
                        "scala compiler",
                        new Lockfile(
                                FULL.kotlin(),
                                null,
                                FULL.artifacts(),
                                FULL.plugins(),
                                FULL.tools(),
                                FULL.nativeMetadata(),
                                FULL.variants(),
                                FULL.platforms(),
                                FULL.unpublished())),
                Arguments.of(
                        "native metadata",
                        new Lockfile(
                                FULL.kotlin(),
                                FULL.scala(),
                                FULL.artifacts(),
                                FULL.plugins(),
                                FULL.tools(),
                                new Lockfile.NativeMetadata("0.3.33", "sha256:" + A),
                                FULL.variants(),
                                FULL.platforms(),
                                FULL.unpublished())),
                Arguments.of(
                        "variants' JDK",
                        new Lockfile(
                                FULL.kotlin(),
                                FULL.scala(),
                                FULL.artifacts(),
                                FULL.plugins(),
                                FULL.tools(),
                                FULL.nativeMetadata(),
                                new Lockfile.VariantJdk(17, 11, 21),
                                FULL.platforms(),
                                FULL.unpublished())),
                Arguments.of(
                        "a platform more",
                        FULL.withPlatforms(
                                List.of("darwin-arm64", "linux-amd64", "windows-amd64"), FULL.unpublished())),
                Arguments.of("a gap gone", FULL.withPlatforms(FULL.platforms(), List.of())),
                Arguments.of("a gap on another platform", lacking("1.0", "linux-amd64")),
                Arguments.of("a gap at another version", lacking("1.1", "darwin-arm64")));
    }

    private static Lockfile lacking(String version, String platform) {
        return FULL.withPlatforms(
                FULL.platforms(),
                List.of(new Lockfile.Unpublished(LACKED.name(), version, List.of(platform), LACKED.neededBy())));
    }

    private static Arguments row(String what, Consumer<Map<String, Object>> edit) {
        return Arguments.of(what, with(FULL, List.of(change(edit)), FULL.plugins(), FULL.tools()));
    }

    private static Arguments plugin(String what, Lockfile.PluginEntry entry) {
        return Arguments.of(what, with(FULL, FULL.artifacts(), List.of(entry), FULL.tools()));
    }

    /** A section another jk wrote, or a hand broke, is refused by the place that is wrong. */
    @ParameterizedTest(name = "{1}")
    @MethodSource
    void a_section_that_is_not_one_is_refused(String section, String message) {
        assertThatThrownBy(() -> LockSection.members(parse(section)))
                .isInstanceOf(LockSection.Malformed.class)
                .hasMessageContaining(message);
    }

    static Stream<Arguments> a_section_that_is_not_one_is_refused() {
        String members = "\"members\":{\"app\":{}}";
        String row = "\"name\":\"a:b:jar:\",\"version\":\"1\",\"source\":\"central\"";
        return Stream.of(
                Arguments.of("{" + members + "}", "pack.java does not say which platforms it was made for"),
                Arguments.of("{" + members + ",\"platforms\":\"linux-amd64\"}", "platforms is not"),
                Arguments.of(
                        "{" + members
                                + ",\"unpublished\":[{\"name\":\"a:b:jar:x\",\"version\":\"1\",\"members\":[\"app\"]}]}",
                        "unpublished a:b:jar:x names no platforms"),
                Arguments.of("{\"members\":{\"app\":\"version = 1\\n\"}}", "members.app is not a table"),
                Arguments.of("{\"members\":[]}", "members is not a table"),
                Arguments.of("{\"rows\":[]}", "pack.java has the unknown key rows"),
                Arguments.of("{\"members\":{\"app\":{\"kotlin\":2}}}", "kotlin is not a string"),
                Arguments.of("{\"members\":{\"app\":{\"jdk\":\"25\"}}}", "members.app has the unknown key jdk"),
                Arguments.of("{\"members\":{\"app\":{\"variants\":{}}}}", "variants names no jdk"),
                Arguments.of("{" + members + ",\"artifact\":{}}", "artifact is not a list"),
                Arguments.of("{" + members + ",\"artifact\":[1]}", "artifact is not rows"),
                Arguments.of("{" + members + ",\"artifact\":[{" + row + "}]}", "artifact a:b:jar: names no members"),
                Arguments.of("{" + members + ",\"artifact\":[{" + row + ",\"members\":{}}]}", "names no members"),
                Arguments.of(
                        "{" + members + ",\"artifact\":[{" + row + ",\"members\":{\"app\":[]}}]}",
                        "members.app names no scope"),
                Arguments.of(
                        "{" + members + ",\"artifact\":[{" + row + ",\"members\":{\"lib\":[\"main\"]}}]}",
                        "the member lib, which is not locked"),
                Arguments.of("{" + members + ",\"artifact\":[{" + row + ",\"members\":{\"app\":[\"nope\"]}}]}", "nope"),
                Arguments.of(
                        "{" + members + ",\"artifact\":[{" + row
                                + ",\"deps\":[\"a:b 1\"],\"members\":{\"app\":[\"main\"]}}]}",
                        "no module@version"),
                Arguments.of(
                        "{" + members + ",\"artifact\":[{" + row
                                + ",\"scope\":\"x\",\"members\":{\"app\":[\"main\"]}}]}",
                        "unknown key scope"),
                Arguments.of(
                        "{" + members + ",\"artifact\":[{\"name\":\"a:b:jar:\",\"members\":{\"app\":[\"main\"]}}]}",
                        "artifact a:b:jar: names no version"),
                Arguments.of(
                        "{" + members + ",\"plugin\":[{\"name\":\"a:b\",\"version\":\"1\"}]}",
                        "plugin a:b names no checksum"),
                Arguments.of(
                        "{" + members + ",\"plugin\":[{\"name\":\"a:b\",\"version\":\"1\",\"checksum\":\"sha256:0\"}]}",
                        "plugin a:b names no members"),
                Arguments.of(
                        "{" + members
                                + ",\"tool\":[{\"name\":\"a:b\",\"version\":\"1\",\"checksum\":\"sha256:../x\",\"members\":[\"app\"]}]}",
                        "checksum must be sha256:<hex>"));
    }

    /**
     * The guard's pins are the workspace's: no member's lock holds them. One of them misspelled or
     * short of its digest would be pinned anew to whatever a repository serves, so it is refused.
     */
    @Test
    void the_guards_pins_beside_the_members_are_read_as_strictly() {
        Map<String, Object> pin = Map.of("root", ".", "pack", "g:rules", "version", "1.0", "sha256", A, "source", "x");
        assertThat(LockSection.members(withGuard(pin))).isEqualTo(read(Map.of("app", FULL)));
        for (var bad : Map.of(
                        "sha256", "guards g:rules names no sha256",
                        "version", "guards g:rules names no version",
                        "root", "guards g:rules names no root",
                        "pack", "a row of guards names no pack")
                .entrySet()) {
            Map<String, Object> row = new TreeMap<>(pin);
            row.remove(bad.getKey());
            assertRefused(withGuard(row), bad.getValue());
        }
        Map<String, Object> misspelled = new TreeMap<>(pin);
        misspelled.put("sha265", A);
        assertRefused(withGuard(misspelled), "guards g:rules has the unknown key sha265");
        Map<String, Object> noDigest = new TreeMap<>(pin);
        noDigest.put("sha256", "latest");
        assertRefused(withGuard(noDigest), "guards g:rules's sha256 is no digest");
    }

    private static Map<String, Object> withGuard(Map<String, Object> row) {
        Map<String, Object> section = new TreeMap<>(LockSection.of(Map.of("app", FULL)));
        section.put("guards", List.of(row));
        return section;
    }

    private static void assertRefused(Map<String, Object> section, String message) {
        assertThatThrownBy(() -> LockSection.members(section))
                .isInstanceOf(LockSection.Malformed.class)
                .hasMessageContaining(message);
    }

    /**
     * Rows that all read, but are not the ones a member locked: what a clean merge of two branches'
     * edits, or a hand, leaves. Each such member is named, and no other; {@code held} gives the rows
     * to the verb that writes the section again.
     */
    @ParameterizedTest(name = "{0}")
    @MethodSource
    void a_members_rows_are_the_ones_it_locked(String what, Consumer<Map<String, Object>> edit, List<String> changed) {
        Lockfile plain = new Lockfile(List.of(WIDGET));
        Map<String, Object> section =
                parse(MiniJson.write(LockSection.of(Map.of("app", FULL, "lib", plain, "z", plain))));

        edit.accept(section);

        assertThat(LockSection.held(section).changed()).isEqualTo(changed);
        assertThat(LockSection.held(section).members()).containsOnlyKeys("app", "lib", "z");
        assertRefused(section, "the rows of " + String.join(", ", changed) + " are not the ones jk wrote");
    }

    static Stream<Arguments> a_members_rows_are_the_ones_it_locked() {
        return Stream.of(
                edited(
                        "a shared row moved",
                        List.of("app", "lib", "z"),
                        s -> rows(s, "artifact").getFirst().put("version", "1.2.4")),
                edited(
                        "a member dropped from a row",
                        List.of("lib"),
                        s -> holders(s).remove("lib")),
                edited("a scope changed", List.of("lib"), s -> holders(s).put("lib", List.of("runtime"))),
                edited("a scope dropped", List.of("lib"), s -> holders(s).put("lib", List.of("main"))),
                edited(
                        "a member added to a plugin's row",
                        List.of("z"),
                        s -> rows(s, "plugin").getFirst().put("members", List.of("app", "z"))),
                edited("a tool's row gone", List.of("app"), s -> rows(s, "tool").removeFirst()),
                edited("the platforms narrowed", List.of("app"), s -> s.put("platforms", List.of("linux-amd64"))),
                edited("a gap gone", List.of("app"), s -> s.remove("unpublished")),
                edited("a compiler moved", List.of("app"), s -> table(s, "app").put("kotlin", "2.4.21")),
                edited("a digest of another's", List.of("z"), s -> table(s, "z").put("digest", "sha256:" + A)),
                edited("no digest", List.of("z"), s -> table(s, "z").remove("digest")),
                edited("two versions of one artifact in a scope", List.of("lib"), s -> {
                    Map<String, Object> other =
                            new TreeMap<>(rows(s, "artifact").getFirst());
                    other.put("version", "1.3.0");
                    other.put("members", Map.of("lib", List.of("main")));
                    rows(s, "artifact").add(other);
                }));
    }

    /**
     * What a section written again keeps: everything that reads. A holder whose table a merge dropped
     * is a changed member with its rows, a part that does not read is left out alone, and only its
     * own members are changed by it.
     */
    @ParameterizedTest(name = "{0}")
    @MethodSource
    void what_reads_is_held(
            String what, Consumer<Map<String, Object>> edit, List<String> changed, List<String> rows, String problem) {
        Lockfile plain = new Lockfile(List.of(WIDGET));
        Lockfile other = new Lockfile(List.of(new Lockfile.Artifact(
                "org.example:other:jar:", "2.0", "central", null, null, List.of(Scope.MAIN), List.of(), null)));
        Map<String, Object> section =
                parse(MiniJson.write(LockSection.of(Map.of("app", plain, "lib", plain, "z", other))));
        section.put("guards", new ArrayList<>(List.of(GUARD)));

        edit.accept(section);
        LockSection.Held held = LockSection.held(section);

        assertThat(held.changed()).isEqualTo(changed);
        List<String> kept = new ArrayList<>();
        held.members().forEach((id, lock) -> lock.artifacts().forEach(a -> kept.add(id + " " + a.version())));
        assertThat(kept).isEqualTo(rows);
        if (problem.isEmpty()) assertThat(held.problems()).isEmpty();
        else assertThat(held.problems()).singleElement().asString().contains(problem);
        assertThat(held.guards()).isEqualTo(what.equals("a rule pack's row") ? List.of() : List.of(GUARD));
        assertThat(held.lost()).isFalse();
        assertRefused(section, "");
    }

    private static final Map<String, Object> GUARD =
            Map.of("root", ".", "pack", "g:rules", "version", "1.0", "sha256", A);

    static Stream<Arguments> what_reads_is_held() {
        String v = WIDGET.version();
        List<String> all = List.of("app " + v, "lib " + v, "z 2.0");
        return Stream.of(
                Arguments.of("a table a merge dropped", edit(s -> members(s).remove("lib")), List.of("lib"), all, ""),
                Arguments.of(
                        "a table that does not read",
                        edit(s -> members(s).put("lib", "version = 1")),
                        List.of("lib"),
                        all,
                        "members.lib is not a table"),
                Arguments.of(
                        "tables that are none",
                        edit(s -> s.put("members", 1)),
                        List.of("app", "lib", "z"),
                        all,
                        "members is not a table"),
                Arguments.of(
                        "a row that does not read",
                        edit(s -> rows(s, "artifact")
                                .get(rows(s, "artifact").size() - 1)
                                .put("edges", 1)),
                        List.of("z"),
                        List.of("app " + v, "lib " + v),
                        "has the unknown key edges"),
                Arguments.of(
                        "rows that are none", edit(s -> s.put("plugin", "x")), List.of(), all, "plugin is not a list"),
                Arguments.of("a key that is none", edit(s -> s.put("rows", 1)), List.of(), all, "unknown key rows"),
                Arguments.of(
                        "a rule pack's row",
                        edit(s -> s.put("guards", List.of(Map.of("pack", "g:rules")))),
                        List.of(),
                        all,
                        "guards g:rules names no root"));
    }

    private static Consumer<Map<String, Object>> edit(Consumer<Map<String, Object>> edit) {
        return edit;
    }

    /** Only a section that keeps no member's version has none left to prefer. */
    @Test
    void a_section_of_which_nothing_reads_is_lost() {
        assertThat(LockSection.held(Map.of("members", Map.of("app", "version = 1")))
                        .lost())
                .isTrue();
        assertThat(LockSection.held(Map.of("artifact", "x")).lost()).isTrue();
        assertThat(LockSection.held(Map.of("artifact", "x", "guards", List.of(GUARD)))
                        .lost())
                .as("a rule pack's row is no member's version")
                .isTrue();
        assertThat(LockSection.held(Map.of("artifact", "x", "members", Map.of("app", Map.of("kotlin", "2.4.21"))))
                        .lost())
                .as("Kotlin's version is kept")
                .isFalse();
        assertThat(LockSection.held(Map.of()).lost()).isFalse();
    }

    private static Arguments edited(String what, List<String> changed, Consumer<Map<String, Object>> edit) {
        return Arguments.of(what, edit, changed);
    }

    @SuppressWarnings("unchecked")
    private static Map<String, Object> holders(Map<String, Object> section) {
        return (Map<String, Object>)
                Objects.requireNonNull(rows(section, "artifact").getFirst().get("members"));
    }

    @SuppressWarnings("unchecked")
    private static Map<String, Object> table(Map<String, Object> section, String member) {
        return (Map<String, Object>) Objects.requireNonNull(members(section).get(member));
    }

    @SuppressWarnings("unchecked")
    private static Map<String, Object> members(Map<String, Object> section) {
        return (Map<String, Object>) Objects.requireNonNull(section.get("members"));
    }

    private static String digest(Lockfile lock) {
        return LockSection.digest(LockSection.of(Map.of("app", lock)));
    }

    /** The locks as they read back through the JSON jkd holds the section in. */
    private static Map<String, Lockfile> read(Map<String, Lockfile> members) {
        return LockSection.members(parse(MiniJson.write(LockSection.of(members))));
    }

    @SuppressWarnings("unchecked")
    private static Map<String, Object> parse(String json) {
        return (Map<String, Object>) Objects.requireNonNull(MiniJson.parse(json));
    }

    @SuppressWarnings("unchecked")
    private static List<Map<String, Object>> rows(Map<String, Object> section, String key) {
        return (List<Map<String, Object>>) Objects.requireNonNull(section.get(key));
    }

    /** {@link #WIDGET} with {@code edit} made to its row in the section. */
    private static Lockfile.Artifact change(Consumer<Map<String, Object>> edit) {
        Map<String, Object> section = LockSection.of(Map.of("", new Lockfile(List.of(WIDGET))));
        Map<String, Object> row = new TreeMap<>(rows(section, "artifact").getFirst());
        edit.accept(row);
        section.put("artifact", List.of(row));
        return Objects.requireNonNull(LockSection.held(section).members().get(""))
                .artifacts()
                .getFirst();
    }

    private static Lockfile with(
            Lockfile of, List<Lockfile.Artifact> artifacts, List<Lockfile.PluginEntry> plugins, List<ToolEntry> tools) {
        return new Lockfile(
                of.kotlin(),
                of.scala(),
                artifacts,
                plugins,
                tools,
                of.nativeMetadata(),
                of.variants(),
                of.platforms(),
                of.unpublished());
    }
}
