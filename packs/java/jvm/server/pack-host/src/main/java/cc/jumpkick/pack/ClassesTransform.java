// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.runtime.ActivePlugin;
import cc.jumpkick.runtime.ActivePlugins;
import cc.jumpkick.runtime.PluginDeclarations;
import cc.jumpkick.runtime.TaskDecl;
import java.io.IOException;
import java.io.InterruptedIOException;
import java.io.UncheckedIOException;
import java.util.ArrayList;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * The plugin steps that replace a member's compiled classes ({@code transformsClasses}: a {@code
 * [java.transform]} entry, Hibernate's bytecode enhancer): each reads the classes the step before
 * it left, the first the compile's, and writes the whole tree again into its own output. The
 * compile's classes stay as javac wrote them, for its incremental state is theirs, and so do the
 * code graph's facts and the guards', which are of the source.
 *
 * <p>What runs or ships the member reads the last step's output ({@link View#classes}): the jar (and
 * a plugin's packager), the test JVMs of the member and of the members that depend on it, the fat
 * jar, the war, the minified jar and the coverage report. Such a step is planned where the jar is
 * ({@link Planner.Want#jar}).
 *
 * <p>What compiles against the member (its test compile, its fixtures, its siblings' compiles)
 * reads, by interface, the last step that says it changes what the classes declare ({@code
 * changesApi}), else the compile ({@link View#compiled}): such a step is planned for {@code jk
 * compile} too, with every step ahead of it.
 *
 * <p>A step that also reads the test classes replaces those ({@link #tests}), for the test JVMs and
 * the members that read this one's tests; it is planned where the tests are compiled.
 */
final class ClassesTransform {

    private ClassesTransform() {}

    /**
     * Whether {@code step} is a classes transform this bridge runs: it replaces the classes with one
     * of its outputs, reads the classes, and contributes nothing else.
     */
    static boolean runs(TaskDecl step) {
        return step.transforms()
                && step.inputs().contains(MAIN)
                && step.outputs().contains(step.transformsClasses())
                && output(step).equals(step.transformsClasses())
                && !(tests(step) && step.changesApi())
                && step.contributesSources().isEmpty()
                && step.contributesResources().isEmpty()
                && step.contributesTestSources().isEmpty()
                && step.contributesClasses().isEmpty()
                && step.contributesTestClasspath().isEmpty()
                && step.contributesTestJvmArgs().isEmpty();
    }

    /** The input and the output that are the main classes, and those that are the test classes. */
    static final String MAIN = "classes";

    static final String TESTS = "test-classes";

    /** Whether the transform {@code step} replaces the test classes: it reads them. */
    static boolean tests(TaskDecl step) {
        return step.transforms() && step.inputs().contains(TESTS);
    }

    /** The output a transform of its lane writes the classes to, which every reader of them names. */
    private static String output(TaskDecl step) {
        return tests(step) ? TESTS : MAIN;
    }

    /** Why the bridge does not run the transform {@code step}, or null when it does. */
    static @Nullable String unsupported(TaskDecl step) {
        if (!step.transforms() || runs(step)) return null;
        if (!step.inputs().contains(MAIN)) return "replaces the compiled classes without reading them";
        if (tests(step) && step.changesApi())
            return "changes what the test classes declare, which nothing compiles against";
        if (!step.outputs().contains(step.transformsClasses()) || !output(step).equals(step.transformsClasses())) {
            return "replaces the compiled classes with " + step.transformsClasses() + ", not an output named "
                    + output(step);
        }
        return "replaces the compiled classes and contributes more besides, which the Java pack does not run";
    }

    /** The action of {@code step} of member {@code m}. */
    static String stepId(Members.Member m, TaskDecl step) {
        return Planner.prefix(m) + "java:plugin:" + step.name();
    }

    /**
     * The actions that stand for a member's classes: whose {@code classes} output what compiles
     * against it reads, whose what runs or ships it does, and whose {@code test-classes} are its
     * tests'. All of a member with no transform are its compiles.
     */
    record View(String compiled, String classes, String testClasses) {

        static View of(Members.Member m) {
            return new Chain(m, steps(m), true).view();
        }
    }

    /**
     * A member's transforms in the order they run, and which of them this plan holds: {@code jar}
     * is whether the plan runs or ships the classes.
     */
    static final class Chain {

        private final Members.Member m;
        private final List<TaskDecl> steps;
        private final boolean jar;

        Chain(Members.Member m, List<TaskDecl> steps, boolean jar) {
            this.m = m;
            this.steps = steps;
            this.jar = jar;
        }

        /** Whether {@code step} of the main classes is planned: where they run, or a compile reads what it leads to. */
        boolean planned(TaskDecl step) {
            if (jar) return true;
            for (TaskDecl s : steps.subList(steps.indexOf(step), steps.size())) {
                if (s.changesApi()) return true;
            }
            return false;
        }

        /** The action whose classes {@code step} reads as the {@code tests} or the main ones. */
        String before(TaskDecl step, boolean tests) {
            // The main classes a transform of the tests reads are those the tests run on.
            return last(tests(step) == tests ? steps.subList(0, steps.indexOf(step)) : steps, tests);
        }

        View view() {
            String compiled = Planner.prefix(m) + Planner.KIND_COMPILE;
            for (TaskDecl s : steps) {
                if (!tests(s) && s.changesApi()) compiled = stepId(m, s);
            }
            return new View(compiled, last(steps, false), last(steps, true));
        }

        private String last(List<TaskDecl> of, boolean tests) {
            String last = Planner.prefix(m) + Planner.KIND_COMPILE + (tests ? "-test" : "");
            for (TaskDecl s : of) {
                if (tests(s) == tests && (tests || planned(s))) last = stepId(m, s);
            }
            return last;
        }
    }

    /** The transforms {@code m}'s active plugins declare, in the order they run. */
    static List<TaskDecl> steps(Members.Member m) {
        if (m.build().pluginConfigs().isEmpty() || !Plugins.anyActive(m.build(), m.dir())) return List.of();
        List<TaskDecl> out = new ArrayList<>();
        try {
            for (ActivePlugin a : ActivePlugins.of(m.build(), m.dir())) {
                if (!ThirdPartyPlugins.jksOwn(a)) continue;
                PluginDeclarations decls = Plugins.describe(
                        a, m.build(), PluginCode.bundled(a.manifest().id()));
                for (TaskDecl s : decls.steps()) {
                    if (runs(s)) out.add(s);
                }
            }
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new UncheckedIOException(new InterruptedIOException("describing " + m.name() + "'s plugins"));
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
        return out;
    }
}
