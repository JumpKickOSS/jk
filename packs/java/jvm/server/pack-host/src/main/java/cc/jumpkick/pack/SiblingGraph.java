// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.model.Scope;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Set;

/**
 * How a member's actions reach its siblings' outputs: the sibling edges member/read found, of the
 * scopes the class path asked for is made of, each the sibling action's output.
 */
final class SiblingGraph {

    private final Members members;

    SiblingGraph(Members members) {
        this.members = members;
    }

    static Path norm(Path p) {
        return p.toAbsolutePath().normalize();
    }

    /**
     * The sibling outputs a member's compile, test compile or test run reads: its classes trees
     * ({@code jars} false) or what its tests run from ({@code jars} true), over its edges of
     * {@code scopes} ({@link Members#closure}).
     */
    List<Planner.SiblingOutput> siblings(Members.Member m, Set<Scope> scopes, boolean jars) {
        return siblings(m, scopes, jars, false);
    }

    /**
     * As {@link #siblings(Members.Member, Set, boolean)}; with {@code packaged} (and {@code
     * jars}) the siblings' jars themselves, not the classes trees that stand for them: what a test
     * module on the module path reads, since the module system takes a multi-release tree's
     * versioned descriptor, and a plain tree's name, only from a jar (gson's {@code
     * META-INF/versions/9/module-info.class}), as Maven's verify and Gradle hand tests the jars.
     */
    List<Planner.SiblingOutput> siblings(Members.Member m, Set<Scope> scopes, boolean jars, boolean packaged) {
        List<Planner.SiblingOutput> out = new ArrayList<>();
        for (Members.Member s : members.closure(m.id(), scopes)) {
            if (jars && packaged) out.add(new Planner.SiblingOutput(Planner.prefix(s) + Planner.KIND_JAR, "jar", null));
            else {
                // A test run reads the classes the sibling runs from, a compile what compiles read of it.
                ClassesTransform.View v = ClassesTransform.View.of(s);
                out.add(
                        jars
                                ? new Planner.SiblingOutput(v.classes(), "classes", null)
                                : new Planner.SiblingOutput(
                                        v.compiled(), "classes", Planner.prefix(s) + Planner.KIND_COMPILE));
            }
        }
        // kind = "tests": the sibling's test classes too (MemberActions drops the edge to a
        // sibling that has no tests to compile).
        if (scopes.contains(Scope.TEST)) {
            for (String id : m.testOutputSiblings()) {
                Members.Member s = members.all().get(id);
                if (s != null)
                    out.add(new Planner.SiblingOutput(
                            ClassesTransform.View.of(s).testClasses(), "test-classes", null));
            }
            // fixtures = true: the sibling's compiled test fixtures, as jk's WorkspaceClasspath
            // puts its fixtures directory on the test classpaths (MemberActions drops the edge to
            // a sibling with no fixtures to compile).
            for (String id : m.fixtureSiblings()) {
                Members.Member s = members.all().get(id);
                if (s != null)
                    out.add(new Planner.SiblingOutput(Planner.prefix(s) + "java:compile-fixtures", "classes", null));
            }
        }
        return out;
    }

    /** The class path the member ships with, as dependency inputs: {@code packages}, then the siblings' jars. */
    List<Object> runtimeDeps(Members.Member m, List<Resolutions.Pkg> packages) {
        return dependencies(m, packages, ClasspathResolver.RUNTIME);
    }

    /** The class path {@code jk run} and {@code jk dev} start the member with: the development scopes' too. */
    List<Object> launchedDeps(Members.Member m, Resolutions.Resolved r) {
        return dependencies(m, r.launched(), ClasspathResolver.RUN);
    }

    private List<Object> dependencies(Members.Member m, List<Resolutions.Pkg> packages, Set<Scope> scopes) {
        List<Object> deps = new ArrayList<>();
        Set<String> seen = new HashSet<>();
        for (Resolutions.Pkg k : packages) {
            if (!seen.add(k.id() + "@" + k.version())) continue;
            // Named, so that a layout under file names tells two groups' jars of one name apart.
            deps.add(J.obj(
                    "role",
                    "dependency",
                    "name",
                    LibJars.name(k.id(), k.version()),
                    "package",
                    k.id(),
                    "version",
                    k.version()));
        }
        for (Members.Member s : members.closure(m.id(), scopes)) {
            deps.add(J.obj("role", "dependency", "action", Planner.prefix(s) + "java:jar", "output", "jar"));
        }
        return deps;
    }
}
