// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.EnvValues;
import cc.jumpkick.config.StampedMemo;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.StatIdentity;
import cc.jumpkick.java.compiler.References;
import cc.jumpkick.jsonl.JsonFields;
import cc.jumpkick.jsonl.MiniJson;
import com.sun.source.tree.LineMap;
import com.sun.source.util.JavacTask;
import java.io.BufferedReader;
import java.io.BufferedWriter;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStreamWriter;
import java.io.Writer;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.OpenOption;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.nio.file.StandardOpenOption;
import java.util.ArrayList;
import java.util.Collection;
import java.util.HashMap;
import java.util.HashSet;
import java.util.IdentityHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Properties;
import java.util.Set;
import java.util.TreeMap;
import java.util.concurrent.ConcurrentHashMap;
import java.util.jar.JarFile;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import java.util.zip.ZipEntry;
import javax.lang.model.element.Element;
import org.jspecify.annotations.Nullable;

/**
 * The exact graph facts of a Java compile, read inside the compile the build already runs: jk's
 * javac listener ({@link References}, the reference index the old engine's rename reads) tells
 * every name it attributes, and this turns each into a graph fact in jkd's model (jkd's
 * {@code internal/graph}, {@code fragment.schema.json}): one fragment per source, one JSON object
 * per line, in the compile's {@code graph} output (report format {@code jk:graph}).
 *
 * <p>Ids are SCIP-shaped and those of jkd's syntactic Java tier ({@code internal/graph/extract/ids}):
 * {@code java <manager> <package> <version> a/b/Outer#Inner#member}. A workspace symbol (declared in
 * a source of this compile or in a sibling's classes) has empty package fields, as the syntactic
 * tier writes them; a library symbol names its artifact ({@code maven g:a v} from the jar's
 * {@code pom.properties}, else {@code jar <file name>}; {@code jdk <module>} for the platform). A
 * method's disambiguator is its erased parameter types ({@code int,String[]}; qualified when two
 * overloads of one name would otherwise read the same), a constructor is {@code `<init>`(…)}.
 * Anonymous and local classes, their members and every local are local symbols of their file.
 *
 * <p>Relations: {@code call} (a method, a constructor at {@code new}, {@code this(…)} and {@code
 * super(…)}, a method reference), {@code read} and {@code write} (fields and locals), {@code type}
 * (a type name), {@code import}, {@code inherits} and {@code implements} (the supertype clause of a
 * declaration; an interface's {@code extends} is {@code inherits}), {@code overrides} (from a method
 * to every method of a supertype it overrides, transitively, except {@link Object}'s), {@code
 * reference} with context {@code annotation} (an annotation's type) or {@code doc} (a Javadoc
 * link). Every span is the name's own, from javac's positions.
 */
final class GraphFacts implements References.NamesFactory {

    /** Changes whenever the facts written for some source change. */
    static final String VERSION = "3";

    static final String EXTRACTOR = "javac";

    /** The report format jkd reads graph fragments in (protocol.ReportGraph). */
    static final String FORMAT = "jk:graph";

    static final GraphFacts INSTANCE = new GraphFacts();

    /** A compile action's report of its facts. */
    static final Map<String, Object> REPORT = J.obj("output", "graph", "format", FORMAT);

    /** A compile action's facts output, at {@code path}. */
    static Map<String, Object> output(String path) {
        return J.obj("name", "graph", "path", path, "kind", "file");
    }

    /** The compiles that asked for facts, by class output, with what they have collected. */
    private final Map<Path, Collected> open = new ConcurrentHashMap<>();

    private GraphFacts() {}

    /** Turns the hook on for this JVM: called once by the compiler worker. */
    static void install() {
        References.readNamesWith(INSTANCE);
    }

    /**
     * Starts collecting the facts of the compiles writing {@code classOutput}; {@code libraries}
     * are the classpath entries that are packages, not a sibling's outputs (their symbols name the
     * artifact).
     */
    static Collected begin(Path classOutput, Path memberDir, Collection<Path> libraries) {
        Collected c = new Collected(memberDir, libraries);
        INSTANCE.open.put(classOutput.toAbsolutePath().normalize(), c);
        return c;
    }

    /** Stops collecting for {@code classOutput}. */
    static void end(Path classOutput) {
        INSTANCE.open.remove(classOutput.toAbsolutePath().normalize());
    }

    @Override
    public References.@Nullable Names open(JavacTask task, Path classOutput) {
        Collected c = open.get(classOutput.toAbsolutePath().normalize());
        return c == null ? null : new JavacGraphNames(task, c);
    }

    // ---- what a compile collected --------------------------------------------------------

    /** Every source's facts of one compile (several javac runs for one output: the last wins). */
    static final class Collected {
        final Path memberDir;
        final Set<Path> libraries = new HashSet<>();
        final Map<Path, FileFacts> files = new ConcurrentHashMap<>();

        Collected(Path memberDir, Collection<Path> libraries) {
            this.memberDir = memberDir.toAbsolutePath().normalize();
            for (Path p : libraries) this.libraries.add(p.toAbsolutePath().normalize());
        }
    }

    /** One source's facts: a symbol table and the JSON of its declarations and references. */
    static final class FileFacts {
        final Path source;
        final String text;
        final LineMap lines;
        final List<String> symbols = new ArrayList<>();
        final Map<String, Integer> symbolIds = new HashMap<>();
        final Set<String> decls = new LinkedHashSet<>();
        final Set<String> refs = new LinkedHashSet<>();
        final Map<Element, String> locals = new IdentityHashMap<>();
        int nextLocal;

        FileFacts(Path source, String text, LineMap lines) {
            this.source = source;
            this.text = text;
            this.lines = lines;
        }

        int sym(String s) {
            Integer id = symbolIds.get(s);
            if (id == null) {
                id = symbols.size();
                symbols.add(s);
                symbolIds.put(s, id);
            }
            return id;
        }

        String local(Element el) {
            return locals.computeIfAbsent(el, k -> "local " + (nextLocal++));
        }

        /** [line, col, endCol] or [line, col, endLine, endCol]: 1-based, columns in UTF-8 bytes. */
        String span(int start, int end) {
            if (start < 0 || end < start || end > text.length()) return "[0]";
            int l1 = (int) lines.getLineNumber(start);
            int c1 = byteCol(l1, start);
            int l2 = (int) lines.getLineNumber(end);
            int c2 = byteCol(l2, end);
            return l1 == l2 ? "[" + l1 + "," + c1 + "," + c2 + "]" : "[" + l1 + "," + c1 + "," + l2 + "," + c2 + "]";
        }

        private int byteCol(int line, int pos) {
            int from = (int) lines.getStartPosition(line);
            int n = 1;
            for (int i = from; i < pos; i++) {
                char ch = text.charAt(i);
                if (ch < 0x80) n += 1;
                else if (ch < 0x800) n += 2;
                else if (Character.isHighSurrogate(ch)) {
                    n += 4;
                    i++;
                } else n += 3;
            }
            return n;
        }

        /** Appends this file's fragment, one line of JSON ({@code path} member-relative), to {@code out}. */
        void fragment(Appendable out, String path, String digest) throws IOException {
            out.append(head(EXTRACTOR, VERSION, path, digest)
                    .array("symbols", symbols)
                    .token("decls", tokens(decls))
                    .token("refs", tokens(refs))
                    .finish());
        }
    }

    // ---- library artifacts -----------------------------------------------------------------

    /** The package fields of a library jar: maven coordinates from its pom.properties, else its name. */
    static final class Artifacts {
        /**
         * By path, while the file there is the one read: a local jar or a repository's snapshot is
         * replaced in place. Not by a {@code FileStamp}, which remembers nothing of a jar just
         * downloaded: every type of a cold compile asks again.
         */
        private static final StampedMemo<Path, StatIdentity, String[]> KNOWN = StampedMemo.bounded(4_096);

        static String[] of(Path jar) {
            StatIdentity now;
            try {
                now = StatIdentity.of(jar);
            } catch (IOException e) {
                return byName(jar);
            }
            return KNOWN.get(jar, now, () -> read(jar));
        }

        private static String[] read(Path jar) {
            try (JarFile jf = new JarFile(jar.toFile())) {
                String[] found = null;
                for (var en = jf.entries(); en.hasMoreElements(); ) {
                    ZipEntry e = en.nextElement();
                    String n = e.getName();
                    if (n.startsWith("META-INF/maven/") && n.endsWith("/pom.properties")) {
                        if (found != null) return byName(jar); // a shaded jar: several
                        Properties p = new Properties();
                        try (InputStream in = jf.getInputStream(e)) {
                            p.load(in);
                        }
                        String g = p.getProperty("groupId", "");
                        String a = p.getProperty("artifactId", "");
                        String v = p.getProperty("version", "");
                        if (g.isEmpty() || a.isEmpty()) return byName(jar);
                        found = new String[] {"maven", g + ":" + a, v};
                    }
                }
                return found != null ? found : byName(jar);
            } catch (IOException | RuntimeException e) {
                return byName(jar);
            }
        }

        private static String[] byName(Path jar) {
            Path f = jar.getFileName();
            return new String[] {"jar", f == null ? "" : f.toString(), ""};
        }
    }

    // ---- the fragment output -----------------------------------------------------------------

    private static final Pattern HEAD = Pattern.compile(
            "^\\{\"unit\":\"((?:[^\"\\\\]|\\\\.)*)\",\"tier\":\"exact\",\"extractor\":\"javac\",\"version\":\"([^\"]*)\",\"files\":\\[\\{\"path\":\"(?:[^\"\\\\]|\\\\.)*\",\"digest\":\"(sha256:[0-9a-f]+)\"");

    /** A line's unit, version and digest; null for a line not in this writer's form. */
    static @Nullable String[] head(String line) {
        Matcher m = HEAD.matcher(line);
        return m.find() ? new String[] {unescape(m.group(1)), m.group(2), m.group(3)} : null;
    }

    /**
     * Writes the facts of every current source to {@code to}: this compile's for the sources it
     * compiled, the last compile's ({@code previous}, the report jkd handed it) for those it did not,
     * each only while it describes the source as it is. Returns how many sources have facts. The
     * worker writes them to the report's {@link #part} and publishes it whole ({@link #publish}).
     */
    static int write(Collected c, List<Path> sources, @Nullable Path previous, Path to, OpenOption... how)
            throws IOException {
        // Streamed in source order, a fragment at a time: one report held whole (a builder inflated
        // to UTF-16 by any non-Latin-1 character, its string, its bytes) was most of what the facts
        // allocated, and a peak of several hundred MiB in the compiler when large members ended
        // together.
        TreeMap<String, Path> byRel = new TreeMap<>();
        for (Path s : sources) {
            Path abs = s.toAbsolutePath().normalize();
            byRel.put(relative(c.memberDir, abs), abs);
        }
        Map<String, String> kept = new HashMap<>();
        if (previous != null && Files.isRegularFile(previous)) {
            // Only the lines of sources this compile did not read: the others are written afresh.
            try (BufferedReader r = Files.newBufferedReader(previous, StandardCharsets.UTF_8)) {
                for (String line; (line = r.readLine()) != null; ) {
                    String[] h = head(line);
                    if (h == null || !VERSION.equals(h[1])) continue;
                    Path abs = byRel.get(h[0]);
                    if (abs != null && !c.files.containsKey(abs)) kept.put(h[0], line);
                }
            }
        }
        if (to.getParent() != null) Files.createDirectories(to.getParent());
        int written = 0;
        try (Writer out = new BufferedWriter(
                new OutputStreamWriter(Files.newOutputStream(to, how), StandardCharsets.UTF_8), 1 << 16)) {
            for (Map.Entry<String, Path> e : byRel.entrySet()) {
                String rel = e.getKey();
                Path abs = e.getValue();
                byte[] bytes;
                try {
                    bytes = Files.readAllBytes(abs);
                } catch (IOException gone) {
                    continue;
                }
                String digest = "sha256:" + Hashing.sha256Hex(bytes);
                FileFacts ff = c.files.get(abs);
                if (ff != null) {
                    // The text javac read must be the file as it is now, or the spans are of other text.
                    if (!new String(bytes, StandardCharsets.UTF_8).equals(ff.text)) continue;
                    ff.fragment(out, rel, digest);
                    out.write('\n');
                    written++;
                    continue;
                }
                String old = kept.get(rel);
                String[] h = old == null ? null : head(old);
                if (h != null && h[2].equals(digest)) {
                    out.write(old);
                    out.write('\n');
                    written++;
                }
            }
        }
        return written;
    }

    /**
     * Where a compile writes its report before it is published: beside the {@code graph} output,
     * which no reader takes from until {@link #publish} moves the whole report there.
     */
    static Path part(Path output) {
        return output.resolveSibling(output.getFileName() + ".part");
    }

    /**
     * Publishes a passed compile's report at {@code output} in one move: its {@link #part}, javac's
     * facts and the other languages' appended after them, or an empty report when none was written.
     * A reader of the output sees the last report or this one whole, never javac's facts alone.
     */
    static void publish(Path output) throws IOException {
        Path part = part(output);
        if (!Files.exists(part)) {
            if (part.getParent() != null) Files.createDirectories(part.getParent());
            Files.write(part, new byte[0]);
        }
        AtomicWrites.moveInto(part, output);
    }

    /** {@code source} relative to {@code dir}, slash-separated ({@code ../} where it is outside). */
    static String relative(Path dir, Path source) {
        return dir.relativize(source).toString().replace('\\', '/');
    }

    // ---- JSON ------------------------------------------------------------------------------

    /**
     * A fragment's opening fields, which {@link #head(String)} reads back: its unit, exact tier,
     * extractor and version, and its one file with the digest its facts describe.
     */
    static JsonFields head(String extractor, String version, String path, String digest) {
        String file = JsonFields.object()
                .string("path", path)
                .string("digest", digest)
                .string("kind", "code")
                .finish();
        return JsonFields.object()
                .string("unit", path)
                .string("tier", "exact")
                .string("extractor", extractor)
                .string("version", version)
                .token("files", "[" + file + "]");
    }

    /** A JSON array of values already in wire form (each fact's object). */
    static String tokens(Collection<String> values) {
        return "[" + String.join(",", values) + "]";
    }

    private static String unescape(String s) {
        return s.indexOf('\\') < 0 ? s : String.valueOf(MiniJson.parse("\"" + s + "\""));
    }

    /** Namespaces of a dotted package: "a/b/c/". */
    static String namespaces(String pkg) {
        if (pkg.isEmpty()) return "";
        StringBuilder b = new StringBuilder();
        for (String seg : pkg.split("\\.")) b.append(name(seg)).append('/');
        return b.toString();
    }

    /** A descriptor name as SCIP writes it: bare when simple, else in backticks. */
    static String name(String n) {
        boolean simple = !n.isEmpty();
        for (int i = 0; i < n.length() && simple; i++) {
            char c = n.charAt(i);
            simple = c == '_'
                    || c == '+'
                    || c == '-'
                    || c == '$'
                    || c >= 'a' && c <= 'z'
                    || c >= 'A' && c <= 'Z'
                    || c >= '0' && c <= '9';
        }
        return simple ? n : "`" + n.replace("`", "``") + "`";
    }

    /** A package field: "." when empty, spaces doubled. */
    static String field(String f) {
        return f.isEmpty() ? "." : f.replace(" ", "  ");
    }

    // ---- the compile worker's hook -----------------------------------------------------------

    /** {@code JK_GRAPH_FACTS=0}: no facts are read (each report is empty), to measure their cost against. */
    static final boolean OFF =
            !EnvValues.parseBool(ProcessEnv.get("JK_GRAPH_FACTS")).orElse(true);

    /**
     * Takes the report jkd laid at the {@code graph} output before an incremental compile (its last
     * run's, kept in jk's cache) out of the output's path, so this run's report is only what it
     * writes: moved beside it when {@code incremental}, removed otherwise. Returns where it went
     * (absent when jkd laid none), or null when the action wants no facts or the compile is not
     * incremental. The caller deletes it when the compile ends. A {@link #part} a run before left
     * unpublished goes too.
     */
    static @Nullable Path takePrevious(PackWorkerMain.Exec x, boolean incremental) throws IOException {
        Path output = x.optionalOutput("graph");
        if (output == null) return null;
        Files.deleteIfExists(part(output));
        Path previous = output.resolveSibling(output.getFileName() + ".previous");
        Files.deleteIfExists(previous);
        if (incremental && Files.isRegularFile(output)) {
            Files.move(output, previous, StandardCopyOption.REPLACE_EXISTING);
        } else {
            Files.deleteIfExists(output);
        }
        return incremental ? previous : null;
    }

    /**
     * One compile's facts, for the worker: opened before the compile when the action declares a
     * {@code graph} output, written after it passed, closed in every case.
     */
    static final class Session implements AutoCloseable {
        private final Path work;
        private final Collected collected;
        private final @Nullable Path previous;
        private final Path output;
        private final OpenOption[] how;

        private Session(Path work, Collected collected, @Nullable Path previous, Path output, OpenOption... how) {
            this.how = how;
            this.work = work;
            this.collected = collected;
            this.previous = previous;
            this.output = output;
        }

        /**
         * Starts collecting for a compile into {@code work}; null when the action wants no facts.
         * An incremental compile whose last report ({@code previous}, from {@link #takePrevious})
         * is missing or of another version is made full (its Zinc state {@code zincDir} removed): it
         * would leave the sources it skips without facts.
         */
        static @Nullable Session open(PackWorkerMain.Exec x, Path work, @Nullable Path previous, @Nullable Path zincDir)
                throws IOException {
            Path output = x.optionalOutput("graph");
            if (output == null) return null;
            // What the facts cost is measured against this: the report is empty (publish), the compile as before.
            if (OFF) return null;
            if (zincDir != null && Files.isDirectory(zincDir) && !covers(previous)) {
                PathUtil.deleteRecursively(zincDir);
            }
            List<Path> libraries = new ArrayList<>();
            for (Map<String, Object> in : J.maps(x.params, "inputs")) {
                // A package jkd fetched comes with its digest; a sibling's output does not.
                if ("classpath".equals(J.str(in, "role")) && J.str(in, "digest") != null) {
                    libraries.add(Path.of(J.str(in, "path", "")));
                }
            }
            return new Session(work, begin(work, x.cwd(), libraries), previous, output);
        }

        /**
         * As {@link #open}, for a compile whose facts join those its action's report already has: a
         * {@code [java.multi-release]} entry's, always whole.
         */
        static @Nullable Session beside(PackWorkerMain.Exec x, Path work) throws IOException {
            Session s = open(x, work, null, null);
            return s == null
                    ? null
                    : new Session(
                            work, s.collected, null, s.output, StandardOpenOption.CREATE, StandardOpenOption.APPEND);
        }

        /**
         * The compile passed: writes the facts of {@code sources} to the report's {@link #part},
         * which the worker publishes once the other languages' facts are in it. A failure loses
         * the facts, not the compile.
         */
        void passed(List<Path> sources) {
            Path part = part(output);
            try {
                write(collected, sources, previous, part, how);
            } catch (IOException | RuntimeException e) {
                Log.warn("pack-host: the graph facts were not written: " + e);
                try {
                    Files.deleteIfExists(part);
                } catch (IOException ignored) {
                    // a disk that refuses this refuses the publish too, and fails the compile there
                }
            }
        }

        @Override
        public void close() {
            end(work);
        }
    }

    /**
     * Whether the last report is there and its every line of this writer is of its version (the
     * lines of the other languages' facts, appended after them, are not this writer's).
     */
    static boolean covers(@Nullable Path previous) {
        if (previous == null || !Files.isRegularFile(previous)) return false;
        try (BufferedReader r = Files.newBufferedReader(previous, StandardCharsets.UTF_8)) {
            for (String line; (line = r.readLine()) != null; ) {
                if (!line.contains("\"extractor\":\"" + EXTRACTOR + "\"")) continue;
                String[] h = head(line);
                if (h == null || !VERSION.equals(h[1])) return false;
            }
        } catch (IOException unreadable) {
            return false;
        }
        return true;
    }
}
