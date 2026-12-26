// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.generate;

import cc.jumpkick.host.PathUtil;
import cc.jumpkick.plugin.build.In;
import cc.jumpkick.plugin.build.KeyProbe;
import cc.jumpkick.plugin.build.TaskSpec;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * One generator to run: what a {@code [generate.<name>]} entry says, or what a preset table
 * ({@code [java.openapi]}, {@code [java.localizer]}) expands to. {@link #task()} is its build-plan
 * declaration; the body is {@link GeneratorStep}.
 *
 * @param name the entry name, letters, digits, {@code .}, {@code _} and {@code -}; the step is
 *     {@code generate-<name>}
 * @param toolArtifact the step-dependency artifact the engine hands the body (the tool's jar, or
 *     the directory holding its runtime closure), or null for a preset whose {@code main} needs no
 *     tool beyond {@code classpath}
 * @param toolCoordinate the tool's {@code group:artifact[:version]}, which names the jar whose
 *     {@code Main-Class} runs when {@code main} is null; null with {@code toolArtifact}
 * @param main the class to run, or null for the tool jar's {@code Main-Class}
 * @param inputs module-relative files or globs the tool reads; may be empty when {@code unpack}
 *     names what it reads
 * @param unpack a jar coordinate whose contents are extracted for the tool ({@code ${unpacked}}),
 *     or null
 * @param args the tool's arguments, before {@link Arguments} expansion
 * @param contributes where the output joins the module
 * @param out the output directory's name under the step's scratch; one that names the scratch
 *     itself or climbs out of it is refused
 * @param classpath entries put ahead of the tool's closure on the forked classpath — a preset's
 *     own {@code main} over a library that ships none
 * @param discard paths under the output, or globs over it, removed once the tool has run: what it
 *     writes beside its contribution (DGS codegen's {@code generated-examples}); a plain path that
 *     names the output itself or climbs out of it is refused
 * @param keyProbe what the tool reads that no file holds (a live schema), measured into the step's
 *     key before it is looked up; with one, inputs that match no file do not skip the tool
 * @param reads module-relative files or directories the tool also reads (an import directory, the
 *     files a spec's references reach): in the step's key, never on its command line
 * @param env variables laid on the forked tool's environment, never on its command line: a
 *     password the tool reads there rather than from an argument other users of the host can see
 * @param secretEnv variable name to the plugin's secret key ({@code secret = true} in its schema)
 *     whose value is laid on the tool's environment beside {@code env}: a password that stays out
 *     of the config, its token and the plan; a secret the module does not set leaves its variable
 *     unset
 * @param eachInput the tool runs once per input rather than once over them all: {@code ${in}} is
 *     that input, {@code ${out}} the directory named after it under the output ({@link
 *     GeneratorStep#runName}), and {@code ${in.name}} that name, for a package a run's sources keep
 *     apart from the others'
 */
public record GeneratorEntry(
        String name,
        @Nullable String toolArtifact,
        @Nullable String toolCoordinate,
        @Nullable String main,
        List<String> inputs,
        @Nullable String unpack,
        List<String> args,
        Contribution contributes,
        String out,
        List<Path> classpath,
        List<String> discard,
        @Nullable KeyProbe keyProbe,
        List<String> reads,
        Map<String, String> env,
        Map<String, String> secretEnv,
        boolean eachInput) {

    /** Where a generator's output joins the module. */
    public enum Contribution {
        SOURCES,
        TEST_SOURCES,
        RESOURCES;

        static Contribution parse(String raw, String where) {
            return switch (raw.toLowerCase(Locale.ROOT)) {
                case "sources" -> SOURCES;
                case "test-sources" -> TEST_SOURCES;
                case "resources" -> RESOURCES;
                default ->
                    throw new IllegalArgumentException(
                            where + ": contributes must be sources, test-sources or resources, not \"" + raw + "\"");
            };
        }
    }

    public GeneratorEntry {
        Objects.requireNonNull(name, "name");
        if (!PathUtil.isPlainName(name)) {
            throw new IllegalArgumentException(
                    "[java.generate." + name + "] is not a plain name; use letters, digits, '.', '_' or '-'");
        }
        inputs = List.copyOf(inputs);
        args = List.copyOf(args);
        classpath = List.copyOf(classpath);
        discard = List.copyOf(discard);
        reads = List.copyOf(reads);
        env = Map.copyOf(env);
        secretEnv = Map.copyOf(secretEnv);
        if (inputs.isEmpty() && unpack == null && keyProbe == null) {
            throw new IllegalArgumentException("[java.generate." + name + "] declares no inputs; set inputs or unpack");
        }
        if (toolArtifact == null && (main == null || classpath.isEmpty())) {
            throw new IllegalArgumentException(
                    "[java.generate." + name + "] names no tool; set main and its classpath");
        }
        if (!PathUtil.isStrictlyBelow(out)) {
            throw new IllegalArgumentException(
                    "[java.generate." + name + "] out \"" + out + "\" is not under the step's output root");
        }
        for (String path : discard) {
            if (!Inputs.isGlob(path) && !PathUtil.isStrictlyBelow(path)) {
                throw new IllegalArgumentException(
                        "[java.generate." + name + "] discard \"" + path + "\" is not under the output directory");
            }
        }
    }

    /** An entry called {@code name}, to be given its tool and inputs; it writes sources to {@code generated/<name>}. */
    public static Builder named(String name) {
        return new Builder(name);
    }

    /** An entry said by what it has: whatever is not set is absent or empty. */
    public static final class Builder {

        private final String name;
        private @Nullable String toolArtifact;
        private @Nullable String toolCoordinate;
        private @Nullable String main;
        private List<String> inputs = List.of();
        private @Nullable String unpack;
        private List<String> args = List.of();
        private Contribution contributes = Contribution.SOURCES;
        private String out;
        private List<Path> classpath = List.of();
        private List<String> discard = List.of();
        private @Nullable KeyProbe keyProbe;
        private List<String> reads = List.of();
        private Map<String, String> env = Map.of();
        private Map<String, String> secretEnv = Map.of();
        private boolean eachInput;

        private Builder(String name) {
            this.name = name;
            this.out = "generated/" + name;
        }

        /** The fetched tool: its step-dependency artifact and its coordinate. */
        public Builder tool(String artifact, String coordinate) {
            this.toolArtifact = artifact;
            this.toolCoordinate = coordinate;
            return this;
        }

        public Builder main(@Nullable String main) {
            this.main = main;
            return this;
        }

        public Builder inputs(List<String> inputs) {
            this.inputs = inputs;
            return this;
        }

        public Builder unpack(@Nullable String unpack) {
            this.unpack = unpack;
            return this;
        }

        public Builder args(List<String> args) {
            this.args = args;
            return this;
        }

        public Builder contributes(Contribution contributes) {
            this.contributes = contributes;
            return this;
        }

        public Builder out(String out) {
            this.out = out;
            return this;
        }

        public Builder classpath(List<Path> classpath) {
            this.classpath = classpath;
            return this;
        }

        public Builder discard(List<String> discard) {
            this.discard = discard;
            return this;
        }

        public Builder keyProbe(@Nullable KeyProbe keyProbe) {
            this.keyProbe = keyProbe;
            return this;
        }

        public Builder reads(List<String> reads) {
            this.reads = reads;
            return this;
        }

        public Builder env(Map<String, String> env) {
            this.env = env;
            return this;
        }

        public Builder secretEnv(Map<String, String> secretEnv) {
            this.secretEnv = secretEnv;
            return this;
        }

        public Builder eachInput(boolean eachInput) {
            this.eachInput = eachInput;
            return this;
        }

        public GeneratorEntry build() {
            return new GeneratorEntry(
                    name,
                    toolArtifact,
                    toolCoordinate,
                    main,
                    inputs,
                    unpack,
                    args,
                    contributes,
                    out,
                    classpath,
                    discard,
                    keyProbe,
                    reads,
                    env,
                    secretEnv,
                    eachInput);
        }
    }

    /**
     * The entry as its validated {@code [generate.<name>]} table reads; the tool artifact is the
     * name. Its {@code secret-env} arrives as variable to secret key, the engine having moved each
     * value onto the plugin's secrets.
     */
    @SuppressWarnings("unchecked")
    public static GeneratorEntry fromConfig(String name, Map<String, Object> values) {
        String where = "[java.generate." + name + "]";
        String tool = (String) Objects.requireNonNull(values.get("tool"), where + " tool");
        return named(name)
                .tool(name, tool)
                .main((String) values.get("main"))
                .inputs((List<String>) values.getOrDefault("inputs", List.of()))
                .unpack((String) values.get("unpack"))
                .args((List<String>) values.getOrDefault("args", List.of()))
                .contributes(Contribution.parse((String) values.getOrDefault("contributes", "sources"), where))
                .out((String) values.getOrDefault("out", "generated/" + name))
                .discard((List<String>) values.getOrDefault("discard", List.of()))
                .env((Map<String, String>) values.getOrDefault("env", Map.of()))
                .secretEnv((Map<String, String>) values.getOrDefault("secret-env", Map.of()))
                .build();
    }

    /**
     * What a spec's {@code $ref}s can reach beyond the spec itself: a single file's directory. A
     * glob's base is already the whole directory in the key; a spec at the module root adds
     * nothing, since the module directory holds the build's own outputs and would miss every time.
     */
    public static List<String> referencedFrom(String spec) {
        if (isGlob(spec) || !spec.contains("/")) return List.of();
        String dir = spec.substring(0, spec.lastIndexOf('/'));
        return dir.isEmpty() || dir.equals(".") ? List.of() : List.of(dir);
    }

    /** Whether a module-relative input names every file it matches rather than one path. */
    public static boolean isGlob(String input) {
        return Inputs.isGlob(input);
    }

    /** The step's name on the plan: {@code generate-<name>}, the name a manifest's {@code for-step} uses. */
    public String stepName() {
        return "generate-" + name;
    }

    /** The step-dependency artifact carrying the jar {@code unpack} names: {@code <name>-unpack}. */
    public String unpackArtifact() {
        return name + "-unpack";
    }

    /**
     * The declared task: the inputs' glob bases and the entry's config are the cache key, the
     * output dir is contributed to the module. The engine fingerprints a glob's base (the whole
     * directory when the pattern has one), a superset of what the glob matches; a jar to unpack
     * rides in the key as the step-dependency it is.
     */
    public TaskSpec task() {
        List<In> ins = new ArrayList<>();
        for (String base : inputBases()) ins.add(In.projectFiles(base));
        ins.add(In.config());
        TaskSpec spec = TaskSpec.named(stepName())
                .stage("generate")
                .inputs(ins.toArray(In[]::new))
                .outputs(out)
                .run(exec -> GeneratorStep.run(exec, this));
        if (keyProbe != null) spec.keyProbe(keyProbe);
        return switch (contributes) {
            case SOURCES -> spec.contributesSources(out);
            case TEST_SOURCES -> spec.contributesTestSources(out);
            case RESOURCES -> spec.contributesResources(out);
        };
    }

    /**
     * Each input's path up to its first glob segment, then what the tool also reads — the declared
     * reads and the paths the arguments name under {@code ${module.dir}/} — deduplicated in order.
     */
    List<String> inputBases() {
        LinkedHashSet<String> bases = new LinkedHashSet<>();
        for (String input : inputs) bases.add(Inputs.globBase(input));
        bases.addAll(reads);
        bases.addAll(Arguments.moduleReads(args));
        return List.copyOf(bases);
    }

    /**
     * {@code args} with the relative value of each of a tool's path flags ({@code -catalog}, {@code
     * -b}) anchored at the module root, where the user wrote it relative to: the tool runs in its
     * output directory, and an anchored path is also in the step's key.
     */
    public static List<String> anchorPathFlags(List<String> args, Set<String> pathFlags) {
        return Arguments.anchorPathFlags(args, pathFlags);
    }
}
