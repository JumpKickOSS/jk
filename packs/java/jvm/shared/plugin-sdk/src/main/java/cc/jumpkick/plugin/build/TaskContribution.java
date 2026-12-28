// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.build;

import cc.jumpkick.plugin.PluginConfig;
import cc.jumpkick.plugin.ProjectFacts;
import org.jspecify.annotations.Nullable;

/**
 * Contribution surface for resolve/build/test plugin capabilities. Fronts a single <em>implicit
 * task</em> — named after the plugin unless {@link #named renamed} — so the common plugin declares
 * once: set requires/inputs/outputs/contributions, then {@link #run}. Multi-task plugins (Android)
 * add further tasks with {@link #task}.
 *
 * <p>Declarations are ordinary {@link TaskSpec}s on {@link BuildPluginContext}. Ordering is a
 * requires graph; the engine adds edges from {@code contributes*} (see docs/features/build-plan.md).
 */
public interface TaskContribution {

    /** The plugin's validated config table. */
    PluginConfig config();

    /** Read-only project facts (coords, resolved main, capability flags). */
    ProjectFacts project();

    /** Rename the implicit task (default: the plugin id). */
    TaskContribution named(String name);

    /** Upstream task names that must succeed before this task runs. */
    TaskContribution requires(String... taskNames);

    /**
     * Product stage wire name ({@code generate}, {@code compile}, {@code test}, …);
     * omit to let the engine infer from contributions / name.
     */
    TaskContribution stage(@Nullable String stageWire);

    /** Declare the implicit task's inputs (fingerprinted into its action key). */
    TaskContribution inputs(In... ins);

    /** Declare output dirs (relative to the task's scratch root). */
    TaskContribution outputs(String... dirs);

    /** Fold a declared output dir into the compiler's source set. */
    TaskContribution contributesSources(String relDir);

    /**
     * Fold a declared output dir into the test compiler's source set: the task runs in the generate
     * stage and compile-test reads its output beside the suites' own sources.
     */
    TaskContribution contributesTestSources(String relDir);

    /** Fold a declared output dir into packaging + the native-image classpath as classes. */
    TaskContribution contributesClasses(String relDir);

    /** Fold a declared output dir into packaging + the native-image classpath as resources. */
    TaskContribution contributesResources(String relDir);

    /**
     * Append to the module's test runtime classpath: a declared output dir, or a declared output
     * file whose non-blank lines are classpath entries (jars the step located, not wrote). A line
     * names a jar inside one of the step's tools as <code>${extra:&lt;artifact&gt;}/…</code>, which
     * each run resolves to where that tool lies on its machine; an absolute path is only right in
     * a step that declares {@link In#location}.
     */
    TaskContribution contributesTestClasspath(String relPath);

    /**
     * A declared output file (relative to the task's scratch root) whose non-blank lines the engine
     * appends, one argument each, to every test JVM it forks for the module — after jk's tuning
     * and before the module's own {@code [java.test] jvm-args}, so a flag the module sets wins. How a
     * TEST-window step hands a framework's bootstrap a file it wrote ({@code
     * -Dframework.model.path=…}) or the limits that framework's tests need. Its lines name paths as
     * {@link #contributesTestClasspath}'s do, and the run's own temporary directory, empty when the
     * tests start, as <code>${test.tmp}</code>: where state a test JVM reads and rewrites belongs,
     * since a suite that reads what an earlier run left is run again each time.
     */
    TaskContribution contributesTestJvmArgs(String relFile);

    /**
     * The module's tests run in one JVM unless its manifest pins {@code [test] workers} itself: the
     * shape of surefire's one fork, for a framework whose test bootstrap keeps state per
     * test-classes directory or per host — Quarkus writes and removes its test-class index beside
     * the classes and binds the application's ports — so that parallel suite JVMs sharing the
     * module would race each other.
     */
    TaskContribution oneTestJvm();

    /**
     * Declare a declared output dir as the module's classes-dir replacement: the step reads {@link
     * In#classes()} and writes the whole tree again, and every later step reads what it wrote.
     * Several such steps chain in the order they are declared, each reading the one before it. A
     * step that also reads {@link In#testClasses()} replaces the test classes instead.
     */
    TaskContribution transformsClasses(String relDir);

    /**
     * The classes {@link #transformsClasses} writes may declare other types and members than the
     * compiler's do (a step that adds classes): what compiles against the module, its own tests
     * included, then compiles against them, and the step runs for {@code jk compile} too. Without
     * it a compile reads the compiler's own classes, and the step runs only where classes are run
     * or packaged.
     */
    TaskContribution changesApi();

    /** Provide the implicit task's body and register it. Calling this twice is an error. */
    void run(TaskSpec.Body body);

    /** Register an additional, fully-specified named task. */
    void task(TaskSpec spec);
}
