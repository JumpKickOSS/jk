// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver.pubgrub;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

/**
 * A conflict widens every compact universe, one of a package already decided too, and keeps the newest
 * 48 releases of it: an older one that the package's range allows is gone when the conflict takes the
 * decision back. That solve ends unsatisfiable and says it may be incomplete, and the wide one the
 * resolver then makes finds it.
 */
class PubGrubDecidedUniverseTest {

    /** leaf has 62 releases, newest 80.0; root allows [1, 100); z 1.0 needs leaf [20, 21). */
    private static InMemoryPackageSource graph() {
        InMemoryPackageSource.Builder b = InMemoryPackageSource.builder();
        for (int n = 80; n >= 21; n--) b.version("leaf", n + ".0");
        b.version("leaf", "20.9");
        b.version("leaf", "20.0");
        for (int n = 5; n >= 2; n--) b.version("z", n + ".0");
        b.version("z", "1.0", deps -> deps.require("leaf", VersionSet.between("20.0", true, "21.0", false)));
        return b.build();
    }

    private static final List<Term> ROOTS = List.of(
            Term.positive("leaf", VersionSet.between("1.0", true, "100.0", false)),
            Term.positive("z", VersionSet.lessThan("2.0", false)));

    /** As the resolver solves: once compact, and once wide when that verdict may be the window's. */
    private static Map<String, String> solve(PackageSource source) throws Exception {
        PubGrubSolver compact = new PubGrubSolver(source);
        try {
            return compact.solve("root", "1.0", ROOTS);
        } catch (UnsatisfiableException e) {
            assertThat(compact.maybeIncomplete()).isTrue();
            return new PubGrubSolver(source).withWideUniverses().solve("root", "1.0", ROOTS);
        }
    }

    @Test
    void a_decided_package_widened_by_a_conflict_keeps_the_older_releases_its_range_allows() throws Exception {
        Map<String, String> solution = solve(graph());

        assertThat(solution).containsEntry("leaf", "20.9").containsEntry("z", "1.0");
    }

    @Test
    void the_same_graph_through_a_compact_window_of_four() throws Exception {
        InMemoryPackageSource full = graph();
        PackageSource capped = new PackageSource() {
            @Override
            public List<String> versions(String pkg) throws IOException, InterruptedException {
                List<String> all = full.versions(pkg);
                return all.size() <= 4 ? all : all.subList(0, 4);
            }

            @Override
            public List<String> expandedVersions(String pkg) throws IOException, InterruptedException {
                return full.versions(pkg);
            }

            @Override
            public List<Term> dependencies(String pkg, String version) throws IOException, InterruptedException {
                return full.dependencies(pkg, version);
            }
        };

        Map<String, String> solution = solve(capped);

        assertThat(solution).containsEntry("leaf", "20.9").containsEntry("z", "1.0");
    }
}
