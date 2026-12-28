// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.runtime.TaskDecl;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The JVM arguments a member's plugin steps hand every test JVM ({@code contributesTestJvmArgs}:
 * Quarkus's test model writes {@code -Dquarkus-internal-test.serialized-app-model.path=…}): the
 * lines of each file an input of role {@link Plugins#ROLE_TEST_JVM_ARGS} names, below the step
 * output that input resolved to, in the order the plan gave them. They come after the module's
 * own {@code [java.test] jvm-args}, as jk's engine adds them. A line names one of the step's tools
 * as <code>${extra:&lt;artifact&gt;}</code>: where it lies is this machine's, and the file may have
 * been written on another; and the run's own temporary directory, new and empty for each run, as
 * {@value #RUN_TMP}. A file the plan names and the step did
 * not write fails the run: a test JVM without its model would bootstrap a different application.
 */
final class StepJvmArgs {

    private StepJvmArgs() {}

    /** The role of a jar a test JVM's argument names. */
    static final String ROLE_JAR = "jvm-arg-jar";

    /** A jar of the tests' classpath as {@code [java.test] jvm-args} names it, by group and artifact. */
    private static final Pattern JAR = Pattern.compile("\\$\\{jar:([^:{}\\s]+:[^:{}\\s]+)}");

    /** {@code [java.test] jvm-args} of the manifest {@code file} names a jar the tests do not have. */
    static final class NoSuchJar extends RuntimeException {
        final Path file;

        NoSuchJar(Path file, String module) {
            super("[java.test] jvm-args names ${jar:" + module + "}, and " + module
                    + " is not on the tests' runtime class path: jk add " + module + " --test, or name one that is");
            this.file = file;
        }
    }

    /**
     * Each jar the arguments {@code args} name as an input of the test, from {@code packages}, the
     * tests' runtime classpath: an agent ({@code -javaagent:${jar:org.jmockit:jmockit}}) is a file the
     * JVM opens by path, and the path is this machine's. One the classpath does not have is refused
     * ({@link NoSuchJar}), in the manifest of the member in {@code dir}.
     */
    static void jars(List<Object> ins, Path dir, List<String> args, List<Resolutions.Pkg> packages) {
        Set<String> named = new LinkedHashSet<>();
        for (String arg : args) {
            Matcher m = JAR.matcher(arg);
            while (m.find()) named.add(m.group(1));
        }
        for (String module : named) {
            Resolutions.Pkg p = packages.stream()
                    .filter(k -> k.id().equals("maven:" + module))
                    .findFirst()
                    .orElseThrow(() -> new NoSuchJar(dir.resolve(ManifestNames.MANIFEST), module));
            ins.add(J.obj("role", ROLE_JAR, "name", module, "package", p.id(), "version", p.version()));
        }
    }

    /** {@code args} with each jar they name where jkd laid it out. */
    private static List<String> located(List<String> args, PackWorkerMain.Exec x) {
        if (args.stream().noneMatch(a -> JAR.matcher(a).find())) return args;
        Map<String, Path> jars = x.named(ROLE_JAR);
        List<String> out = new ArrayList<>(args.size());
        for (String arg : args) {
            out.add(JAR.matcher(arg).replaceAll(m -> {
                Path path = jars.get(m.group(1));
                if (path == null) throw new IllegalStateException("no input holds " + m.group() + " of " + arg);
                return Matcher.quoteReplacement(path.toString());
            }));
        }
        return out;
    }

    /** The spec key of the tools' paths. */
    static final String SPEC = "stepTools";

    /** The run's temporary directory, as a line names it. */
    static final String RUN_TMP = "${test.tmp}";

    private static final Pattern EXTRA = Pattern.compile("\\$\\{extra:([A-Za-z0-9._-]+)}");

    /**
     * The tools of the steps that feed the test JVMs: their paths for the run, and their contents
     * for its key, since a line that names one says neither.
     */
    static final class Tools {
        private final Map<String, Object> paths = new LinkedHashMap<>();
        private final Set<String> contents = new TreeSet<>();

        /** Adds a step's tools: {@code extras} by name, and their lines among what the step is {@code keyed} by. */
        void add(Map<String, Object> extras, List<String> keyed) {
            paths.putAll(extras);
            for (String line : keyed) if (line.startsWith(Plugins.TOOL)) contents.add(line);
        }

        /** The spec's value, null without tools. */
        @Nullable
        Map<String, Object> spec() {
            return paths.isEmpty() ? null : new LinkedHashMap<>(paths);
        }

        /** The key's value, null without tools. */
        @Nullable
        String token() {
            return contents.isEmpty() ? null : String.join("\n", contents);
        }
    }

    /**
     * The spec's {@code jvmArgs} (the plan's, each jar they name in its place), then what the member's plugin steps hand every test
     * JVM ({@code tmp} its temporary directory), then the module path its carried plugins ask for on
     * the classpath {@code cp} ({@link JvmModules#testArgs}).
     */
    static List<String> after(Map<String, Object> spec, PackWorkerMain.Exec x, Collection<String> cp, Path tmp) {
        List<String> out = new ArrayList<>(located(J.strs(spec, "jvmArgs"), x));
        for (String line : lines(x, spec, Plugins.ROLE_TEST_JVM_ARGS, "arguments")) {
            out.add(line.replace(RUN_TMP, tmp.toString()));
        }
        out.addAll(JvmModules.testArgs(spec, cp));
        return out;
    }

    /**
     * A test JVM's classpath after its tests' classes: what jkd hands as the classpath, then the
     * jars the member's plugins provide ({@link PluginProvided}), then each jar a plugin step lists
     * for every test JVM ({@code contributesTestClasspath}, one path per line of a file an input of
     * role {@link Plugins#ROLE_TEST_CLASSPATH} names: the bundled IntelliJ plugins the named ones
     * need), once each, in that order. A file the plan names and the step did not write fails.
     */
    static List<String> classpath(PackWorkerMain.Exec x, Map<String, Object> spec) {
        Set<String> out = new LinkedHashSet<>();
        for (Path p : x.inputs("classpath")) out.add(p.toString());
        for (Path p : PluginProvided.paths(spec)) out.add(p.toString());
        out.addAll(lines(x, spec, Plugins.ROLE_TEST_CLASSPATH, "classpath"));
        return new ArrayList<>(out);
    }

    /** The non-blank lines of each file the inputs of {@code role} name below their step outputs, in order. */
    private static List<String> lines(PackWorkerMain.Exec x, Map<String, Object> spec, String role, String what) {
        Map<String, Object> tools = J.map(spec, SPEC);
        List<String> out = new ArrayList<>();
        for (Map.Entry<String, Path> e : x.named(role).entrySet()) {
            Path file = e.getValue().resolve(e.getKey());
            try {
                for (String line : Files.readAllLines(file, StandardCharsets.UTF_8)) {
                    if (!line.isBlank()) out.add(here(line.strip(), tools));
                }
            } catch (IOException ex) {
                throw new UncheckedIOException("a plugin step's test JVM " + what + " is missing at " + file, ex);
            }
        }
        return out;
    }

    /** {@code line} with each tool it names where {@code tools} says it lies. */
    private static String here(String line, Map<String, Object> tools) {
        return EXTRA.matcher(line).replaceAll(m -> {
            Object path = tools.get(m.group(1));
            if (path == null)
                throw new IllegalStateException(
                        "a plugin step's test JVM line names " + m.group(1) + ", no tool of the step: " + line);
            return Matcher.quoteReplacement(String.valueOf(path));
        });
    }

    /**
     * The plan's side: each of {@code files} (below one of {@code step}'s outputs) as an input of
     * {@code role} of the test JVMs, named by its path below that output.
     */
    static void planned(TaskDecl step, String stepId, List<String> files, String role, List<Object> ins) {
        for (String rel : files) {
            String root = Plugins.outputOf(step, rel);
            if (root == null) continue; // unsupported() refused it
            ins.add(J.obj(
                    "role",
                    role,
                    "name",
                    Path.of(root).relativize(Path.of(rel)).toString().replace('\\', '/'),
                    "action",
                    stepId,
                    "output",
                    Plugins.outputName(root)));
        }
    }
}
