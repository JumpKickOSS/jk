// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.ArrayList;
import java.util.EnumMap;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;

/** The rules of {@link MemberPaths}, one shape each; the pack host's model test has the generated ones. */
class MemberPathsTest {

    private static final Set<Scope> COMPILE = Set.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED);
    private static final Set<Scope> RUNTIME = Set.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME);

    private final Map<String, Map<Scope, List<MemberPaths.Edge<String>>>> workspace = new HashMap<>();

    @Test
    void what_one_path_excludes_and_another_does_not_is_on_the_class_path() {
        pack("core", Scope.MAIN, "x:text");
        pack("core", Scope.MAIN, "x:log");
        member("alpha", Scope.MAIN, "core", "x:text", "x:log");
        member("beta", Scope.MAIN, "core", "y:text", "x:log");
        member("app", Scope.MAIN, "alpha");
        member("app", Scope.MAIN, "beta");

        MemberPaths.Reached<String> reached = reach(RUNTIME);

        assertThat(reached.members()).containsExactly("alpha", "beta", "core");
        assertThat(reached.packages()).containsOnlyKeys(key("x:text"));
    }

    @Test
    void a_member_is_excluded_as_a_package_is() {
        pack("core", Scope.MAIN, "x:text");
        member("alpha", Scope.MAIN, "core");
        member("app", Scope.MAIN, "alpha", "g:core");

        assertThat(reach(RUNTIME).members()).containsExactly("alpha");
        assertThat(reach(RUNTIME).packages()).isEmpty();
    }

    @Test
    void an_optional_entry_is_its_declarers_own() {
        edge(
                "lib",
                Scope.MAIN,
                "core",
                "g:core",
                new Dependency("g:core", VersionSelector.parse("1.0")).withOptional(true));
        member("app", Scope.MAIN, "lib");

        assertThat(reach(RUNTIME).members()).containsExactly("lib");
        assertThat(MemberPaths.reach("lib", RUNTIME, this::of).members()).containsExactly("core");
    }

    @Test
    void what_the_member_declares_provided_is_off_what_runs_with_what_it_alone_brings() {
        member("spec", Scope.MAIN, "deep");
        pack("spec", Scope.MAIN, "x:text");
        member("lib", Scope.MAIN, "spec");
        pack("lib", Scope.MAIN, "x:log");
        member("app", Scope.MAIN, "lib");
        member("app", Scope.PROVIDED, "spec");
        pack("app", Scope.PROVIDED, "x:log");

        assertThat(reach(RUNTIME).members()).containsExactly("lib");
        assertThat(reach(RUNTIME).packages()).isEmpty();
        assertThat(reach(COMPILE).members()).containsExactlyInAnyOrder("lib", "spec", "deep");
        assertThat(reach(COMPILE).packages()).containsOnlyKeys(key("x:text"), key("x:log"));
    }

    /** Two edges a layer that exclude different things: the paths double with every layer. */
    @Test
    void a_workspace_with_more_paths_than_can_be_walked_is_answered() {
        for (int i = 0; i < 40; i++) {
            for (String side : List.of("a", "b")) {
                for (String next : List.of("a", "b")) {
                    member(side + i, Scope.MAIN, next + (i + 1), "x:" + side + i, "x:never");
                }
            }
        }
        for (String side : List.of("a", "b")) {
            member("app", Scope.MAIN, side + "0", "x:never");
            pack(side + "40", Scope.MAIN, "x:text");
            pack(side + "40", Scope.MAIN, "x:never");
            pack(side + "40", Scope.MAIN, "x:a7");
        }

        MemberPaths.Reached<String> reached = reach(RUNTIME);

        assertThat(reached.members()).hasSize(82);
        assertThat(reached.packages()).containsOnlyKeys(key("x:text"), key("x:a7"));
    }

    private MemberPaths.Reached<String> reach(Set<Scope> scopes) {
        return MemberPaths.reach("app", scopes, this::of);
    }

    private static String key(String module) {
        return new Dependency(module, VersionSelector.parse("1.0")).packageKey();
    }

    private void member(String from, Scope scope, String to, String... exclude) {
        edge(
                from,
                scope,
                to,
                "g:" + to,
                new Dependency("g:" + to, VersionSelector.parse("1.0")).withExclusions(List.of(exclude)));
    }

    private void pack(String from, Scope scope, String module) {
        edge(from, scope, null, module, new Dependency(module, VersionSelector.parse("1.0")));
    }

    private void edge(String from, Scope scope, @Nullable String to, String module, Dependency declared) {
        workspace
                .computeIfAbsent(from, k -> new EnumMap<>(Scope.class))
                .computeIfAbsent(scope, k -> new ArrayList<>())
                .add(new MemberPaths.Edge<>(to, module, declared));
    }

    private List<MemberPaths.Edge<String>> of(String member, Scope scope) {
        return workspace.getOrDefault(member, Map.of()).getOrDefault(scope, List.of());
    }

    /** Maven's war plugin: an optional entry is in no war, though a library in it asks for it. */
    @Test
    void a_class_path_without_the_optional_entries_has_none_of_them_whatever_brings_them() {
        pack("lib", Scope.MAIN, "x:log");
        pack("lib", Scope.MAIN, "x:text");
        member("app", Scope.MAIN, "lib");
        edge("app", Scope.MAIN, null, "x:log", optional("x:log"));
        edge("app", Scope.MAIN, "tool", "g:tool", optional("g:tool"));

        MemberPaths.Reached<String> reached =
                MemberPaths.reach("app", new MemberPaths.Shape(RUNTIME, Set.of()), this::of);

        assertThat(reached.members()).containsExactly("lib");
        assertThat(reached.packages()).containsOnlyKeys(key("x:text"));
        assertThat(reach(RUNTIME).members()).containsExactlyInAnyOrder("lib", "tool");
        assertThat(reach(RUNTIME).packages()).containsOnlyKeys(key("x:log"), key("x:text"));
    }

    private static Dependency optional(String module) {
        return new Dependency(module, VersionSelector.parse("1.0")).withOptional(true);
    }
}
