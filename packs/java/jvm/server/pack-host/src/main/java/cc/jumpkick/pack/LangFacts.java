// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.time.Clock;
import java.io.BufferedWriter;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStreamWriter;
import java.io.Writer;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.FileSystem;
import java.nio.file.FileSystems;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collection;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.jar.JarFile;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import java.util.zip.ZipEntry;
import org.jspecify.annotations.Nullable;
import org.objectweb.asm.ClassReader;
import org.objectweb.asm.Handle;
import org.objectweb.asm.Opcodes;
import org.objectweb.asm.Type;
import org.objectweb.asm.tree.AbstractInsnNode;
import org.objectweb.asm.tree.AnnotationNode;
import org.objectweb.asm.tree.ClassNode;
import org.objectweb.asm.tree.FieldInsnNode;
import org.objectweb.asm.tree.FieldNode;
import org.objectweb.asm.tree.InnerClassNode;
import org.objectweb.asm.tree.InvokeDynamicInsnNode;
import org.objectweb.asm.tree.LdcInsnNode;
import org.objectweb.asm.tree.LineNumberNode;
import org.objectweb.asm.tree.MethodInsnNode;
import org.objectweb.asm.tree.MethodNode;
import org.objectweb.asm.tree.TypeInsnNode;

/**
 * The exact graph facts of a member's Kotlin and Groovy sources, read from the classes their
 * compile wrote, as the Java-only jk's graph read them ({@code JvmFacts} in jk's graph plugin: the
 * compiler bound every call, so the target is a fact). They go into the member's javac compile
 * report beside Java's ({@link GraphFacts}), in the same model and with the same ids: a symbol is
 * named by its JVM class and member as javac names it when it reads that class, so a use binds
 * across Java, Kotlin and Groovy in every direction.
 *
 * <p>Class files give each instruction's line, not its column. A fact's span is its name's token on
 * that line of the source (comments and string text masked, a Kotlin string template's code kept):
 * a call of {@code register} is the next {@code register} token on its line. An instruction whose
 * name no token spells there is the compiler's own (a null check, a string concatenation, an
 * iterator) and gives no fact. Declarations are found the same way from the source text: a
 * function's {@code fun} line before its first instruction, a property's {@code val} or {@code
 * var}, a type's {@code class}, {@code object} or {@code interface}.
 *
 * <p>What the compiler did not bind is not claimed as bound. Groovy's dynamic calls ({@code
 * invokedynamic} through Groovy's {@code IndyInterface}) name a method, not its owner: on a class
 * the compiler saw as the receiver it is graded inferred (ambiguous over overloads); with no known
 * receiver it is a name mention the linker grades. A {@code @CompileStatic} call is bound, as
 * Kotlin's are.
 *
 * <p>Not read: calls of inline functions (kotlinc copies their bodies; the call leaves only a
 * marker), Kotlin's operator conventions ({@code a[i]}, {@code a + b}) and delegated properties,
 * Groovy's legacy call-site arrays (pre-indy), dynamic property access. Those uses are missing
 * from answers, as they were from the Java-only jk's.
 */
final class LangFacts {

    private LangFacts() {}

    /** Changes whenever the facts written for some source change. */
    static final String VERSION = "1";

    static final String EXTRACTOR = "jvm-classes";

    /** The role of the Kotlin and Groovy sources in the member's javac compile: read for facts only. */
    static final String ROLE_SOURCE = "lang-source";

    private static final String METADATA = "Lkotlin/Metadata;";

    /** Annotations a compiler writes for itself: not the author's. */
    private static final List<String> COMPILER_ANNOTATIONS = List.of(
            "Lkotlin/Metadata;",
            "Lkotlin/jvm/internal/",
            "Lorg/jetbrains/annotations/",
            "Lgroovy/transform/Generated;",
            "Lgroovy/transform/Internal;",
            "Lorg/codehaus/groovy/");

    /** Owners whose members only a compiler calls. */
    private static final List<String> COMPILER_OWNERS = List.of(
            "kotlin/jvm/internal/",
            "org/codehaus/groovy/runtime/",
            "org/codehaus/groovy/vmplugin/",
            "groovy/lang/GroovyObject",
            "groovy/lang/MetaClass",
            "org/codehaus/groovy/reflection/");

    private static final Set<String> KOTLIN_TYPE_WORDS =
            Set.of("class", "interface", "object", "trait", "enum", "record");

    private static final Pattern PACKAGE = Pattern.compile("(?m)^\\s*package\\s+([\\w.]+)");

    private static final Pattern IMPORT =
            Pattern.compile("(?m)^[ \\t]*import\\s+(static\\s+)?([\\w.]+)(?:\\.\\*)?(?:\\s+as\\s+\\w+)?\\s*;?");

    private static final Pattern LAMBDA = Pattern.compile("^lambda\\$(.+?)\\$\\d+$|^(.+?)\\$lambda\\$\\d+$");

    private static final Pattern GROOVY_CLOSURE = Pattern.compile("^_(.+?)_closure\\d+$");

    // ---- entry ---------------------------------------------------------------------------------

    /**
     * Appends the facts of {@code sources} (Kotlin or Groovy, member-relative paths written) read
     * from {@code classDirs} to the compile's graph report {@code output}; {@code lookup} is where
     * the classes they use are read from (outputs and the classpath), {@code libraries} the
     * classpath entries that are packages. A failure loses the facts, not the compile.
     */
    static void append(
            Path output,
            Path memberDir,
            List<Path> sources,
            List<Path> classDirs,
            List<Path> lookup,
            Collection<Path> libraries) {
        if (GraphFacts.OFF) return;
        if (sources.isEmpty()) {
            Log.warn("pack-host: no Kotlin or Groovy sources reached the compile for their facts (" + classDirs + ")");
            return;
        }
        long t0 = Clock.SYSTEM.nanos();
        try (Classes classes = new Classes(classDirs, lookup, libraries)) {
            Map<String, String> lines = facts(memberDir, sources, classDirs, classes);
            if (output.getParent() != null) Files.createDirectories(output.getParent());
            try (Writer out = new BufferedWriter(new OutputStreamWriter(
                    Files.newOutputStream(output, StandardOpenOption.CREATE, StandardOpenOption.APPEND),
                    StandardCharsets.UTF_8))) {
                for (String line : lines.values()) {
                    out.write(line);
                    out.write('\n');
                }
            }
            Log.debug("pack-host: " + lines.size() + " Kotlin/Groovy sources with facts in "
                    + (Clock.SYSTEM.nanos() - t0) / 1_000_000 + " ms");
        } catch (IOException | RuntimeException e) {
            Log.warn("pack-host: the Kotlin and Groovy graph facts were not written: " + e);
        }
    }

    /** Each source's fragment line, by member-relative path. */
    static Map<String, String> facts(Path memberDir, List<Path> sources, List<Path> classDirs, Classes classes)
            throws IOException {
        Path base = memberDir.toAbsolutePath().normalize();
        Map<String, List<Src>> byName = new HashMap<>();
        TreeMap<String, Src> byRel = new TreeMap<>();
        for (Path s : sources) {
            Path abs = s.toAbsolutePath().normalize();
            byte[] bytes;
            try {
                bytes = Files.readAllBytes(abs);
            } catch (IOException gone) {
                continue;
            }
            String rel = GraphFacts.relative(base, abs);
            Src src = new Src(rel, new String(bytes, StandardCharsets.UTF_8), "sha256:" + Hashing.sha256Hex(bytes));
            byRel.put(rel, src);
            byName.computeIfAbsent(abs.getFileName().toString(), k -> new ArrayList<>())
                    .add(src);
        }
        // Every class the compile wrote, with its source.
        List<ClassNode> nodes = new ArrayList<>();
        for (Path dir : classDirs) {
            if (!Files.isDirectory(dir)) continue;
            PathUtil.forEachRegularFile(dir, (f, attrs) -> {
                if (!f.toString().endsWith(".class")) return;
                try (InputStream in = Files.newInputStream(f)) {
                    ClassNode cn = new ClassNode();
                    new ClassReader(in).accept(cn, ClassReader.SKIP_FRAMES);
                    nodes.add(cn);
                } catch (IOException | RuntimeException unreadable) {
                    // a class we cannot read gives no facts
                }
            });
        }
        nodes.sort((a, b) -> a.name.compareTo(b.name));
        for (ClassNode cn : nodes) classes.learn(cn);
        for (ClassNode cn : nodes) {
            if (cn.sourceFile == null) continue;
            List<Src> named = byName.get(cn.sourceFile);
            if (named == null) continue;
            String pkg = cn.name.contains("/")
                    ? cn.name.substring(0, cn.name.lastIndexOf('/')).replace('/', '.')
                    : "";
            Src src = null;
            for (Src s : named) {
                if (s.pkg.equals(pkg)) {
                    src = s;
                    break;
                }
            }
            if (src != null) src.classes.add(cn);
        }
        Map<String, String> out = new LinkedHashMap<>();
        for (Src src : byRel.values()) {
            try {
                new Reader(src, classes).read();
                out.put(src.rel, src.fragment());
            } catch (RuntimeException e) {
                Log.warn("pack-host: no graph facts for " + src.rel, e);
            }
        }
        return out;
    }

    // ---- one source ----------------------------------------------------------------------------

    /** One Kotlin or Groovy source: its text, tokens, classes and the facts built for it. */
    static final class Src {
        final String rel;
        final String text;
        final String digest;
        final String pkg;
        final boolean kotlin;
        final String code; // text with comments and string text blanked
        final int[] lineStarts;
        final List<Tok> toks = new ArrayList<>();
        final Map<Integer, List<Tok>> byLine = new HashMap<>();
        final List<ClassNode> classes = new ArrayList<>();
        final List<String> symbols = new ArrayList<>();
        final Map<String, Integer> symbolIds = new HashMap<>();
        final Set<String> decls = new LinkedHashSet<>();
        final Set<String> refs = new LinkedHashSet<>();
        final Set<String> mentions = new LinkedHashSet<>();
        final Set<Tok> claimed = new HashSet<>();
        final Map<String, Integer> cursor = new HashMap<>();

        Src(String rel, String text, String digest) {
            this.rel = rel;
            this.text = text;
            this.digest = digest;
            this.kotlin = rel.endsWith(".kt") || rel.endsWith(".kts");
            this.code = mask(text, kotlin);
            Matcher m = PACKAGE.matcher(code);
            this.pkg = m.find() ? m.group(1) : "";
            List<Integer> starts = new ArrayList<>();
            starts.add(0);
            for (int i = 0; i < text.length(); i++) if (text.charAt(i) == '\n') starts.add(i + 1);
            lineStarts = starts.stream().mapToInt(Integer::intValue).toArray();
            tokenize();
        }

        int lines() {
            return lineStarts.length;
        }

        int lineOf(int offset) {
            int lo = 0;
            int hi = lineStarts.length - 1;
            while (lo < hi) {
                int mid = (lo + hi + 1) >>> 1;
                if (lineStarts[mid] <= offset) lo = mid;
                else hi = mid - 1;
            }
            return lo + 1;
        }

        private void tokenize() {
            int n = code.length();
            for (int i = 0; i < n; ) {
                char c = code.charAt(i);
                if (Character.isJavaIdentifierStart(c)) {
                    int j = i + 1;
                    while (j < n && Character.isJavaIdentifierPart(code.charAt(j))) j++;
                    Tok t = new Tok(code.substring(i, j), i, j, lineOf(i), toks.size());
                    toks.add(t);
                    byLine.computeIfAbsent(t.line, k -> new ArrayList<>()).add(t);
                    i = j;
                } else if (c == '`' && kotlin) {
                    int j = code.indexOf('`', i + 1);
                    int nl = code.indexOf('\n', i + 1);
                    if (j < 0 || (nl >= 0 && nl < j)) {
                        i++;
                        continue;
                    }
                    Tok t = new Tok(code.substring(i + 1, j), i + 1, j, lineOf(i), toks.size());
                    toks.add(t);
                    byLine.computeIfAbsent(t.line, k -> new ArrayList<>()).add(t);
                    i = j + 1;
                } else {
                    i++;
                }
            }
        }

        @Nullable
        Tok prev(Tok t) {
            return t.index > 0 ? toks.get(t.index - 1) : null;
        }

        @Nullable
        Tok next(Tok t) {
            return t.index + 1 < toks.size() ? toks.get(t.index + 1) : null;
        }

        /** The first character after {@code offset} that is not white space, or 0. */
        char after(int offset) {
            for (int i = offset; i < code.length(); i++) {
                char c = code.charAt(i);
                if (!Character.isWhitespace(c)) return c;
            }
            return 0;
        }

        /** The last character before {@code offset} that is not white space, or 0. */
        char before(int offset) {
            for (int i = offset - 1; i >= 0; i--) {
                char c = code.charAt(i);
                if (!Character.isWhitespace(c)) return c;
            }
            return 0;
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

        /** [line, col, endCol] or [line, col, endLine, endCol]: 1-based, columns in UTF-8 bytes. */
        String span(int start, int end) {
            int l1 = lineOf(start);
            int l2 = lineOf(Math.max(start, end));
            int c1 = byteCol(l1, start);
            int c2 = byteCol(l2, end);
            return l1 == l2 ? "[" + l1 + "," + c1 + "," + c2 + "]" : "[" + l1 + "," + c1 + "," + l2 + "," + c2 + "]";
        }

        private int byteCol(int line, int pos) {
            int from = lineStarts[line - 1];
            int n = 1;
            for (int i = from; i < pos && i < text.length(); i++) {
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

        String fragment() {
            StringBuilder out = new StringBuilder(256 + 64 * (decls.size() + refs.size()));
            out.append("{\"unit\":").append(GraphFacts.q(rel));
            out.append(",\"tier\":\"exact\",\"extractor\":\"")
                    .append(EXTRACTOR)
                    .append("\",\"version\":\"")
                    .append(VERSION);
            out.append("\",\"files\":[{\"path\":").append(GraphFacts.q(rel));
            out.append(",\"digest\":\"").append(digest).append("\",\"kind\":\"code\"}],\"symbols\":[");
            for (int i = 0; i < symbols.size(); i++) {
                if (i > 0) out.append(',');
                out.append(GraphFacts.q(symbols.get(i)));
            }
            out.append("],\"decls\":[").append(String.join(",", decls));
            out.append("],\"refs\":[").append(String.join(",", refs));
            out.append("],\"mentions\":[").append(String.join(",", mentions));
            return out.append("]}").toString();
        }
    }

    /** An identifier in a source's code. */
    record Tok(String text, int start, int end, int line, int index) {}

    /**
     * {@code text} with comments and string literal text blanked to spaces (newlines kept, so
     * offsets and lines hold), the code inside a template ({@code ${…}}, Kotlin and Groovy) kept.
     */
    static String mask(String text, boolean kotlin) {
        char[] out = text.toCharArray();
        int n = out.length;
        ArrayDeque<int[]> stack = new ArrayDeque<>(); // open templates: {brace depth, quote kind}
        int i = 0;
        int depth = 0;
        // quote: 0 code, 1 "..." , 2 """...""", 3 '...'
        int quote = 0;
        while (i < n) {
            char c = text.charAt(i);
            if (quote == 0) {
                if (c == '/' && i + 1 < n && text.charAt(i + 1) == '/') {
                    while (i < n && text.charAt(i) != '\n') out[i++] = ' ';
                    continue;
                }
                if (c == '/' && i + 1 < n && text.charAt(i + 1) == '*') {
                    int nest = 0;
                    while (i < n) {
                        if (text.startsWith("/*", i)) {
                            nest++;
                            blank(out, i, i + 2);
                            i += 2;
                            if (!kotlin) nest = 1;
                            continue;
                        }
                        if (text.startsWith("*/", i)) {
                            nest--;
                            blank(out, i, i + 2);
                            i += 2;
                            if (nest <= 0) break;
                            continue;
                        }
                        if (out[i] != '\n') out[i] = ' ';
                        i++;
                    }
                    continue;
                }
                if (c == '"') {
                    quote = text.startsWith("\"\"\"", i) ? 2 : 1;
                    i += quote == 2 ? 3 : 1;
                    continue;
                }
                if (c == '\'') {
                    quote = 3;
                    if (!kotlin && text.startsWith("'''", i)) {
                        quote = 4;
                        i += 3;
                        continue;
                    }
                    i++;
                    continue;
                }
                if (c == '{') depth++;
                if (c == '}') {
                    if (!stack.isEmpty() && stack.peek()[0] == depth) {
                        quote = stack.pop()[1];
                        i++;
                        continue;
                    }
                    depth--;
                }
                i++;
                continue;
            }
            // inside a string
            if (c == '\\' && quote != 2) {
                blank(out, i, Math.min(n, i + 2));
                i += 2;
                continue;
            }
            boolean templates = quote == 1 || quote == 2 || (!kotlin && quote == 1);
            if (templates && c == '$' && i + 1 < n && text.charAt(i + 1) == '{') {
                stack.push(new int[] {depth, quote});
                quote = 0;
                i += 2;
                continue;
            }
            if (templates && c == '$' && i + 1 < n && Character.isJavaIdentifierStart(text.charAt(i + 1))) {
                // $name: a reference kept as code
                int j = i + 1;
                while (j < n && Character.isJavaIdentifierPart(text.charAt(j)) && text.charAt(j) != '$') j++;
                out[i] = ' ';
                i = j;
                continue;
            }
            if (quote == 1 && c == '"' || quote == 3 && c == '\'') {
                quote = 0;
                i++;
                continue;
            }
            if (quote == 2 && text.startsWith("\"\"\"", i)) {
                quote = 0;
                i += 3;
                continue;
            }
            if (quote == 4 && text.startsWith("'''", i)) {
                quote = 0;
                i += 3;
                continue;
            }
            if (c == '\n' && (quote == 1 || quote == 3)) {
                quote = 0; // an unterminated literal ends at its line
                i++;
                continue;
            }
            if (out[i] != '\n') out[i] = ' ';
            i++;
        }
        return new String(out);
    }

    private static void blank(char[] out, int from, int to) {
        for (int i = from; i < to && i < out.length; i++) if (out[i] != '\n') out[i] = ' ';
    }

    // ---- the classes a compile reads -----------------------------------------------------------

    /** A class's shape, as far as ids and overrides need it. */
    record Shape(
            String name,
            int access,
            @Nullable String superName,
            List<String> interfaces,
            List<MethodNode> methods,
            String[] origin) {}

    /** The classes of the compile and of its classpath, read on demand by internal name. */
    static final class Classes implements AutoCloseable {
        private final List<Path> dirs = new ArrayList<>();
        private final List<JarFile> jars = new ArrayList<>();
        private final Map<JarFile, Path> jarPaths = new HashMap<>();
        private final Set<Path> libraries = new HashSet<>();
        private final Map<String, @Nullable Shape> shapes = new HashMap<>(); // one compile, one thread
        private final Map<String, String[]> inner = new HashMap<>(); // name -> {outer or "", simple}
        private @Nullable FileSystem jrt;

        Classes(List<Path> own, List<Path> lookup, Collection<Path> libs) {
            for (Path p : libs) libraries.add(p.toAbsolutePath().normalize());
            List<Path> all = new ArrayList<>(own);
            all.addAll(lookup);
            for (Path p : all) {
                Path abs = p.toAbsolutePath().normalize();
                if (Files.isDirectory(abs)) {
                    if (!dirs.contains(abs)) dirs.add(abs);
                } else if (Files.isRegularFile(abs) && abs.toString().endsWith(".jar")) {
                    try {
                        JarFile jf = new JarFile(abs.toFile());
                        jars.add(jf);
                        jarPaths.put(jf, abs);
                    } catch (IOException unreadable) {
                        // not a jar we can read
                    }
                }
            }
        }

        /** Takes what a class says about nesting (its InnerClasses entries). */
        void learn(ClassNode cn) {
            for (InnerClassNode ic : cn.innerClasses) {
                inner.putIfAbsent(ic.name, new String[] {
                    ic.outerName == null ? "" : ic.outerName, ic.innerName == null ? "" : ic.innerName
                });
            }
        }

        @Nullable
        Shape shape(String name) {
            if (shapes.containsKey(name)) return shapes.get(name);
            Shape s = null;
            try {
                s = read(name);
            } catch (IOException | RuntimeException unreadable) {
                s = null;
            }
            shapes.put(name, s);
            return s;
        }

        private @Nullable Shape read(String name) throws IOException {
            String file = name + ".class";
            for (Path d : dirs) {
                Path f = d.resolve(file);
                if (Files.isRegularFile(f)) {
                    try (InputStream in = Files.newInputStream(f)) {
                        return shapeOf(in, new String[] {"", "", ""});
                    }
                }
            }
            for (JarFile jf : jars) {
                ZipEntry e = jf.getEntry(file);
                if (e == null) continue;
                Path jar = jarPaths.get(jf);
                String[] origin = jar != null && libraries.contains(jar)
                        ? GraphFacts.Artifacts.of(jar)
                        : new String[] {"", "", ""};
                try (InputStream in = jf.getInputStream(e)) {
                    return shapeOf(in, origin);
                }
            }
            FileSystem fs = jrt();
            if (fs != null) {
                int slash = name.lastIndexOf('/');
                if (slash > 0) {
                    Path pkg = fs.getPath("/packages", name.substring(0, slash).replace('/', '.'));
                    if (Files.isDirectory(pkg)) {
                        List<String> modules = new ArrayList<>();
                        PathUtil.forEachChild(
                                pkg,
                                (mod, attrs) -> modules.add(mod.getFileName().toString()));
                        for (String module : modules) {
                            Path f = fs.getPath("/modules", module, file);
                            if (Files.isRegularFile(f)) {
                                try (InputStream in = Files.newInputStream(f)) {
                                    return shapeOf(in, new String[] {"jdk", module, ""});
                                }
                            }
                        }
                    }
                }
            }
            return null;
        }

        private @Nullable FileSystem jrt() {
            if (jrt == null) {
                try {
                    jrt = FileSystems.getFileSystem(URI.create("jrt:/"));
                } catch (RuntimeException e) {
                    return null;
                }
            }
            return jrt;
        }

        private Shape shapeOf(InputStream in, String[] origin) throws IOException {
            ClassNode cn = new ClassNode();
            new ClassReader(in).accept(cn, ClassReader.SKIP_CODE | ClassReader.SKIP_DEBUG | ClassReader.SKIP_FRAMES);
            learn(cn);
            return new Shape(cn.name, cn.access, cn.superName, cn.interfaces, cn.methods, origin);
        }

        /** {outer, simple} when {@code name} is a nested class, {"" , ""} when local or anonymous, else null. */
        String @Nullable [] nesting(String name) {
            String[] n = inner.get(name);
            if (n == null && !shapes.containsKey(name) && name.indexOf('$') > 0) {
                shape(name);
                n = inner.get(name);
            }
            return n;
        }

        // ---- ids ---------------------------------------------------------------------------------

        private final Map<String, @Nullable String> typeIds = new HashMap<>();

        /** The graph id of class {@code name}; null for a local or anonymous class. */
        @Nullable
        String typeId(String name) {
            if (typeIds.containsKey(name)) return typeIds.get(name);
            String id = buildTypeId(name, 0);
            typeIds.put(name, id);
            return id;
        }

        private @Nullable String buildTypeId(String name, int depth) {
            if (depth > 20) return null;
            String[] n = nesting(name);
            if (n != null && !n[1].isEmpty() && !n[0].isEmpty()) {
                String outer = buildTypeId(n[0], depth + 1);
                return outer == null ? null : outer + GraphFacts.name(n[1]) + "#";
            }
            if (n != null) return null; // local or anonymous
            int slash = name.lastIndexOf('/');
            String pkg = slash < 0 ? "" : name.substring(0, slash).replace('/', '.');
            String simple = name.substring(slash + 1);
            Shape s = shape(name);
            String[] o = s == null ? new String[] {"", "", ""} : s.origin();
            return "java " + GraphFacts.field(o[0]) + " " + GraphFacts.field(o[1]) + " " + GraphFacts.field(o[2]) + " "
                    + GraphFacts.namespaces(pkg) + GraphFacts.name(simple) + "#";
        }

        @Nullable
        String methodId(String owner, String name, String desc) {
            String head = typeId(owner);
            if (head == null) return null;
            String dis = disambiguator(owner, name, desc);
            return head + GraphFacts.name(name) + "(" + (dis.isEmpty() ? "" : GraphFacts.name(dis)) + ").";
        }

        @Nullable
        String fieldId(String owner, String name) {
            String head = typeId(owner);
            return head == null ? null : head + GraphFacts.name(name) + ".";
        }

        /** As {@link GraphFacts}: erased parameter types, simple unless an overload would read the same. */
        String disambiguator(String owner, String name, String desc) {
            String simple = params(desc, false);
            Shape s = shape(owner);
            if (s != null) {
                for (MethodNode m : s.methods()) {
                    if (!m.name.equals(name) || m.desc.equals(desc)) continue;
                    if ((m.access & (Opcodes.ACC_SYNTHETIC | Opcodes.ACC_BRIDGE)) != 0) continue;
                    if (params(m.desc, false).equals(simple)) return params(desc, true);
                }
            }
            return simple;
        }

        String params(String desc, boolean qualified) {
            StringBuilder b = new StringBuilder();
            for (Type t : Type.getArgumentTypes(desc)) {
                if (b.length() > 0) b.append(',');
                b.append(typeName(t, qualified));
            }
            return b.toString();
        }

        private String typeName(Type t, boolean qualified) {
            if (t.getSort() == Type.ARRAY) {
                return typeName(t.getElementType(), qualified) + "[]".repeat(t.getDimensions());
            }
            if (t.getSort() != Type.OBJECT) return t.getClassName();
            String name = t.getInternalName();
            String simple = nestedName(name);
            if (!qualified) return simple;
            String top = topLevel(name);
            int slash = top.lastIndexOf('/');
            String pkg = slash < 0 ? "" : top.substring(0, slash).replace('/', '.') + ".";
            return pkg + simple;
        }

        /** "Outer.Inner" for a nested class, the simple name for a top-level one. */
        String nestedName(String name) {
            String[] n = nesting(name);
            if (n != null && !n[0].isEmpty() && !n[1].isEmpty()) return nestedName(n[0]) + "." + n[1];
            if (n != null && !n[1].isEmpty()) return n[1];
            return name.substring(name.lastIndexOf('/') + 1);
        }

        /** The simple name a source spells for class {@code name}. */
        String simpleName(String name) {
            String[] n = nesting(name);
            if (n != null && !n[1].isEmpty()) return n[1];
            String s = name.substring(name.lastIndexOf('/') + 1);
            int d = s.lastIndexOf('$');
            return d >= 0 && d + 1 < s.length() ? s.substring(d + 1) : s;
        }

        private String topLevel(String name) {
            String[] n = nesting(name);
            return n != null && !n[0].isEmpty() ? topLevel(n[0]) : name;
        }

        /** Every supertype of {@code name}, transitively, nearest first; not Object. */
        List<Shape> supertypes(String name) {
            List<Shape> out = new ArrayList<>();
            Set<String> seen = new HashSet<>();
            ArrayDeque<String> todo = new ArrayDeque<>();
            Shape s = shape(name);
            if (s == null) return out;
            if (s.superName() != null) todo.add(s.superName());
            todo.addAll(s.interfaces());
            while (!todo.isEmpty()) {
                String t = todo.poll();
                if (t.equals("java/lang/Object") || !seen.add(t)) continue;
                Shape st = shape(t);
                if (st == null) continue;
                out.add(st);
                if (st.superName() != null) todo.add(st.superName());
                todo.addAll(st.interfaces());
            }
            return out;
        }

        @Override
        public void close() {
            for (JarFile jf : jars) {
                try {
                    jf.close();
                } catch (IOException ignored) {
                    // closing
                }
            }
        }
    }

    // ---- reading one source's classes ----------------------------------------------------------

    private static final class Reader {
        private final Src src;
        private final Classes cls;
        private final String pkgSym;

        Reader(Src src, Classes cls) {
            this.src = src;
            this.cls = cls;
            this.pkgSym = "java . . . " + GraphFacts.namespaces(src.pkg);
        }

        void read() {
            packageDecl();
            imports();
            // Named classes first, outermost first, so a nested type's name is found inside its owner.
            List<ClassNode> named = new ArrayList<>();
            List<ClassNode> local = new ArrayList<>();
            for (ClassNode cn : src.classes) {
                if (isLocal(cn)) local.add(cn);
                else named.add(cn);
            }
            named.sort((a, b) -> Integer.compare(depth(a.name), depth(b.name)));
            for (ClassNode cn : named) declareClass(cn);
            for (ClassNode cn : named) members(cn);
            for (ClassNode cn : named) code(cn, null);
            for (ClassNode cn : local) code(cn, holderOfLocal(cn));
        }

        private int depth(String name) {
            int d = 0;
            for (String[] n = cls.nesting(name); n != null && !n[0].isEmpty(); n = cls.nesting(n[0])) d++;
            return d;
        }

        private boolean isLocal(ClassNode cn) {
            if (cn.outerMethod != null) return true;
            String[] n = cls.nesting(cn.name);
            if (n != null && (n[1].isEmpty() || n[0].isEmpty())) return true;
            return kotlinKind(cn) == 3;
        }

        /** The holder of a local or anonymous class's code: the method around it, else its class. */
        private @Nullable String holderOfLocal(ClassNode cn) {
            if (cn.outerClass != null && cn.outerMethod != null && cn.outerMethodDesc != null) {
                String id = cls.methodId(cn.outerClass, cn.outerMethod, cn.outerMethodDesc);
                if (id != null) return id;
            }
            String[] n = cls.nesting(cn.name);
            String outer = cn.outerClass != null ? cn.outerClass : n != null && !n[0].isEmpty() ? n[0] : null;
            if (outer == null) {
                int d = cn.name.lastIndexOf('$');
                outer = d > 0 ? cn.name.substring(0, d) : null;
            }
            if (outer != null) {
                // A Groovy closure: Outer$_method_closure1.
                String simple = cn.name.substring(cn.name.lastIndexOf('$') + 1);
                Matcher m = GROOVY_CLOSURE.matcher(simple);
                Shape os = cls.shape(outer);
                if (m.matches() && os != null) {
                    for (MethodNode mn : os.methods()) {
                        if (mn.name.equals(m.group(1))) return cls.methodId(outer, mn.name, mn.desc);
                    }
                }
                return cls.typeId(outer);
            }
            return null;
        }

        // ---- package and imports ---------------------------------------------------------------

        private void packageDecl() {
            if (src.pkg.isEmpty()) return;
            Matcher m = PACKAGE.matcher(src.code);
            if (!m.find()) return;
            int s = m.start(1);
            int e = m.end(1);
            src.decls.add("{\"sym\":" + src.sym(pkgSym) + ",\"kind\":\"module\",\"sub\":\"package\",\"name\":"
                    + GraphFacts.q(src.pkg) + ",\"span\":" + src.span(s, e) + ",\"extent\":"
                    + src.span(m.start(), m.end()) + "}");
        }

        private void imports() {
            Matcher m = IMPORT.matcher(src.code);
            while (m.find()) {
                String fqn = m.group(2);
                String[] parts = fqn.split("\\.");
                // The longest prefix that is a class, nested names joined by '$'.
                for (int cut = parts.length; cut >= 1; cut--) {
                    String found = null;
                    for (int dollar = cut; dollar >= 1 && found == null; dollar--) {
                        StringBuilder b = new StringBuilder();
                        for (int i = 0; i < cut; i++) {
                            if (i > 0) b.append(i < dollar ? '/' : '$');
                            b.append(parts[i]);
                        }
                        if (cls.shape(b.toString()) != null) found = b.toString();
                    }
                    if (found == null) continue;
                    String to = cls.typeId(found);
                    if (to == null) break;
                    // The class's own segment: the cut-th name in the import.
                    int at = m.start(2);
                    for (int i = 0; i < cut - 1; i++) at = src.code.indexOf('.', at) + 1;
                    int end = at + parts[cut - 1].length();
                    ref(null, to, "import", src.span(at, end), null, null);
                    break;
                }
            }
        }

        // ---- declarations ----------------------------------------------------------------------

        private final Map<String, Tok> typeToks = new HashMap<>();
        private final Map<String, int[]> extents = new HashMap<>();

        private static int kotlinKind(ClassNode cn) {
            for (AnnotationNode a : annotations(cn.visibleAnnotations, cn.invisibleAnnotations)) {
                if (!METADATA.equals(a.desc) || a.values == null) continue;
                for (int i = 0; i + 1 < a.values.size(); i += 2) {
                    if ("k".equals(a.values.get(i)) && a.values.get(i + 1) instanceof Integer k) return k;
                }
                return 1;
            }
            return 0;
        }

        private void declareClass(ClassNode cn) {
            int k = kotlinKind(cn);
            if (k == 2 || k == 4 || k == 5) return; // a file facade: no declaration in the source
            String sym = cls.typeId(cn.name);
            if (sym == null) return;
            String simple = cls.simpleName(cn.name);
            String[] n = cls.nesting(cn.name);
            String outer = n != null && !n[0].isEmpty() ? n[0] : null;
            int[] within = outer == null ? null : extents.get(outer);
            Tok t = typeToken(simple, within);
            if (t == null && simple.equals("Companion")) t = companionToken(within);
            if (t == null) return;
            src.claimed.add(t);
            typeToks.put(cn.name, t);
            int[] ext = extentFrom(t);
            extents.put(cn.name, ext);
            String kind;
            String sub;
            if ((cn.access & Opcodes.ACC_ANNOTATION) != 0) {
                kind = "interface";
                sub = "annotation";
            } else if ((cn.access & Opcodes.ACC_INTERFACE) != 0) {
                kind = "interface";
                sub = "interface";
            } else if ((cn.access & Opcodes.ACC_ENUM) != 0) {
                kind = "enum";
                sub = "enum";
            } else {
                kind = "type";
                Tok p = src.prev(t);
                sub = p != null && p.text().equals("object") ? "object" : "class";
            }
            String parent = outer != null ? cls.typeId(outer) : src.pkg.isEmpty() ? null : pkgSym;
            decl(
                    sym,
                    kind,
                    sub,
                    simple,
                    visibility(cn.access),
                    t,
                    ext,
                    parent,
                    cn.visibleAnnotations,
                    cn.invisibleAnnotations,
                    cn.access);
            annotationRefs(sym, t, cn.visibleAnnotations, cn.invisibleAnnotations);
            supertypeRefs(cn, sym, t, ext);
        }

        /** A type's name after its keyword ({@code class}, {@code object}, {@code interface}, …). */
        private @Nullable Tok typeToken(String simple, int @Nullable [] within) {
            for (Tok t : src.toks) {
                if (!t.text().equals(simple) || src.claimed.contains(t)) continue;
                if (within != null && (t.start() < within[0] || t.start() > within[1])) continue;
                Tok p = src.prev(t);
                if (p == null) continue;
                if (KOTLIN_TYPE_WORDS.contains(p.text()) && src.before(t.start()) != '.') return t;
            }
            return null;
        }

        private @Nullable Tok companionToken(int @Nullable [] within) {
            for (Tok t : src.toks) {
                if (!t.text().equals("companion") || src.claimed.contains(t)) continue;
                if (within != null && (t.start() < within[0] || t.start() > within[1])) continue;
                return t;
            }
            return null;
        }

        /** From a declaration's name to the end of its body ({…} matched), or of its line. */
        private int[] extentFrom(Tok t) {
            String c = src.code;
            int i = t.end();
            int paren = 0;
            int n = c.length();
            int lineStart = src.lineStarts[t.line() - 1];
            for (; i < n; i++) {
                char ch = c.charAt(i);
                if (ch == '(' || ch == '<' && src.kotlin) paren++;
                else if ((ch == ')' || ch == '>' && src.kotlin) && paren > 0) paren--;
                else if (paren == 0 && ch == '{') break;
                else if (paren == 0
                        && (ch == ';'
                                || ch == '='
                                        && i + 1 < n
                                        && c.charAt(i + 1) != '='
                                        && c.charAt(i - 1) != '!'
                                        && c.charAt(i - 1) != '<'
                                        && c.charAt(i - 1) != '>')) return new int[] {lineStart, lineEnd(i)};
                else if (paren == 0 && ch == '\n' && !continues(i)) return new int[] {lineStart, i};
            }
            if (i >= n) return new int[] {lineStart, n};
            int depth = 0;
            for (; i < n; i++) {
                char ch = c.charAt(i);
                if (ch == '{') depth++;
                else if (ch == '}' && --depth == 0) return new int[] {lineStart, i + 1};
            }
            return new int[] {lineStart, n};
        }

        private int lineEnd(int i) {
            int nl = src.code.indexOf('\n', i);
            return nl < 0 ? src.code.length() : nl;
        }

        /** Whether a declaration header goes on past the line break at {@code nl}. */
        private boolean continues(int nl) {
            char b = src.before(nl);
            char a = src.after(nl + 1);
            return b == ',' || b == ':' || b == '(' || a == ':' || a == '{' || a == ',' || a == '.' || a == '=';
        }

        private void members(ClassNode cn) {
            Tok typeTok = typeToks.get(cn.name);
            int k = kotlinKind(cn);
            boolean facade = k == 2 || k == 4 || k == 5;
            if (typeTok == null && !facade) return;
            String owner = facade ? null : cls.typeId(cn.name);
            if (!facade && owner == null) return;
            int[] within = facade ? null : extents.get(cn.name);
            String parent = facade ? (src.pkg.isEmpty() ? null : pkgSym) : owner;
            Set<String> generated = generated(cn);
            // Properties: fields and accessors at the property's name.
            Map<String, Tok> props = new HashMap<>();
            for (FieldNode f : cn.fields) {
                if ((f.access & Opcodes.ACC_SYNTHETIC) != 0 || f.name.contains("$")) continue;
                if (f.name.equals("INSTANCE") || f.name.equals("Companion")) continue;
                String sym = cls.fieldId(cn.name, f.name);
                if (sym == null) continue;
                Tok t = propertyToken(f.name, within, (f.access & Opcodes.ACC_ENUM) != 0);
                if (t == null) continue;
                props.put(f.name, t);
                src.claimed.add(t);
                boolean constant = (f.access & Opcodes.ACC_ENUM) != 0
                        || (f.access & (Opcodes.ACC_STATIC | Opcodes.ACC_FINAL))
                                == (Opcodes.ACC_STATIC | Opcodes.ACC_FINAL);
                String vis = (f.access & Opcodes.ACC_ENUM) != 0 ? "public" : visibility(f.access);
                decl(
                        sym,
                        constant ? "constant" : "field",
                        (f.access & Opcodes.ACC_ENUM) != 0 ? "enum-constant" : null,
                        f.name,
                        vis,
                        t,
                        lineExtent(t),
                        owner == null ? parent : owner,
                        f.visibleAnnotations,
                        f.invisibleAnnotations,
                        f.access);
                annotationRefs(sym, t, f.visibleAnnotations, f.invisibleAnnotations);
                typeRefs(sym, t, f.signature != null ? f.signature : f.desc);
            }
            Map<String, Integer> firstLines = new HashMap<>();
            for (MethodNode m : cn.methods) firstLines.put(m.name + m.desc, firstLine(m));
            for (MethodNode m : cn.methods) {
                if (m.name.equals("<clinit>") || (m.access & (Opcodes.ACC_SYNTHETIC | Opcodes.ACC_BRIDGE)) != 0)
                    continue;
                if (m.name.contains("$") && !m.name.startsWith("<")) continue;
                String sym = cls.methodId(cn.name, m.name, m.desc);
                if (sym == null) continue;
                boolean ctor = m.name.equals("<init>");
                if (ctor && facade) continue;
                String prop = propertyOf(m.name);
                Tok t;
                String kind = ctor ? "constructor" : "method";
                String sub = null;
                boolean implicit = false;
                if (ctor) {
                    t = constructorToken(within);
                    if (t == null) {
                        t = typeTok;
                        implicit = true;
                    }
                } else {
                    t = functionToken(m.name, within, firstLines.getOrDefault(m.name + m.desc, -1));
                    if (t == null && prop != null) {
                        t = props.get(prop);
                        if (t == null) t = propertyToken(prop, within, false);
                        if (t != null) {
                            sub = m.name.startsWith("set") ? "setter" : "getter";
                            if (!props.containsKey(prop)) {
                                // A property with no backing field: declared once, at its name.
                                props.put(prop, t);
                                String fsym = cls.fieldId(cn.name, prop);
                                if (fsym != null && !facade) {
                                    decl(
                                            fsym,
                                            "field",
                                            "property",
                                            prop,
                                            visibility(m.access),
                                            t,
                                            lineExtent(t),
                                            owner,
                                            null,
                                            null,
                                            0);
                                }
                            }
                        }
                    }
                    if (t == null && generated.contains(m.name)) continue;
                }
                if (t == null) continue;
                if (!implicit && sub == null) src.claimed.add(t);
                String name = ctor ? cls.simpleName(cn.name) : m.name;
                int[] ext = implicit || sub != null ? lineExtent(t) : extentFrom(t);
                decl(
                        sym,
                        kind,
                        sub,
                        name,
                        visibility(m.access),
                        t,
                        ext,
                        parent,
                        m.visibleAnnotations,
                        m.invisibleAnnotations,
                        m.access | (implicit ? 0x10000 : 0));
                annotationRefs(sym, t, m.visibleAnnotations, m.invisibleAnnotations);
                if (!implicit && sub == null) typeRefs(sym, t, m.signature != null ? m.signature : m.desc);
                if (!ctor && (m.access & (Opcodes.ACC_STATIC | Opcodes.ACC_PRIVATE)) == 0) overrides(cn, m, sym, t);
            }
            // A bridge says what its target overrides (a generic override: compareTo(Foo) over compareTo(Object)).
            for (MethodNode b : cn.methods) {
                if ((b.access & Opcodes.ACC_BRIDGE) == 0) continue;
                for (AbstractInsnNode in : b.instructions) {
                    if (in instanceof MethodInsnNode mi && mi.owner.equals(cn.name) && mi.name.equals(b.name)) {
                        String sym = cls.methodId(cn.name, mi.name, mi.desc);
                        Tok t = sym == null
                                ? null
                                : functionToken(mi.name, within, firstLines.getOrDefault(mi.name + mi.desc, -1));
                        if (t == null) t = sym == null ? null : findClaimed(mi.name, within);
                        if (sym != null && t != null) overridesOf(cn.name, b.name, b.desc, sym, t);
                        break;
                    }
                }
            }
        }

        private @Nullable Tok findClaimed(String name, int @Nullable [] within) {
            for (Tok t : src.claimed) {
                if (t.text().equals(name) && (within == null || t.start() >= within[0] && t.start() <= within[1]))
                    return t;
            }
            return null;
        }

        /** Members a compiler writes for a data class, enum, record or Groovy class: declared only where spelled. */
        private Set<String> generated(ClassNode cn) {
            Set<String> out = new HashSet<>(Set.of(
                    "equals",
                    "hashCode",
                    "toString",
                    "copy",
                    "values",
                    "valueOf",
                    "getEntries",
                    "getMetaClass",
                    "setMetaClass",
                    "invokeMethod",
                    "getProperty",
                    "setProperty"));
            for (MethodNode m : cn.methods) if (m.name.matches("component\\d+")) out.add(m.name);
            return out;
        }

        private static int firstLine(MethodNode m) {
            int min = Integer.MAX_VALUE;
            for (AbstractInsnNode in : m.instructions) {
                if (in instanceof LineNumberNode ln && ln.line < min) min = ln.line;
            }
            return min == Integer.MAX_VALUE ? -1 : min;
        }

        /** {@code getFoo}, {@code isFoo}, {@code setFoo} name property {@code foo} ({@code isFoo} for Kotlin's {@code isFoo}). */
        private @Nullable String propertyOf(String method) {
            for (String p : List.of("get", "set", "is")) {
                if (method.length() > p.length()
                        && method.startsWith(p)
                        && Character.isUpperCase(method.charAt(p.length()))) {
                    String rest = method.substring(p.length());
                    if (p.equals("is")) return method;
                    return rest.length() > 1 && Character.isUpperCase(rest.charAt(1))
                            ? rest
                            : Character.toLowerCase(rest.charAt(0)) + rest.substring(1);
                }
            }
            return null;
        }

        /** A property's name: after {@code val}/{@code var} (Kotlin), or a field's in Groovy. */
        private @Nullable Tok propertyToken(String name, int @Nullable [] within, boolean enumConstant) {
            Tok fallback = null;
            for (Tok t : src.toks) {
                if (!t.text().equals(name) || src.claimed.contains(t)) continue;
                if (within != null && (t.start() < within[0] || t.start() > within[1])) continue;
                Tok p = src.prev(t);
                char before = src.before(t.start());
                if (before == '.') continue;
                if (src.kotlin) {
                    if (p != null && (p.text().equals("val") || p.text().equals("var"))) return t;
                    if (enumConstant && (before == '{' || before == ',') && fallback == null) fallback = t;
                } else {
                    char after = src.after(t.end());
                    if (enumConstant && (before == '{' || before == ',') && fallback == null) fallback = t;
                    if (p != null
                            && (after == '=' || after == ';' || after == '\n' || after == 0 || after == '}')
                            && p.line() == t.line()
                            && !p.text().equals("return")
                            && !p.text().equals("new")) {
                        return t;
                    }
                }
            }
            return fallback;
        }

        /** A function's name: Kotlin's after {@code fun} on its line, Groovy's followed by {@code (}, nearest before its first line. */
        private @Nullable Tok functionToken(String name, int @Nullable [] within, int firstLine) {
            String spelled = name.contains("$") ? name.substring(0, name.indexOf('$')) : name;
            Tok best = null;
            for (Tok t : src.toks) {
                if (!t.text().equals(spelled) || src.claimed.contains(t)) continue;
                if (within != null && (t.start() < within[0] || t.start() > within[1])) continue;
                if (src.before(t.start()) == '.' && !src.kotlin) continue;
                if (!isFunctionDecl(t)) continue;
                if (firstLine > 0 && t.line() > firstLine) {
                    if (best == null) best = t;
                    break;
                }
                best = t;
                if (firstLine <= 0) break;
            }
            return best;
        }

        private boolean isFunctionDecl(Tok t) {
            if (src.kotlin) {
                // fun [<T>] [Receiver.]name(
                for (Tok p = src.prev(t); p != null && p.line() == t.line(); p = src.prev(p)) {
                    if (p.text().equals("fun")) return true;
                    if (!(Character.isUpperCase(p.text().charAt(0)) || p.text().length() == 1)) {
                        // a receiver or type parameter is a type name; anything else ends the search
                        if (!p.text().equals("out")
                                && !p.text().equals("in")
                                && !p.text().equals("reified")) return false;
                    }
                }
                return false;
            }
            char after = src.after(t.end());
            if (after != '(') return false;
            Tok p = src.prev(t);
            if (p == null || p.line() != t.line()) return false;
            char before = src.before(t.start());
            if (before == '.' || before == '(' || before == ',' || before == '=' || before == '+' || before == '!')
                return false;
            return switch (p.text()) {
                case "new", "return", "if", "while", "for", "switch", "catch", "throw", "else", "in", "assert" -> false;
                default -> true;
            };
        }

        /** A secondary constructor's {@code constructor} keyword (Kotlin), or a Groovy constructor's name. */
        private @Nullable Tok constructorToken(int @Nullable [] within) {
            if (within == null) return null;
            for (Tok t : src.toks) {
                if (t.start() < within[0] || t.start() > within[1] || src.claimed.contains(t)) continue;
                if (src.kotlin && t.text().equals("constructor") && src.after(t.end()) == '(') {
                    Tok p = src.prev(t);
                    // `class Foo constructor(…)` is the primary: it stays at the class name
                    if (p != null
                            && p.line() == t.line()
                            && Character.isUpperCase(p.text().charAt(0))
                            && src.prev(p) != null
                            && KOTLIN_TYPE_WORDS.contains(src.prev(p).text())) continue;
                    src.claimed.add(t);
                    return t;
                }
            }
            return null;
        }

        private int[] lineExtent(Tok t) {
            int s = src.lineStarts[t.line() - 1];
            return new int[] {s, lineEnd(t.start())};
        }

        private void decl(
                String sym,
                String kind,
                @Nullable String sub,
                String name,
                @Nullable String vis,
                Tok t,
                int[] extent,
                @Nullable String parent,
                @Nullable List<AnnotationNode> visible,
                @Nullable List<AnnotationNode> invisible,
                int access) {
            StringBuilder b = new StringBuilder(128);
            b.append("{\"sym\":")
                    .append(src.sym(sym))
                    .append(",\"kind\":\"")
                    .append(kind)
                    .append('"');
            if (sub != null) b.append(",\"sub\":\"").append(sub).append('"');
            b.append(",\"name\":").append(GraphFacts.q(name));
            if (vis != null) b.append(",\"vis\":\"").append(vis).append('"');
            b.append(",\"span\":").append(src.span(t.start(), t.end()));
            int xs = Math.min(extent[0], t.start());
            int xe = Math.max(extent[1], t.end());
            b.append(",\"extent\":").append(src.span(xs, xe));
            if (parent != null) b.append(",\"parent\":").append(src.sym(parent));
            String sig = signature(t, extent);
            if (sig != null && !sig.isEmpty() && (access & 0x10000) == 0)
                b.append(",\"sig\":").append(GraphFacts.q(sig));
            String doc = doc(xs);
            if (doc != null && !doc.isEmpty()) b.append(",\"doc\":").append(GraphFacts.q(doc));
            List<String> tags = new ArrayList<>();
            if ((access & Opcodes.ACC_STATIC) != 0 && !kind.equals("constant")) tags.add("static");
            if ((access & Opcodes.ACC_ABSTRACT) != 0 && kind.equals("method")) tags.add("abstract");
            for (AnnotationNode a : annotations(visible, invisible)) {
                if (compilerAnnotation(a.desc)) continue;
                tags.add("@" + cls.simpleName(Type.getType(a.desc).getInternalName()));
            }
            if ((access & 0x10000) != 0) tags.add("implicit");
            tags.sort(null);
            if (!tags.isEmpty()) {
                b.append(",\"tags\":[");
                for (int i = 0; i < tags.size(); i++) {
                    if (i > 0) b.append(',');
                    b.append(GraphFacts.q(tags.get(i)));
                }
                b.append(']');
            }
            src.decls.add(b.append('}').toString());
        }

        /** The declaration's header on one line: its line from the first keyword to the body. */
        private @Nullable String signature(Tok t, int[] extent) {
            int from = src.lineStarts[t.line() - 1];
            int to = Math.min(extent[1], src.text.length());
            int brace = src.code.indexOf('{', t.end());
            if (brace >= 0 && brace < to) to = brace;
            int eq = src.code.indexOf(" = ", t.end());
            if (eq >= 0 && eq < to) to = eq;
            if (to <= from) return null;
            String s = src.text
                    .substring(from, to)
                    .replaceAll("@\\w+(\\([^)]*\\))?\\s*", "")
                    .replaceAll("\\s+", " ")
                    .strip();
            return s.length() > 240 ? s.substring(0, 240) : s;
        }

        /** The first sentence of a doc comment ending just before {@code at} (annotations between allowed). */
        private @Nullable String doc(int at) {
            int i = at - 1;
            while (i >= 0 && Character.isWhitespace(src.text.charAt(i))) i--;
            if (i < 1 || src.text.charAt(i) != '/' || src.text.charAt(i - 1) != '*') return null;
            int open = src.text.lastIndexOf("/**", i);
            if (open < 0) return null;
            String s = src.text
                    .substring(open + 3, i - 1)
                    .replaceAll("(?m)^\\s*\\*", " ")
                    .strip();
            int end = s.indexOf("\n\n");
            if (end >= 0) s = s.substring(0, end);
            int dot = s.indexOf(". ");
            if (dot >= 0) s = s.substring(0, dot + 1);
            s = s.replaceAll("\\s+", " ").strip();
            return s.length() > 240 ? s.substring(0, 240) : s;
        }

        private static List<AnnotationNode> annotations(
                @Nullable List<AnnotationNode> visible, @Nullable List<AnnotationNode> invisible) {
            List<AnnotationNode> out = new ArrayList<>();
            if (visible != null) out.addAll(visible);
            if (invisible != null) out.addAll(invisible);
            return out;
        }

        private static boolean compilerAnnotation(String desc) {
            for (String c : COMPILER_ANNOTATIONS) if (desc.startsWith(c)) return true;
            return false;
        }

        /** An annotation's {@code @Name} on the declaration's lines above or on it. */
        private void annotationRefs(
                String from,
                Tok decl,
                @Nullable List<AnnotationNode> visible,
                @Nullable List<AnnotationNode> invisible) {
            for (AnnotationNode a : annotations(visible, invisible)) {
                if (compilerAnnotation(a.desc)) continue;
                String type = Type.getType(a.desc).getInternalName();
                String to = cls.typeId(type);
                if (to == null) continue;
                String simple = cls.simpleName(type);
                for (int i = decl.index() - 1; i >= 0; i--) {
                    Tok t = src.toks.get(i);
                    if (t.line() < decl.line() - 6) break;
                    if (t.text().equals(simple) && src.before(t.start()) == '@'
                            || t.text().equals(simple) && src.before(t.start()) == '.' && annotatedQualified(t)) {
                        ref(from, to, "reference", src.span(t.start(), t.end()), "annotation", null);
                        break;
                    }
                }
            }
        }

        private boolean annotatedQualified(Tok t) {
            Tok p = t;
            while (p != null && src.before(p.start()) == '.') p = src.prev(p);
            return p != null && src.before(p.start()) == '@';
        }

        /** The supertypes in a class's header: after its name, before its body. */
        private void supertypeRefs(ClassNode cn, String sym, Tok name, int[] ext) {
            int end = src.code.indexOf('{', name.end());
            if (end < 0 || end > ext[1]) end = ext[1];
            boolean iface = (cn.access & Opcodes.ACC_INTERFACE) != 0;
            List<String[]> sups = new ArrayList<>();
            if (cn.superName != null) sups.add(new String[] {cn.superName, "inherits"});
            for (String i : cn.interfaces) sups.add(new String[] {i, iface ? "inherits" : "implements"});
            for (String[] s : sups) {
                if (s[0].equals("java/lang/Object") || s[0].startsWith("kotlin/jvm/internal/")) continue;
                String to = cls.typeId(s[0]);
                if (to == null) continue;
                Tok t = tokenIn(cls.simpleName(s[0]), name.end(), end);
                if (t != null) ref(sym, to, s[1], src.span(t.start(), t.end()), null, null);
            }
        }

        private @Nullable Tok tokenIn(String text, int from, int to) {
            for (int i = 0; i < src.toks.size(); i++) {
                Tok t = src.toks.get(i);
                if (t.start() < from) continue;
                if (t.start() >= to) break;
                if (t.text().equals(text)) return t;
            }
            return null;
        }

        /** The types a declaration's signature names, where its header spells them. */
        private void typeRefs(String from, Tok decl, String signature) {
            int end = headerEnd(decl);
            Set<String> names = new LinkedHashSet<>();
            Matcher m = Pattern.compile("L([\\w/$]+)[;<]").matcher(signature);
            while (m.find()) names.add(m.group(1));
            for (String n : names) {
                if (n.equals("java/lang/Object") || n.startsWith("kotlin/jvm/")) continue;
                String to = cls.typeId(n);
                if (to == null) continue;
                String simple = cls.simpleName(n);
                for (int i = decl.index() + 1; i < src.toks.size(); i++) {
                    Tok t = src.toks.get(i);
                    if (t.start() >= end) break;
                    if (t.text().equals(simple)) ref(from, to, "type", src.span(t.start(), t.end()), null, null);
                }
            }
        }

        /** Where a declaration's header ends: its body, its initializer, or its line. */
        private int headerEnd(Tok decl) {
            String c = src.code;
            int paren = 0;
            for (int i = decl.end(); i < c.length(); i++) {
                char ch = c.charAt(i);
                if (ch == '(') paren++;
                else if (ch == ')') paren--;
                else if (paren <= 0
                        && (ch == '{' || ch == ';' || ch == '=' && (i + 1 >= c.length() || c.charAt(i + 1) != '=')))
                    return i;
                else if (paren <= 0 && ch == '\n' && !continues(i)) return i;
            }
            return c.length();
        }

        private void overrides(ClassNode cn, MethodNode m, String sym, Tok t) {
            overridesOf(cn.name, m.name, m.desc, sym, t);
        }

        private void overridesOf(String owner, String name, String desc, String sym, Tok t) {
            for (Shape s : cls.supertypes(owner)) {
                for (MethodNode sm : s.methods()) {
                    if (!sm.name.equals(name) || !sm.desc.equals(desc)) continue;
                    if ((sm.access & (Opcodes.ACC_STATIC | Opcodes.ACC_PRIVATE | Opcodes.ACC_SYNTHETIC)) != 0) continue;
                    String to = cls.methodId(s.name(), sm.name, sm.desc);
                    if (to != null && !to.equals(sym))
                        ref(sym, to, "overrides", src.span(t.start(), t.end()), null, null);
                }
            }
        }

        private static @Nullable String visibility(int access) {
            if ((access & Opcodes.ACC_PUBLIC) != 0) return "public";
            if ((access & Opcodes.ACC_PROTECTED) != 0) return "protected";
            if ((access & Opcodes.ACC_PRIVATE) != 0) return "private";
            return "package";
        }

        // ---- code --------------------------------------------------------------------------------

        /** Every reference in a class's code; {@code holder} for a local class's code (else each method's own). */
        private void code(ClassNode cn, @Nullable String holder) {
            for (MethodNode m : cn.methods) {
                if (m.instructions.size() == 0) continue;
                String from = holder != null ? holder : holderOf(cn, m);
                int line = -1;
                ArrayDeque<Type> classes = new ArrayDeque<>(); // class literals pushed, for Groovy's static receivers
                for (AbstractInsnNode in : m.instructions) {
                    if (in instanceof LineNumberNode ln) {
                        line = ln.line;
                        continue;
                    }
                    if (line < 1 || line > src.lines()) continue; // an inlined body (SMAP lines past the file)
                    try {
                        insn(cn, m, in, line, from, classes);
                    } catch (RuntimeException skipped) {
                        // one instruction we cannot read gives no fact
                    }
                    if (in instanceof LdcInsnNode ldc && ldc.cst instanceof Type ty) classes.push(ty);
                }
            }
        }

        /** The declaration a method's code belongs to: itself, or for a lambda or default-arguments body its function. */
        private @Nullable String holderOf(ClassNode cn, MethodNode m) {
            if (m.name.equals("<clinit>")) {
                return kotlinKind(cn) == 2 ? null : cls.typeId(cn.name);
            }
            String name = m.name;
            if ((m.access & Opcodes.ACC_SYNTHETIC) != 0 || name.contains("$")) {
                Matcher l = LAMBDA.matcher(name);
                String base = null;
                if (l.matches()) base = l.group(1) != null ? l.group(1) : l.group(2);
                else if (name.endsWith("$default")) base = name.substring(0, name.length() - "$default".length());
                if (base != null) {
                    for (MethodNode o : cn.methods) {
                        if (o.name.equals(base) && (o.access & Opcodes.ACC_SYNTHETIC) == 0)
                            return cls.methodId(cn.name, o.name, o.desc);
                    }
                }
                return kotlinKind(cn) == 2 ? null : cls.typeId(cn.name);
            }
            return cls.methodId(cn.name, m.name, m.desc);
        }

        private void insn(
                ClassNode cn,
                MethodNode m,
                AbstractInsnNode in,
                int line,
                @Nullable String from,
                ArrayDeque<Type> classes) {
            if (in instanceof MethodInsnNode mi) {
                if (compilerOwner(mi.owner) || mi.owner.startsWith("[")) return;
                if (mi.name.equals("<init>")) {
                    if (mi.owner.equals("java/lang/Object")) return;
                    String simple = cls.simpleName(mi.owner);
                    Tok t = take(line, simple);
                    if (t == null) return;
                    String to = cls.methodId(mi.owner, "<init>", mi.desc);
                    String type = cls.typeId(mi.owner);
                    String span = src.span(t.start(), t.end());
                    boolean superCall = m.name.equals("<init>")
                            && mi.getOpcode() == Opcodes.INVOKESPECIAL
                            && (mi.owner.equals(cn.superName) || mi.owner.equals(cn.name));
                    if (type != null && !superCall) ref(from, type, "type", span, null, null);
                    if (to != null) ref(from, to, "call", span, null, null);
                    return;
                }
                Tok t = take(line, spelled(mi.name));
                String prop = null;
                if (t == null) {
                    prop = propertyOf(mi.name);
                    if (prop != null) t = take(line, prop);
                }
                if (t == null) return;
                String to = cls.methodId(mi.owner, mi.name, mi.desc);
                if (to != null) ref(from, to, "call", src.span(t.start(), t.end()), null, null);
                if (prop != null) {
                    // a property used by its name: also a use of the property (renamed with it)
                    String f = propertySymbol(mi.owner, prop);
                    if (f != null)
                        ref(
                                from,
                                f,
                                mi.name.startsWith("set") ? "write" : "read",
                                src.span(t.start(), t.end()),
                                null,
                                null);
                }
                return;
            }
            if (in instanceof FieldInsnNode fi) {
                if (compilerOwner(fi.owner)) return;
                if (fi.name.equals("INSTANCE") || fi.name.equals("Companion")) {
                    String objName = fi.name.equals("INSTANCE") ? fi.owner : fi.owner;
                    Tok t = take(line, cls.simpleName(objName));
                    String to = cls.typeId(objName);
                    if (t != null && to != null) ref(from, to, "type", src.span(t.start(), t.end()), null, null);
                    return;
                }
                if (fi.name.contains("$")) return;
                Tok t = take(line, fi.name);
                if (t == null) return;
                String to = cls.fieldId(fi.owner, fi.name);
                boolean write = fi.getOpcode() == Opcodes.PUTFIELD || fi.getOpcode() == Opcodes.PUTSTATIC;
                if (to != null) ref(from, to, write ? "write" : "read", src.span(t.start(), t.end()), null, null);
                return;
            }
            if (in instanceof TypeInsnNode ti
                    && (ti.getOpcode() == Opcodes.CHECKCAST || ti.getOpcode() == Opcodes.INSTANCEOF)) {
                String type = ti.desc.startsWith("[")
                        ? Type.getType(ti.desc).getElementType().getInternalName()
                        : ti.desc;
                if (type.equals("java/lang/Object") || compilerOwner(type)) return;
                Tok t = takeType(line, cls.simpleName(type));
                String to = cls.typeId(type);
                if (t != null && to != null) ref(from, to, "type", src.span(t.start(), t.end()), null, null);
                return;
            }
            if (in instanceof LdcInsnNode ldc && ldc.cst instanceof Type ty && ty.getSort() == Type.OBJECT) {
                Tok t = takeType(line, cls.simpleName(ty.getInternalName()));
                String to = cls.typeId(ty.getInternalName());
                if (t != null && to != null) ref(from, to, "type", src.span(t.start(), t.end()), null, null);
                return;
            }
            if (in instanceof InvokeDynamicInsnNode indy) indy(indy, line, from, classes);
        }

        private void indy(InvokeDynamicInsnNode indy, int line, @Nullable String from, ArrayDeque<Type> classes) {
            Handle bsm = indy.bsm;
            if (bsm.getOwner().equals("java/lang/invoke/LambdaMetafactory")
                    && indy.bsmArgs.length >= 2
                    && indy.bsmArgs[1] instanceof Handle impl) {
                // A method reference (::name); a lambda's own body is read where it is compiled.
                if (impl.getName().startsWith("lambda$")
                        || impl.getName().contains("$lambda")
                        || impl.getName().contains("$")) return;
                Tok t = take(line, impl.getName().equals("<init>") ? cls.simpleName(impl.getOwner()) : impl.getName());
                String to = cls.methodId(impl.getOwner(), impl.getName(), impl.getDesc());
                if (t != null && to != null) ref(from, to, "call", src.span(t.start(), t.end()), null, null);
                return;
            }
            if (!bsm.getOwner().startsWith("org/codehaus/groovy/vmplugin/")
                    || indy.bsmArgs.length < 1
                    || !(indy.bsmArgs[0] instanceof String name)) return;
            Type[] args = Type.getArgumentTypes(indy.desc);
            boolean classReceiver = args.length > 0
                    && args[0].getSort() == Type.OBJECT
                    && args[0].getInternalName().equals("java/lang/Class");
            // The class literal this call's receiver is (the latest one pushed and not yet taken).
            Type literal = classReceiver ? classes.poll() : null;
            if (!indy.name.equals("invoke") || name.isEmpty()) return;
            Tok t = take(line, name);
            if (t == null) return;
            String span = src.span(t.start(), t.end());
            String owner = null;
            boolean onClass = false;
            if (args.length > 0 && args[0].getSort() == Type.OBJECT) {
                String recv = args[0].getInternalName();
                if (literal != null && literal.getSort() == Type.OBJECT) {
                    owner = literal.getInternalName();
                    onClass = true;
                } else if (!recv.equals("java/lang/Object") && !recv.equals("java/lang/Class")) {
                    owner = recv;
                }
            }
            int arity = Math.max(0, args.length - 1);
            List<String> found = new ArrayList<>();
            if (owner != null) {
                List<Shape> chain = new ArrayList<>();
                Shape os = cls.shape(owner);
                if (os != null) chain.add(os);
                chain.addAll(cls.supertypes(owner));
                Set<String> seen = new HashSet<>();
                for (Shape s : chain) {
                    for (MethodNode mn : s.methods()) {
                        if (!mn.name.equals(name) || (mn.access & Opcodes.ACC_SYNTHETIC) != 0) continue;
                        if (onClass && (mn.access & Opcodes.ACC_STATIC) == 0) continue;
                        if (Type.getArgumentTypes(mn.desc).length != arity) continue;
                        if (!seen.add(mn.desc)) continue;
                        String id = cls.methodId(s.name(), mn.name, mn.desc);
                        if (id != null) found.add(id);
                    }
                }
            }
            if (found.isEmpty()) {
                // No receiver the compiler knew: a name for the linker to grade.
                StringBuilder b = new StringBuilder(96);
                b.append('{');
                if (from != null) b.append("\"from\":").append(src.sym(from)).append(',');
                b.append("\"kind\":\"name\",\"text\":")
                        .append(GraphFacts.q(name))
                        .append(",\"rel\":\"call\",\"span\":")
                        .append(span)
                        .append(",\"ctx\":\"dynamic\",\"scheme\":\"java\",\"unique\":true}");
                src.mentions.add(b.toString());
                return;
            }
            String grade = found.size() == 1 ? "inferred" : "ambiguous";
            for (String to : found) ref(from, to, "call", span, "dynamic", grade);
        }

        private static String spelled(String name) {
            int d = name.indexOf('$');
            return d > 0 ? name.substring(0, d) : name;
        }

        private @Nullable String propertySymbol(String owner, String prop) {
            // A property declared in this compile's sources (a Kotlin or Groovy class): its field id.
            return cls.fieldId(owner, prop);
        }

        private static boolean compilerOwner(String owner) {
            for (String c : COMPILER_OWNERS) if (owner.startsWith(c)) return true;
            return false;
        }

        /** The next token spelling {@code name} on {@code line} (or the line after or before). */
        private @Nullable Tok take(int line, String name) {
            for (int l : new int[] {line, line + 1, line + 2, line - 1}) {
                Tok t = takeOn(l, name);
                if (t != null) return t;
            }
            return null;
        }

        private @Nullable Tok takeOn(int line, String name) {
            List<Tok> on = src.byLine.get(line);
            if (on == null) return null;
            List<Tok> hits = new ArrayList<>();
            for (Tok t : on) {
                if (t.text().equals(name) && !src.claimed.contains(t)) hits.add(t);
            }
            if (hits.isEmpty()) return null;
            String key = line + "\0" + name;
            int i = src.cursor.getOrDefault(key, 0);
            src.cursor.put(key, i + 1);
            return hits.get(Math.min(i, hits.size() - 1));
        }

        /** A type's name on a line (a cast, a check, a class literal): not the cursor of calls. */
        private @Nullable Tok takeType(int line, String name) {
            for (int l : new int[] {line, line + 1, line - 1}) {
                List<Tok> on = src.byLine.get(l);
                if (on == null) continue;
                for (Tok t : on) if (t.text().equals(name) && !src.claimed.contains(t)) return t;
            }
            return null;
        }

        private void ref(
                @Nullable String from,
                String to,
                String rel,
                String span,
                @Nullable String ctx,
                @Nullable String grade) {
            StringBuilder b = new StringBuilder(64);
            b.append('{');
            if (from != null) b.append("\"from\":").append(src.sym(from)).append(',');
            b.append("\"to\":")
                    .append(src.sym(to))
                    .append(",\"rel\":\"")
                    .append(rel)
                    .append("\",\"span\":")
                    .append(span);
            if (grade != null) b.append(",\"grade\":\"").append(grade).append('"');
            if (ctx != null) b.append(",\"ctx\":\"").append(ctx).append('"');
            src.refs.add(b.append('}').toString());
        }
    }
}
