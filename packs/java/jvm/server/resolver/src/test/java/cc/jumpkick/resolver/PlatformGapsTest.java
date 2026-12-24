// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.lock.Lockfile;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;

/** What a build on each platform needs and the lock has no row for, over graphs given as edges. */
class PlatformGapsTest {

    /** Nothing depends on it: the project itself asked, so no module is named, and it is a gap all the same. */
    @Test
    void a_missing_module_nothing_depends_on_is_needed_by_no_module() {
        assertThat(gaps(Map.of("native@1", List.of()), Set.of())).containsExactly(gap(List.of()));
        assertThat(gaps(Map.of("native@1", List.of()), Set.of("native"))).containsExactly(gap(List.of()));
    }

    @Test
    void a_missing_module_the_project_and_another_module_ask_for_names_the_module() {
        Map<String, List<String>> graph = Map.of("app@1", List.of("native@1"), "native@1", List.of());

        assertThat(gaps(graph, Set.of("app"))).containsExactly(gap(List.of("app")));
        assertThat(gaps(graph, Set.of("app", "native"))).containsExactly(gap(List.of("app")));
    }

    private static Lockfile.Unpublished gap(List<String> neededBy) {
        return new Lockfile.Unpublished("native", "1", List.of("linux-arm64"), neededBy);
    }

    /** The gaps of {@code graph} without {@code native@1}, which linux-arm64 alone takes, on two platforms. */
    private static Iterable<Lockfile.Unpublished> gaps(Map<String, List<String>> graph, Set<String> declared) {
        Map<String, Resolution.ResolvedModule> modules = new LinkedHashMap<>();
        graph.forEach((key, deps) -> modules.put(
                key,
                new Resolution.ResolvedModule(key.substring(0, key.indexOf('@')), "1", deps, Map.of(), List.of())));
        return new PlatformGaps(modules, declared, m -> m.equals("native") ? List.of("linux-arm64") : null)
                .on(List.of("linux-amd64", "linux-arm64"), Set.of("native@1"))
                .values();
    }
}
