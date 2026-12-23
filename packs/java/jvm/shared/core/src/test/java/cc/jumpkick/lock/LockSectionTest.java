// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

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
                                    Coordinate.parse("org.example:extra:1.0"),
                                    Coordinate.parse("org.example:cli:1.0"))),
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
            new Lockfile.VariantJdk(17, 11, 20));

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
                "members":{"app":{"kotlin":"2.4.10","native":{"checksum":"sha256:B","metadata-repository":"0.3.33"},
                "scala":"3.7.1","variants":{"jdk":17,"jdk-highest":20,"jdk-lowest":11}},"lib":{}},
                "plugin":[{"checksum":"sha256:A","closure":["com.example:lib:1.0 sha256:B"],"members":["app"],
                "name":"cc.jumpkick:asyncapi","source":"central+https://repo.maven.apache.org/maven2/","version":"1.0"}],
                "tool":[{"checksum":"sha256:A","members":["app"],"name":"org.example:tool","version":"1.0"}]}
                """.replace("\n", "").replace("sha256:A", "sha256:" + A).replace("sha256:B", "sha256:" + B);
        assertThat(MiniJson.write(LockSection.of(Map.of("app", FULL.withTools(List.of(TOOL)), "lib", Lockfile.EMPTY))))
                .isEqualTo(want);
    }

    @Test
    void a_member_with_nothing_to_lock_is_still_a_locked_member() {
        assertThat(LockSection.of(Map.of("app", Lockfile.EMPTY))).isEqualTo(Map.of("members", Map.of("app", Map.of())));
        assertThat(read(Map.of("app", Lockfile.EMPTY))).containsExactly(Map.entry("app", Lockfile.EMPTY));
        assertThat(LockSection.members(Map.of())).isEmpty();
    }

    /** One row for the members that resolve an artifact alike, whatever scopes each takes it in. */
    @Test
    void members_that_resolve_an_artifact_alike_share_its_row() {
        Lockfile main = new Lockfile(List.of(WIDGET.withScopes(List.of(Scope.MAIN))));
        Lockfile test = new Lockfile(List.of(WIDGET.withScopes(List.of(Scope.TEST))));
        Map<String, Object> section = LockSection.of(Map.of("app", main, "lib", test));

        assertThat(rows(section, "artifact")).singleElement().satisfies(row -> assertThat(row.get("members"))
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
                                FULL.variants())),
                Arguments.of(
                        "scala compiler",
                        new Lockfile(
                                FULL.kotlin(),
                                null,
                                FULL.artifacts(),
                                FULL.plugins(),
                                FULL.tools(),
                                FULL.nativeMetadata(),
                                FULL.variants())),
                Arguments.of(
                        "native metadata",
                        new Lockfile(
                                FULL.kotlin(),
                                FULL.scala(),
                                FULL.artifacts(),
                                FULL.plugins(),
                                FULL.tools(),
                                new Lockfile.NativeMetadata("0.3.33", "sha256:" + A),
                                FULL.variants())),
                Arguments.of(
                        "variants' JDK",
                        new Lockfile(
                                FULL.kotlin(),
                                FULL.scala(),
                                FULL.artifacts(),
                                FULL.plugins(),
                                FULL.tools(),
                                FULL.nativeMetadata(),
                                new Lockfile.VariantJdk(17, 11, 21))));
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

    /** The guard's pins are the pack host's to read; no member's lock holds them. */
    @Test
    void the_guards_pins_beside_the_members_are_left_alone() {
        Map<String, Object> section = new TreeMap<>(LockSection.of(Map.of("app", FULL)));
        section.put("guards", List.of(Map.of("pack", "a:b")));
        assertThat(LockSection.members(section)).isEqualTo(read(Map.of("app", FULL)));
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
        return Objects.requireNonNull(LockSection.members(section).get(""))
                .artifacts()
                .getFirst();
    }

    private static Lockfile with(
            Lockfile of, List<Lockfile.Artifact> artifacts, List<Lockfile.PluginEntry> plugins, List<ToolEntry> tools) {
        return new Lockfile(of.kotlin(), of.scala(), artifacts, plugins, tools, of.nativeMetadata(), of.variants());
    }
}
