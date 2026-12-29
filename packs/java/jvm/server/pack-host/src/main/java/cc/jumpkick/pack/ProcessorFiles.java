// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.OutputDirs;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ProcessEnv;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.InvalidPathException;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Deque;
import java.util.HashSet;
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
 * The files annotation processors and compiler plugins read past the compiler, so no input of the
 * compile names them: the configuration a processor looks up beside and above each source ({@link
 * Lookup}: Lombok's), and the files and directories a processor's options name by an absolute path
 * (the Checker Framework's {@code -Astubs=}). The plan reads them for the compile's key and reports
 * them as its reads, absent ones too, so one that is edited, added, renamed or removed makes the plan
 * and the compile again. The worker reads them once more after the compile: a result made while
 * one moved is not kept.
 *
 * <p>A compile whose path holds no processor with a {@link Lookup}, and whose options name no path,
 * costs a look at the names it already has: no directory is read for it.
 */
final class ProcessorFiles {

    private ProcessorFiles() {}

    /** The key material and the worker's spec entry that carry them. */
    static final String KEY = "processorFiles";

    /** What a compile that starts over says for them. */
    static final String CHANGED = "a file its annotation processors read changed";

    /** The state directory's record of the files its classes were compiled with. */
    private static final String MARK = "processor-files";

    /**
     * How a processor looks its configuration up: a file named {@code file} in the directory of each
     * source and in every directory above it, up to one that sets {@code stop} to true; its {@code
     * import} lines name more files, relative to it, below {@code ~}, or with {@code <VARIABLE>}s.
     */
    record Lookup(String file, String stop) {}

    /**
     * The processors that look a configuration up so, by the package that holds them. No jar says it of
     * itself: a processor's jar names its classes and its options, never the files it reads.
     */
    private static final Map<String, Lookup> LOOKUPS =
            Map.of("maven:org.projectlombok:lombok", new Lookup("lombok.config", "config.stopBubbling"));

    /** What a set of files held: the key's text ("" when there are none), each file read with its digest, and the names looked for in vain. */
    record Found(String text, Map<Path, String> read, Set<Path> absent, Set<Path> trees) {}

    // ---- the plan --------------------------------------------------------------------------------

    /** The roles of a compile's inputs that hold Java sources, by glob or by digest. */
    private static boolean sourceRole(String role) {
        return role.equals("source") || role.equals(Langs.ROLE_JAVA_SOURCE) || role.startsWith("versions-");
    }

    /**
     * Adds to the compiles among {@code actions} what their processors read ({@link #KEY}, in the key
     * and the worker's spec), and to {@code picked} the reads.
     */
    static void into(Members.Member m, List<Object> actions, Planner.Picked picked) throws IOException {
        for (Object o : actions) {
            @SuppressWarnings("unchecked")
            Map<String, Object> action = (Map<String, Object>) o;
            if (!Planner.KIND_COMPILE.equals(action.get("kind"))) continue;
            Map<String, Object> spec = J.map(J.map(J.map(action, "run"), "worker"), "spec");
            String op = J.str(spec, "op", "");
            Map<String, Object> asked = switch (op) {
                case "compile", Langs.OP_GROOVYC, Langs.OP_KOTLINC -> asked(m, action, spec, op);
                default -> Map.of();
            };
            if (asked.isEmpty()) continue;
            Found found = find(asked);
            synchronized (picked) {
                found.read().forEach(picked::read);
                for (Path p : found.absent()) picked.readFiles.add(p.toString());
                for (Path p : found.trees()) picked.readTrees.add(p.toString());
            }
            asked.put("text", found.text());
            spec.put(KEY, asked);
            if (found.text().isEmpty()) continue;
            @SuppressWarnings("unchecked")
            List<Object> material = (List<Object>) J.map(action, "key").get("material");
            material.add(J.obj("name", KEY, "value", found.text()));
        }
    }

    /** What to look for in one compile, as {@link #find} takes it from the worker's spec; empty when nothing is. */
    private static Map<String, Object> asked(
            Members.Member m, Map<String, Object> action, Map<String, Object> spec, String op) {
        Path dir = SiblingGraph.norm(m.dir());
        Path workspace = TestPick.workspaceRoot(m);
        List<Object> lookups = new ArrayList<>();
        Set<String> roots = new LinkedHashSet<>();
        boolean kotlin = op.equals(Langs.OP_KOTLINC); // it runs no processor of javac's
        List<Map<String, Object>> inputs = J.maps(action, "inputs");
        for (Map<String, Object> in : inputs) {
            String looks = kotlin ? null : looking(J.str(in, "package", ""));
            if (looks == null) continue;
            String role = J.str(in, "role", "");
            boolean runs =
                    role.equals("processorpath") || role.equals("classpath") && J.bool(spec, "discoverProcessors");
            if (runs && !lookups.contains(looks)) lookups.add(looks);
        }
        if (!lookups.isEmpty()) {
            for (Map<String, Object> in : inputs) {
                String role = J.str(in, "role", "");
                String glob = J.str(in, "glob", "");
                if (sourceRole(role) && !glob.isEmpty()) {
                    roots.add(dir.resolve(fixed(glob)).normalize().toString());
                } else if (role.equals(Plugins.ROLE_GENERATED_SOURCES)) {
                    roots.add(workspace.resolve(OutputDirs.TARGET).toString()); // the outputs lie below the workspace
                }
            }
            for (String outside : J.strs(spec, "extraSources")) {
                roots.add(PathUtil.ofUtf8(outside).getParent().toString());
            }
        }
        List<Object> named = new ArrayList<>();
        List<String> options = new ArrayList<>(J.strs(spec, "args"));
        for (Map<String, Object> plugin : J.maps(spec, "plugins")) {
            for (String option : J.strs(plugin, "options")) options.add("-A" + option);
        }
        for (String p : named(options, dir, workspace)) named.add(p);
        if (lookups.isEmpty() && named.isEmpty()) return Map.of();
        return J.obj(
                "member",
                dir.toString(),
                "workspace",
                workspace.toString(),
                "lookups",
                lookups,
                "roots",
                new ArrayList<Object>(roots),
                "named",
                named);
    }

    /** The entry of {@link #LOOKUPS} the resolved package {@code id} is, whichever its classifier; null when none. */
    private static @Nullable String looking(String id) {
        for (String known : LOOKUPS.keySet()) {
            if (id.equals(known) || id.startsWith(known + ":")) return known;
        }
        return null;
    }

    /** The directory every match of {@code glob} lies below: its segments before the first pattern, less a file's name. */
    static String fixed(String glob) {
        int end = 0;
        for (int i = 0; i < glob.length(); i++) {
            char c = glob.charAt(i);
            if (c == '/') end = i;
            if (c == '*' || c == '?' || c == '[' || c == '{') break;
        }
        return glob.substring(0, end);
    }

    /**
     * The absolute paths the options of processors and compiler plugins name ({@code -Akey=value},
     * {@code -Xplugin:Name …}), alone or in a list. One that holds the member is passed over (it
     * says where the project is), and so is one among the build's outputs.
     */
    static Set<String> named(List<String> args, Path member, Path workspace) {
        Set<String> out = new TreeSet<>();
        for (String arg : args) {
            if (!arg.startsWith("-A") && !arg.startsWith("-X")) continue;
            for (String token : arg.split(arg.startsWith("-A") ? "=" : "[ =]")) {
                for (String part : token.split("[," + Pattern.quote(Classpaths.SEPARATOR) + "]")) {
                    Path p;
                    try {
                        p = Path.of(part).normalize();
                    } catch (InvalidPathException notOne) {
                        continue;
                    }
                    if (!p.isAbsolute() || member.startsWith(p) || outputs(member, workspace, p)) continue;
                    out.add(p.toString());
                }
            }
        }
        return out;
    }

    // ---- the worker ------------------------------------------------------------------------------

    /**
     * Before a compile that keeps its state in {@code state}: drops what is there when it was compiled
     * with other files, since no compiler knows which sources one of them decides. Whether it did.
     */
    static boolean startOver(Map<String, Object> spec, @Nullable Path state) throws IOException {
        if (state == null) return false;
        String text = J.str(J.map(spec, KEY), "text", "");
        String now = text.isEmpty() ? "" : Hashing.sha256Hex(text);
        Path mark = state.resolve(MARK);
        String was = "";
        try {
            was = Files.readString(mark, StandardCharsets.UTF_8);
        } catch (NoSuchFileException none) {
            // compiled with none, or not at all
        }
        if (was.equals(now)) return false;
        boolean before = PathUtil.hasChild(state);
        PathUtil.deleteRecursively(state);
        Files.createDirectories(state);
        if (!now.isEmpty()) Files.writeString(mark, now, StandardCharsets.UTF_8);
        return before;
    }

    /**
     * After it: why its result may not be kept, when one of them is no longer what the plan read; else
     * null. What the compile left in {@code state} goes with it: it is of neither.
     */
    static @Nullable String moved(Map<String, Object> spec, @Nullable Path state) throws IOException {
        Map<String, Object> asked = J.map(spec, KEY);
        if (asked.isEmpty() || find(asked).text().equals(J.str(asked, "text", ""))) return null;
        if (state != null) PathUtil.deleteRecursively(state);
        return "a file the annotation processors read changed while they ran";
    }

    // ---- both ------------------------------------------------------------------------------------

    /** The files {@code asked} is answered by now. */
    static Found find(Map<String, Object> asked) throws IOException {
        Search s = new Search(Path.of(J.str(asked, "member", "")), Path.of(J.str(asked, "workspace", "")));
        for (String id : J.strs(asked, "lookups")) {
            Lookup lookup = LOOKUPS.get(id);
            if (lookup != null) s.lookup(lookup, J.strs(asked, "roots"));
        }
        for (String p : J.strs(asked, "named")) s.named(Path.of(p));
        return new Found(s.text.toString(), s.read, s.absent, s.trees);
    }

    private static boolean outputs(Path member, Path workspace, Path p) {
        return p.startsWith(member.resolve(OutputDirs.TARGET)) || p.startsWith(workspace.resolve(OutputDirs.TARGET));
    }

    /** One search: the files it read, in the order it met them. */
    private static final class Search {
        private final Path member;
        private final Path workspace;
        private final StringBuilder text = new StringBuilder();
        private final Map<Path, String> read = new LinkedHashMap<>();
        private final Set<Path> absent = new TreeSet<>();
        private final Set<Path> trees = new TreeSet<>();

        Search(Path member, Path workspace) {
            this.member = member;
            this.workspace = workspace;
        }

        void lookup(Lookup l, List<String> roots) throws IOException {
            Set<Path> climbed = new HashSet<>();
            for (String r : roots) {
                Path root = Path.of(r);
                if (!written(root)) {
                    // The descriptor's planCache holds the listings of these two already.
                    if (!root.startsWith(member.resolve("src")) && !root.startsWith(member.resolve("test"))) {
                        trees.add(root);
                    }
                    List<Path> below = new ArrayList<>();
                    PathUtil.forEachRegularFile(root, this::written, (f, attrs) -> {
                        if (l.file().equals(f.getFileName().toString())) below.add(f);
                    });
                    below.sort(null);
                    for (Path f : below) config(f);
                }
                for (Path d = root; d != null && climbed.add(d); d = d.getParent()) {
                    String held = config(d.resolve(l.file()));
                    if (held != null && stops(held, l.stop())) break;
                }
            }
        }

        /** Whether {@code dir} is where builds write, which holds no configuration of a person's. */
        private boolean written(Path dir) {
            return outputs(member, workspace, dir);
        }

        /** Reads the configuration {@code file} and what it imports; its text, null when it is not there. */
        private @Nullable String config(Path file) throws IOException {
            Deque<Path> todo = new ArrayDeque<>();
            todo.add(file);
            String own = null;
            while (!todo.isEmpty()) {
                Path f = todo.remove();
                byte[] held = read(f);
                if (held == null || archive(f)) continue;
                String text = new String(held, StandardCharsets.UTF_8);
                if (f.equals(file)) own = text;
                for (String target : imports(text)) {
                    Path p = imported(f, target);
                    if (p != null && !read.containsKey(p)) todo.add(p);
                }
            }
            return own;
        }

        /** The content of {@code f}, kept with its digest; null when it is no file, or none that can be read. */
        private byte @Nullable [] read(Path f) throws IOException {
            if (!Files.isRegularFile(f)) {
                absent.add(f);
                return null;
            }
            byte[] held;
            try {
                held = Files.readAllBytes(f);
            } catch (NoSuchFileException gone) {
                absent.add(f);
                return null;
            }
            String sha = Hashing.sha256Hex(held);
            if (read.put(f, sha) == null) {
                text.append(spelled(f)).append(' ').append(sha).append('\n');
            }
            return held;
        }

        /** A file or directory an option names, all of it. */
        void named(Path p) throws IOException {
            if (!Files.isDirectory(p)) {
                read(p);
                return;
            }
            trees.add(p);
            List<Path> files = new ArrayList<>();
            PathUtil.forEachRegularFile(p, this::written, (f, attrs) -> files.add(f));
            files.sort(null);
            for (Path f : files) read(f);
        }

        /** {@code f} as every checkout spells it; one outside the workspace is told by its content alone. */
        private String spelled(Path f) {
            return f.startsWith(workspace)
                    ? workspace.relativize(f).toString().replace('\\', '/')
                    : "outside the workspace: " + f.getFileName();
        }
    }

    private static boolean archive(Path f) {
        String name = f.getFileName().toString();
        return name.endsWith(".jar") || name.endsWith(".zip");
    }

    private static final Pattern IMPORT = Pattern.compile("(?m)^[\\t ]*import\\s+(.+?)[\\t\\r ]*$");

    /** What the {@code import} lines of a configuration name. */
    static List<String> imports(String text) {
        List<String> out = new ArrayList<>();
        Matcher m = IMPORT.matcher(text);
        while (m.find()) out.add(m.group(1));
        return out;
    }

    /** Whether the configuration's last word on {@code key} is true. */
    static boolean stops(String text, String key) {
        boolean stops = false;
        for (String line : text.split("\\R")) {
            String l = line.strip();
            int eq = l.indexOf('=');
            if (eq > 0 && l.substring(0, eq).strip().equalsIgnoreCase(key)) {
                stops = Boolean.parseBoolean(l.substring(eq + 1).strip());
            } else if (l.startsWith("clear")
                    && l.substring("clear".length()).strip().equalsIgnoreCase(key)) {
                stops = false;
            }
        }
        return stops;
    }

    private static final Pattern VARIABLE = Pattern.compile("<(.+?)>");

    /** {@code path} with the value of each {@code <VARIABLE>} that is set, as this process, the processor's, has it. */
    static String expanded(String path) {
        return VARIABLE.matcher(path).replaceAll(v -> {
            String value = ProcessEnv.get(v.group(1));
            return Matcher.quoteReplacement(value == null ? v.group() : value);
        });
    }

    /** The file an import of {@code target} in {@code from} reads: an archive whole for an entry of it; null when it names none. */
    static @Nullable Path imported(Path from, String target) {
        int entry = target.indexOf('!');
        String name = entry < 0 ? target : target.substring(0, entry);
        String path = name.startsWith("~")
                ? System.getProperty("user.home", "~") + expanded(name.substring(1))
                : expanded(name);
        try {
            return from.resolveSibling(path).normalize();
        } catch (InvalidPathException notOne) {
            return null;
        }
    }
}
