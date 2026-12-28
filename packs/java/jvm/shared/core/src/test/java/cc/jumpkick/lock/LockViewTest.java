// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.model.Scope;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import org.junit.jupiter.api.Test;

class LockViewTest {

    private static final String LIB = "com.foo:lib:jar:";

    private static Lockfile.Artifact row(String version, Scope... scopes) {
        return row(LIB, version, List.of(), scopes);
    }

    private static Lockfile.Artifact row(String name, String version, List<String> deps, Scope... scopes) {
        return new Lockfile.Artifact(name, version, "central+", "sha256:aa", null, List.of(scopes), deps);
    }

    /** Every pair of class paths that may hold a package at two versions, in both orders of the lock. */
    @Test
    void a_class_path_has_its_own_version_whatever_the_order_of_the_rows() {
        for (Scope main : LockView.MAIN) {
            for (Scope test : List.of(Scope.TEST, Scope.TEST_DEV)) {
                for (Scope processor : LockView.PROCESSOR) {
                    List<Lockfile.Artifact> rows = List.of(row("1", main), row("2", test), row("3", processor));
                    for (List<Lockfile.Artifact> order : List.of(rows, rows.reversed())) {
                        Lockfile lock = new Lockfile(order);
                        assertThat(version(lock, LockView.MAIN)).isEqualTo("1");
                        assertThat(version(lock, LockView.TEST)).isEqualTo("1");
                        assertThat(version(lock, Set.of(test))).isEqualTo("2");
                        assertThat(version(lock, LockView.PROCESSOR)).isEqualTo("3");
                    }
                }
            }
        }
    }

    @Test
    void a_package_only_the_processors_have_is_on_no_other_class_path() {
        LockView view = new Lockfile(List.of(row("3", Scope.PROCESSOR, Scope.TEST_PROCESSOR))).on(LockView.TEST);

        assertThat(view.rows()).isEmpty();
        assertThat(view.row("com.foo:lib")).isNull();
        assertThat(view.versions()).isEmpty();
        assertThat(view.modules()).isEmpty();
    }

    @Test
    void a_row_is_found_by_its_key_and_by_its_group_and_artifact() {
        Lockfile.Artifact linux = row("com.foo:lib:jar:linux", "1", List.of(), Scope.MAIN);
        Lockfile.Artifact plain = row("1", Scope.MAIN);
        LockView view = new Lockfile(List.of(linux, plain)).on(LockView.MAIN);

        assertThat(view.row(LIB)).isSameAs(plain);
        assertThat(view.row("com.foo:lib")).isSameAs(plain);
        assertThat(view.row("com.foo:lib:jar:linux")).isSameAs(linux);
        assertThat(view.row(null)).isNull();
        assertThat(view.versions()).isEqualTo(Map.of(LIB, "1", "com.foo:lib:jar:linux", "1"));
    }

    /** Several members' rows are no class path: the member is named first, and its rows are then plain. */
    @Test
    void a_lock_of_several_members_is_asked_for_one_of_them() {
        Lockfile lock = new Lockfile(List.of(
                row("1", Scope.MAIN), row("2", Scope.MAIN).withMembers(List.of("lib")), row("3", Scope.PROCESSOR)));

        assertThatThrownBy(() -> lock.on(LockView.MAIN))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("lib")
                .hasMessageContaining("name the member");
        assertThat(version(lock.forMember("lib"), LockView.MAIN)).isEqualTo("2");
        assertThat(version(lock.forMember("app"), LockView.MAIN)).isEqualTo("1");
        assertThat(version(lock.forMember("lib"), LockView.PROCESSOR)).isEqualTo("3");
    }

    @Test
    void what_the_roots_reach_follows_the_edges_of_the_class_paths_own_rows() {
        LockView view = new Lockfile(List.of(
                        row("a:root:jar:", "1", List.of("a:mid:jar:@2", "a:other:jar:@1"), Scope.MAIN),
                        row("a:mid:jar:", "2", List.of("a:leaf:jar:@3"), Scope.MAIN),
                        row("a:mid:jar:", "9", List.of("a:tool:jar:@1"), Scope.PROCESSOR),
                        row("a:tool:jar:", "1", List.of(), Scope.PROCESSOR),
                        row("a:leaf:jar:", "3", List.of(), Scope.MAIN),
                        row("a:other:jar:", "1", List.of(), Scope.MAIN),
                        row("z:unrelated:jar:", "1", List.of(), Scope.MAIN)))
                .on(LockView.MAIN);

        assertThat(view.reachable(List.of("a:root")))
                .extracting(Lockfile.Artifact::name)
                .containsExactly("a:root:jar:", "a:mid:jar:", "a:other:jar:", "a:leaf:jar:");
        assertThat(view.reachable(List.of("a:root"), Set.of("a:mid:jar:")))
                .extracting(Lockfile.Artifact::name)
                .containsExactly("a:root:jar:", "a:other:jar:");
    }

    @Test
    void an_edge_names_its_package_without_the_version() {
        assertThat(LockView.module("g:a:jar:@1.2.3")).isEqualTo("g:a:jar:");
        assertThat(LockView.module("g:a@1.2.3")).isEqualTo("g:a");
        assertThat(LockView.module("g:a:jar:")).isEqualTo("g:a:jar:");
    }

    private static String version(Lockfile lock, Set<Scope> classPath) {
        return Objects.requireNonNull(lock.on(classPath).row("com.foo:lib")).version();
    }
}
