// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.OutputDirs;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.layout.NodeProject;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.NodeTable;
import cc.jumpkick.node.NodePlatform;
import cc.jumpkick.run.TaskNames;
import cc.jumpkick.task.ActionKey;
import cc.jumpkick.task.EnvKeyText;
import cc.jumpkick.task.FileHashMemo;
import cc.jumpkick.task.KeyContract;
import cc.jumpkick.task.KeyOwner;
import java.io.File;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.FileSystems;
import java.nio.file.Files;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.nio.file.PathMatcher;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * The action keys of a node build's steps, one body for the build and the forecast. A key hashes
 * the inputs its step reads; the inputs map is what the record keeps, so {@code jk explain} can name
 * the one that moved. Environment values enter hashed, never as written.
 */
final class NodeKeys {

    /** Files beside {@code package.json} that change what an install puts in {@code node_modules}. */
    static final List<String> INSTALL_FILES = List.of(
            NodeProject.PACKAGE_JSON,
            "package-lock.json",
            "npm-shrinkwrap.json",
            "pnpm-lock.yaml",
            "pnpm-workspace.yaml",
            ".pnpmfile.cjs",
            "yarn.lock",
            ".yarnrc.yml",
            "bun.lock",
            "bun.lockb",
            "bunfig.toml",
            ".npmrc");

    /** The lockfiles a frozen install needs; one must be present. */
    static final List<String> LOCKFILES =
            List.of("package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb");

    /** Directories of a node tree that are no step's input: installs, caches and other tools' output. */
    static final Set<String> NEVER_INPUT = Set.of(
            "node_modules",
            OutputDirs.TARGET,
            ".git",
            ".svelte-kit",
            ".angular",
            ".turbo",
            ".cache",
            ".parcel-cache",
            ".nx",
            "coverage");

    /** The install stamp under the module's {@code target/}: the {@code node-install} key {@code node_modules} answers to. */
    static final String INSTALL_STAMP = "node-install.stamp";

    /** One step's key, the task id it is stored under, and the inputs the record keeps. */
    record Keyed(String taskId, String key, Map<String, String> inputs) {}

    private NodeKeys() {}

    /** {@code node-install}'s key: the package files, the install command, Node and the platform. */
    @KeyOwner(step = TaskNames.NODE_INSTALL)
    static Keyed install(Path nodeDir, @Nullable String installOverride, String nodeToken) throws IOException {
        Map<String, String> inputs = new TreeMap<>();
        for (String name : INSTALL_FILES) {
            Path file = nodeDir.resolve(name);
            if (Files.isRegularFile(file)) inputs.put(name, FileHashMemo.contentHash(file));
        }
        inputs.put("node:", nodeToken);
        inputs.put("platform:", NodePlatform.host().key());
        inputs.put("install:", installOverride == null ? "frozen" : installOverride);
        NodeNetwork.keyed().forEach((name, value) -> inputs.put("network:" + name, value));
        return keyed(TaskNames.NODE_INSTALL, nodeDir, inputs);
    }

    /**
     * {@code node-build}'s key: the node tree (less {@code out} and {@link #NEVER_INPUT}), the
     * command, the environment the build reads, the install it built against and Node.
     */
    @KeyOwner(step = TaskNames.NODE_BUILD)
    static Keyed build(
            Path nodeDir,
            Path moduleDir,
            NodeProject project,
            NodeTable.Command command,
            Map<String, String> env,
            String installed,
            String nodeToken,
            List<String> later,
            List<String> scope)
            throws IOException {
        Map<String, String> inputs = scoped(nodeDir, moduleDir, scope, withOut(project, later));
        inputs.put("command:", command.kind().key() + " " + command.value());
        inputs.put("out:", project.out());
        envInputs(inputs, env, project.envPrefixes());
        inputs.put("installed:", installed);
        inputs.put("node:", nodeToken);
        return keyed(TaskNames.NODE_BUILD, nodeDir, inputs);
    }

    /**
     * A {@code [[java.node.steps]]} entry's key: the files its {@code inputs} name, or with none the node
     * tree less {@code out} and every step's outputs; its command, the environment, the install and
     * Node.
     * {@code fetched} is the {@code pkg@version} an unlocked npx runs, else {@code null}.
     */
    @KeyOwner(step = TaskNames.NODE_STEP_PREFIX + "*")
    static Keyed step(
            Path nodeDir,
            Path moduleDir,
            NodeProject project,
            NodeTable.Step step,
            List<String> outputs,
            Map<String, String> env,
            String installed,
            String nodeToken,
            @Nullable String fetched,
            List<String> scope)
            throws IOException {
        // A step that names what it reads is keyed on that alone; one that names nothing reads what
        // the build reads.
        Map<String, String> inputs =
                step.inputs().isEmpty() ? scoped(nodeDir, moduleDir, scope, outputs) : new TreeMap<>();
        inputs.putAll(inputFiles(moduleDir, step.inputs()));
        inputs.put(
                "command:", step.command().kind().key() + " " + step.command().value());
        inputs.put("outputs:", String.join(",", step.outputs()));
        if (fetched != null) inputs.put("fetched:", fetched);
        envInputs(inputs, env, project.envPrefixes());
        inputs.put("installed:", installed);
        inputs.put("node:", nodeToken);
        return keyed(stepTask(step), nodeDir, inputs);
    }

    private static List<String> withOut(NodeProject project, List<String> later) {
        List<String> all = new ArrayList<>(later);
        all.add(project.out());
        return all;
    }

    /** The install stamp of {@code moduleDir}'s node build. */
    static Path stamp(Path moduleDir) {
        return BuildLayout.moduleTargetDir(moduleDir).resolve(INSTALL_STAMP);
    }

    /** {@code node_modules} is on disk in {@code nodeDir} and {@code stamp} vouches for it under {@code key}. */
    static boolean installed(Path nodeDir, Path stamp, String key) throws IOException {
        if (!Files.isDirectory(nodeDir.resolve("node_modules"))) return false;
        return Files.isRegularFile(stamp)
                && Files.readString(stamp, StandardCharsets.UTF_8).equals(key);
    }

    /** Every path a step or the build writes, relative to the node directory: no step's input. */
    static List<String> outputs(JkBuild build, NodeProject project) {
        List<String> outputs = new ArrayList<>();
        outputs.add(project.out());
        for (NodeTable.Step s : build.node().steps()) outputs.addAll(s.outputs());
        return outputs;
    }

    /** The outputs of the steps {@code node-build} runs before: every step but a build-tier one ahead of it. */
    static List<String> afterBuild(JkBuild build) {
        List<String> later = new ArrayList<>();
        for (NodeTable.Step s : build.node().steps()) {
            if (s.before() != NodeTable.Before.BUILD || s.tier() != NodeTable.Tier.BUILD) later.addAll(s.outputs());
        }
        return later;
    }

    /** The outputs of the steps {@code node-test} runs before: the package steps and the test tier's. */
    static List<String> afterTest(JkBuild build) {
        List<String> later = new ArrayList<>();
        for (NodeTable.Step s : build.node().steps()) {
            if (s.before() == NodeTable.Before.PACKAGE || s.tier() == NodeTable.Tier.TEST) later.addAll(s.outputs());
        }
        return later;
    }

    /** The task a {@code [[java.node.steps]]} entry runs as. */
    static String stepTask(NodeTable.Step step) {
        return TaskNames.NODE_STEP_PREFIX + step.name();
    }

    /**
     * The files {@code patterns} name, relative to {@code moduleDir}, keyed {@code input:<path>}: a
     * file, every file under a directory, or a glob's matches; a path that names nothing is
     * {@code absent}, so its appearance re-runs the step.
     */
    static Map<String, String> inputFiles(Path moduleDir, List<String> patterns) throws IOException {
        Map<String, String> files = new TreeMap<>();
        for (String pattern : patterns) {
            String norm = pattern.replace('\\', '/');
            int glob = firstGlob(norm);
            if (glob < 0) {
                Path target = moduleDir.resolve(norm).normalize();
                if (Files.isRegularFile(target)) {
                    files.put(INPUT + norm, FileHashMemo.contentHash(target));
                } else if (Files.isDirectory(target)) {
                    PathUtil.forEachRegularFile(
                            target,
                            dir -> NEVER_INPUT.contains(String.valueOf(dir.getFileName())),
                            (file, attrs) -> files.put(
                                    INPUT + norm + "/" + rel(target, file), FileHashMemo.contentHash(file, attrs)));
                } else {
                    files.put(INPUT + norm, "absent");
                }
                continue;
            }
            int slash = norm.lastIndexOf('/', glob);
            Path base = moduleDir
                    .resolve(slash < 0 ? "." : norm.substring(0, slash))
                    .normalize();
            if (!Files.isDirectory(base)) continue;
            PathMatcher matcher = FileSystems.getDefault().getPathMatcher("glob:" + norm);
            PathUtil.forEachRegularFile(
                    base, dir -> NEVER_INPUT.contains(String.valueOf(dir.getFileName())), (file, attrs) -> {
                        String rel = rel(moduleDir, file);
                        if (matcher.matches(Path.of(rel)))
                            files.put(INPUT + rel, FileHashMemo.contentHash(file, attrs));
                    });
        }
        return files;
    }

    private static final String INPUT = "input:";

    private static int firstGlob(String pattern) {
        for (int i = 0; i < pattern.length(); i++) {
            if ("*?[{".indexOf(pattern.charAt(i)) >= 0) return i;
        }
        return -1;
    }

    /** {@code file} relative to {@code dir}, {@code ../} where it lies outside, with forward slashes. */
    private static String rel(Path dir, Path file) {
        return dir.toAbsolutePath()
                .normalize()
                .relativize(file.toAbsolutePath().normalize())
                .toString()
                .replace(File.separatorChar, '/');
    }

    /**
     * {@code node-test}'s key: as {@link #build}'s, with the test script for the command. {@code
     * later}, here and in {@link #build}: the outputs of steps that run after this one, which it
     * never reads.
     */
    @KeyOwner(step = TaskNames.NODE_TEST)
    static Keyed test(
            Path nodeDir,
            Path moduleDir,
            NodeProject project,
            String script,
            Map<String, String> env,
            String installed,
            String nodeToken,
            List<String> later,
            List<String> scope)
            throws IOException {
        Map<String, String> inputs = scoped(nodeDir, moduleDir, scope, withOut(project, later));
        inputs.put("test:", script);
        envInputs(inputs, env, project.envPrefixes());
        inputs.put("installed:", installed);
        inputs.put("node:", nodeToken);
        return keyed(TaskNames.NODE_TEST, nodeDir, inputs);
    }

    /** {@code node-package}'s key: the output's files, the root they sit under and the manifest attributes. */
    @KeyOwner(step = TaskNames.NODE_PACKAGE)
    static Keyed pkg(Path nodeDir, Path out, String root, Map<String, String> manifest) throws IOException {
        Map<String, String> inputs = tree(out, List.of());
        inputs.put("root:", root);
        inputs.put("manifest:", new TreeMap<>(manifest).toString());
        return keyed(TaskNames.NODE_PACKAGE, nodeDir, inputs);
    }

    /**
     * What a node step reads when it names nothing itself: {@code [java.node] inputs} ({@code scope})
     * when set — a build whose directory is a workspace root reads its front end, not the
     * workspace — else the whole node tree less {@code outputs}; either less every file a node step
     * of {@code moduleDir} {@linkplain NodeWrites wrote} outside the declared outputs, which is that
     * step's output and no step's input.
     */
    static Map<String, String> scoped(Path nodeDir, Path moduleDir, List<String> scope, List<String> outputs)
            throws IOException {
        Map<String, String> files = scope.isEmpty() ? tree(nodeDir, outputs) : inputFiles(nodeDir, scope);
        Set<String> written = written(moduleDir);
        if (!written.isEmpty()) files.keySet().removeIf(name -> isWritten(name, written));
        return files;
    }

    /** The ledger's name under the module's {@code target/}: the files {@link NodeWrites} recorded. */
    static final String WRITTEN = "node-written.txt";

    /** The ledger of files {@code moduleDir}'s node steps wrote: node-directory-relative paths, empty for none. */
    static Set<String> written(Path moduleDir) throws IOException {
        Set<String> paths = new TreeSet<>();
        try {
            for (String line : AtomicWrites.readString(writtenLedger(moduleDir)).split("\n")) {
                if (!line.isBlank()) paths.add(line.strip());
            }
        } catch (NoSuchFileException absent) {
            return Set.of();
        }
        return paths;
    }

    static Path writtenLedger(Path moduleDir) {
        return BuildLayout.moduleTargetDir(moduleDir).resolve(WRITTEN);
    }

    private static boolean isWritten(String name, Set<String> written) {
        String file = filePath(name);
        return file != null && written.contains(file);
    }

    /**
     * The file an inputs-map name stands for, relative to the node directory with forward slashes,
     * or {@code null} for a name that is no file ({@code command:}, {@code env:NAME}, ...).
     */
    static @Nullable String filePath(String name) {
        if (name.startsWith(INPUT)) {
            return Path.of(name.substring(INPUT.length()))
                    .normalize()
                    .toString()
                    .replace(File.separatorChar, '/');
        }
        return name.contains(":") ? null : name;
    }

    /** {@code inputs} less the files in {@code written}: what a key reads once they are known to be output. */
    static Map<String, String> withoutWritten(Map<String, String> inputs, Set<String> written) {
        Map<String, String> kept = new TreeMap<>(inputs);
        kept.keySet().removeIf(name -> isWritten(name, written));
        return kept;
    }

    /**
     * Every file under {@code nodeDir} by its path relative to it, valued by content: dot-files
     * included ({@code .env}, a framework's config), {@link #NEVER_INPUT} and {@code outputs}
     * (files or directories relative to {@code nodeDir}) left out.
     */
    static Map<String, String> tree(Path nodeDir, List<String> outputs) throws IOException {
        Map<String, String> files = new TreeMap<>();
        Set<Path> skipped = new HashSet<>();
        for (String out : outputs) skipped.add(nodeDir.resolve(out).normalize());
        PathUtil.forEachRegularFile(
                nodeDir,
                dir -> NEVER_INPUT.contains(String.valueOf(dir.getFileName())) || skipped.contains(dir.normalize()),
                (file, attrs) -> {
                    if (skipped.contains(file.normalize())) return;
                    files.put(
                            nodeDir.relativize(file).toString().replace(File.separatorChar, '/'),
                            FileHashMemo.contentHash(file, attrs));
                });
        return files;
    }

    /**
     * {@code NODE_ENV}, {@code CI} and every variable under the frameworks' public prefixes or the
     * build's own, sealed ({@link EnvKeyText}): what {@link NodeEnv} hands the process from the
     * request, by HMAC under this home's secret and, shared, under the cache key seed.
     */
    private static void envInputs(Map<String, String> inputs, Map<String, String> env, List<String> prefixes) {
        List<String> all = new ArrayList<>(BuildEnv.NODE_PREFIXES);
        all.addAll(prefixes);
        EnvKeyText.Sealer sealer = EnvKeyText.sealer();
        for (Map.Entry<String, String> e : env.entrySet()) {
            String name = e.getKey();
            boolean read = name.equals("NODE_ENV") || name.equals("CI");
            for (String prefix : all) read |= name.startsWith(prefix);
            if (read) inputs.put("env:" + name, sealer.seal(e.getValue(), EnvKeyText.credential(name)));
        }
    }

    private static Keyed keyed(String task, Path nodeDir, Map<String, String> inputs) {
        String taskId = ActionKey.qualifiedTaskId(task, nodeDir);
        List<String> tokens = new ArrayList<>(inputs.size());
        for (Map.Entry<String, String> e : inputs.entrySet()) tokens.add(e.getKey() + "=" + e.getValue());
        return new Keyed(taskId, ActionKey.forArtifact(taskId, KeyContract.ARTIFACT.keyVersion(), tokens), inputs);
    }

    /** What changed between a step's last record and {@code now}, for {@code jk explain}; empty for nothing. */
    static String missReason(Map<String, String> prior, Map<String, String> now) {
        int files = 0;
        List<String> named = new ArrayList<>();
        Set<String> keys = new TreeSet<>(now.keySet());
        keys.addAll(prior.keySet());
        for (String k : keys) {
            if (Objects.equals(prior.get(k), now.get(k))) continue;
            if (k.endsWith(":")) named.add(k.substring(0, k.length() - 1));
            else if (k.startsWith("env:")) named.add("$" + k.substring(4));
            else if (k.startsWith(INPUT)) named.add(k.substring(INPUT.length()));
            else if (INSTALL_FILES.contains(k)) named.add(k);
            else files++;
        }
        List<String> parts = new ArrayList<>();
        if (files > 0) parts.add(files + (files == 1 ? " file changed" : " files changed"));
        if (!named.isEmpty()) parts.add(String.join(", ", named) + " changed");
        return String.join(" · ", parts);
    }
}
