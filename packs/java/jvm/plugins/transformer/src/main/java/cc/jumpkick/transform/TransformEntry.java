// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.transform;

import cc.jumpkick.generate.Inputs;
import cc.jumpkick.host.OutputDirs;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.plugin.build.In;
import cc.jumpkick.plugin.build.TaskSpec;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * One {@code [java.transform.<name>]} entry: a tool run over the classes a compile wrote. {@link
 * #task()} is its build-plan declaration, {@link TransformStep} its body.
 *
 * @param tool the tool's coordinate, or null when {@code main} is a class of the module or of its
 *     class path
 * @param main the class to run, or null for the tool jar's {@code Main-Class}
 * @param tests the step changes the test classes, not the main ones
 * @param classpath the module's class path on the run, after the tool's jars
 * @param inputs module-relative files or globs the tool reads beside the classes
 */
record TransformEntry(
        String name,
        @Nullable String tool,
        @Nullable String main,
        boolean tests,
        ModulePath classpath,
        List<String> jvmArgs,
        List<String> args,
        List<String> inputs,
        Map<String, String> env,
        Map<String, String> secretEnv) {

    /** Which of the module's class paths a run gets, the classes it changes first. */
    enum ModulePath {
        NONE,
        COMPILE,
        RUNTIME,
        TEST
    }

    TransformEntry {
        String where = where(name);
        if (!PathUtil.isPlainName(name)) {
            throw new IllegalArgumentException(where + " is not a plain name; use letters, digits, '.', '_' or '-'");
        }
        if (tool == null && main == null) {
            throw new IllegalArgumentException(
                    where + " names nothing to run; set tool, or main to a class of the module");
        }
        jvmArgs = List.copyOf(jvmArgs);
        args = List.copyOf(args);
        inputs = List.copyOf(inputs);
        env = Map.copyOf(env);
        secretEnv = Map.copyOf(secretEnv);
        for (String input : inputs) {
            String base = Inputs.globBase(input);
            if (!base.equals(".") && !PathUtil.isStrictlyBelow(base)) {
                throw new IllegalArgumentException(where + " inputs \"" + input + "\" is not under the module");
            }
            if (Path.of(base).normalize().startsWith(OutputDirs.TARGET)) {
                throw new IllegalArgumentException(where + " inputs \"" + input
                        + "\" names what a build writes; the classes are there without it, as ${classes}");
            }
        }
    }

    static String where(String name) {
        return "[java.transform." + name + "]";
    }

    /**
     * The entry as its validated table reads. Its {@code secret-env} arrives as variable to secret
     * key, the engine having moved each value onto the plugin's secrets.
     */
    @SuppressWarnings("unchecked")
    static TransformEntry fromConfig(String name, Map<String, Object> values) {
        String tool = (String) values.get("tool");
        String classes = (String) values.getOrDefault("classes", "main");
        boolean tests = classes.equals("test");
        if (!tests && !classes.equals("main")) {
            throw new IllegalArgumentException(where(name) + " classes must be main or test, not \"" + classes + "\"");
        }
        return new TransformEntry(
                name,
                tool,
                (String) values.get("main"),
                tests,
                classpath(name, (String) values.get("classpath"), tests, tool != null),
                (List<String>) values.getOrDefault("jvm-args", List.of()),
                (List<String>) values.getOrDefault("args", List.of()),
                (List<String>) values.getOrDefault("inputs", List.of()),
                (Map<String, String>) values.getOrDefault("env", Map.of()),
                (Map<String, String>) values.getOrDefault("secret-env", Map.of()));
    }

    private static ModulePath classpath(String name, @Nullable String raw, boolean tests, boolean tool) {
        if (raw == null) return tool ? ModulePath.NONE : tests ? ModulePath.TEST : ModulePath.RUNTIME;
        if (tests && raw.equals("test")) return ModulePath.TEST;
        if (!tests && raw.equals("compile")) return ModulePath.COMPILE;
        if (!tests && raw.equals("runtime")) return ModulePath.RUNTIME;
        throw new IllegalArgumentException(where(name) + " classpath must be "
                + (tests ? "test for the test classes" : "compile or runtime for the main classes") + ", not \"" + raw
                + "\"");
    }

    /** The step's name on the plan, the name the manifest's {@code for-step} uses. */
    String stepName() {
        return "transform-" + name;
    }

    /** The step's output: the classes as the tool left them. */
    String out() {
        return tests ? "test-classes" : "classes";
    }

    /** The declared task: the classes, the class path, the inputs and the entry's config are its key. */
    TaskSpec task() {
        LinkedHashSet<String> bases = new LinkedHashSet<>();
        for (String input : inputs) bases.add(Inputs.globBase(input));
        List<In> ins = new ArrayList<>();
        ins.add(In.classes());
        if (tests) ins.add(In.testClasses());
        for (String base : bases) ins.add(In.projectFiles(base));
        switch (classpath) {
            case NONE -> {}
            case COMPILE -> ins.add(In.compileClasspath());
            case RUNTIME -> ins.add(In.runtimeClasspath());
            case TEST -> ins.add(In.testRuntimeEntries());
        }
        ins.add(In.config());
        TaskSpec spec = TaskSpec.named(stepName())
                .stage("compile")
                .inputs(ins.toArray(In[]::new))
                .outputs(out())
                .transformsClasses(out())
                .run(exec -> TransformStep.run(exec, this));
        return tests ? spec : spec.changesApi();
    }
}
