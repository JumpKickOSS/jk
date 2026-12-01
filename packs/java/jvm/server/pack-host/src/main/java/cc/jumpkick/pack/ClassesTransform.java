// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.runtime.ActivePlugin;
import cc.jumpkick.runtime.ActivePlugins;
import cc.jumpkick.runtime.PluginDeclarations;
import cc.jumpkick.runtime.TaskDecl;
import java.io.IOException;
import java.io.InterruptedIOException;
import java.io.UncheckedIOException;
import org.jspecify.annotations.Nullable;

/**
 * A plugin step that replaces a member's compiled classes ({@code transformsClasses}: Hibernate's
 * bytecode enhancer): it reads the compile's classes and writes the whole tree again, and from
 * then on its output is the member's classes for everything that runs or ships them: the jar (and
 * a plugin's packager), the test JVMs of the member and of the members that depend on it, the fat
 * jar, the war, the minified jar and the coverage report. What compiles against the member (its
 * test compile, its fixtures, its siblings' compiles) still reads the compile's own classes by
 * interface, and the graph and IDE facts are the compile's: a transform is not a change of the
 * source's API. The step is planned where the jar is ({@link Planner.Want#jar}), which every verb
 * that runs or ships classes plans; {@code jk compile} and the checks read the compile's classes.
 */
final class ClassesTransform {

    private ClassesTransform() {}

    /**
     * Whether {@code step} is a classes transform this bridge runs: it replaces the classes with one
     * of its outputs, reads the classes, and contributes nothing else.
     */
    static boolean runs(TaskDecl step) {
        return step.transforms()
                && step.inputs().contains("classes")
                && step.outputs().contains(step.transformsClasses())
                && step.contributesSources().isEmpty()
                && step.contributesResources().isEmpty()
                && step.contributesTestSources().isEmpty()
                && step.contributesClasses().isEmpty()
                && step.contributesTestClasspath().isEmpty()
                && step.contributesTestJvmArgs().isEmpty();
    }

    /** Why the bridge does not run the transform {@code step}, or null when it does. */
    static @Nullable String unsupported(TaskDecl step) {
        if (!step.transforms() || runs(step)) return null;
        if (!step.inputs().contains("classes")) return "replaces the compiled classes without reading them";
        if (!step.outputs().contains(step.transformsClasses())) {
            return "replaces the compiled classes with " + step.transformsClasses() + ", which is none of its outputs";
        }
        return "replaces the compiled classes and contributes more besides, which the Java pack does not run";
    }

    /** The output name a transform's classes go under: the one every reader of a member's classes takes. */
    static final String OUTPUT = "classes";

    /** The action of {@code step} of member {@code m}. */
    static String stepId(Members.Member m, TaskDecl step) {
        return Planner.prefix(m) + "java:plugin:" + step.name();
    }

    /**
     * The action whose {@code classes} output {@code m} runs from when its jar is planned: its
     * carried transform's when it has one, else its compile.
     */
    static String classesAction(Members.Member m) {
        TaskDecl step = step(m);
        return step == null ? Planner.prefix(m) + Planner.KIND_COMPILE : stepId(m, step);
    }

    /** The carried classes transform {@code m}'s active plugins declare, or null. */
    static @Nullable TaskDecl step(Members.Member m) {
        if (!Plugins.anyActive(m.build(), m.dir())) return null;
        try {
            for (ActivePlugin a : ActivePlugins.of(m.build(), m.dir())) {
                if (!Plugins.carries(a.manifest().id())) continue;
                PluginDeclarations decls = Plugins.describe(
                        a, m.build(), PluginCode.bundled(a.manifest().id()));
                for (TaskDecl s : decls.steps()) {
                    if (runs(s)) return s;
                }
            }
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new UncheckedIOException(new InterruptedIOException("describing " + m.name() + "'s plugins"));
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
        return null;
    }
}
