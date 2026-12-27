// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.Workspace.WorkspaceDependency;
import java.util.EnumSet;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * Which of a member's two processor tables a compile's processor path is read from. The main sources
 * and the fixtures read {@code [java.processor-dependencies]} alone. The tests read {@code
 * [java.test-processor-dependencies]} beside it, or alone under that table's {@code inherit = false},
 * as Maven's {@code testCompile} reads its own {@code annotationProcessorPaths}.
 */
final class ProcessorTables {

    private ProcessorTables() {}

    /** The tables the main compile's path ({@code tests}: the test compile's) is read from. */
    static Set<Scope> of(JkBuild b, boolean tests) {
        if (!tests) return EnumSet.of(Scope.PROCESSOR);
        return b.dependencies().testProcessorsInherit()
                ? ClasspathResolver.PROCESSOR_PATH
                : EnumSet.of(Scope.TEST_PROCESSOR);
    }

    /** Whether those tables name a processor. */
    static boolean any(JkBuild b, boolean tests) {
        return of(b, tests).stream()
                .anyMatch(scope -> !b.dependencies().of(scope).isEmpty());
    }

    /** One entry of a processor path as declared: a workspace member by its id, or a package. */
    record Entry(@Nullable String member, Resolutions.@Nullable Pkg pkg) {}

    /**
     * What a compile runs as processors in the order the tables name it, as Maven and Gradle do and as
     * javac runs them: {@code siblings} (ids of workspace members, by name) and {@code packages}
     * alike, then the packages the tables do not name themselves. {@code catalog} is the workspace's
     * version catalog, whose coordinates the tables name as they do a member.
     */
    static List<Entry> order(
            JkBuild b,
            boolean tests,
            Map<String, String> siblings,
            Map<String, WorkspaceDependency> catalog,
            List<Resolutions.Pkg> packages) {
        Set<Entry> out = new LinkedHashSet<>();
        for (Scope scope : of(b, tests)) {
            for (Dependency d : b.dependencies().of(scope)) {
                String module = d.module();
                if (d.isWorkspace()) {
                    String name = d.workspaceName() != null ? d.workspaceName() : d.library();
                    String sibling = siblings.get(name);
                    if (sibling != null) out.add(new Entry(sibling, null));
                    WorkspaceDependency shared = catalog.get(name);
                    if (sibling != null || shared == null) continue;
                    module = shared.module();
                }
                String id = "maven:" + module;
                for (Resolutions.Pkg p : packages) {
                    if (p.id().equals(id) || p.id().startsWith(id + ":")) out.add(new Entry(null, p));
                }
            }
        }
        for (String id : siblings.values()) out.add(new Entry(id, null));
        for (Resolutions.Pkg p : packages) out.add(new Entry(null, p));
        return List.copyOf(out);
    }

    /**
     * Whether the compile's processors are what its tables say, rather than what its class path holds:
     * they name one, or the tests' table says it is all the tests run.
     */
    static boolean declared(JkBuild b, boolean tests) {
        return any(b, tests) || tests && !b.dependencies().testProcessorsInherit();
    }
}
