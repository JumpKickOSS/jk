// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.jsonl.JsonFields;
import cc.jumpkick.pack.LangClasses.Shape;
import cc.jumpkick.pack.LangSource.Tok;
import java.io.BufferedWriter;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStreamWriter;
import java.io.Writer;
import java.nio.channels.FileChannel;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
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
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.objectweb.asm.ClassReader;
import org.objectweb.asm.Opcodes;
import org.objectweb.asm.Type;
import org.objectweb.asm.tree.AbstractInsnNode;
import org.objectweb.asm.tree.AnnotationNode;
import org.objectweb.asm.tree.ClassNode;
import org.objectweb.asm.tree.FieldNode;
import org.objectweb.asm.tree.LineNumberNode;
import org.objectweb.asm.tree.MethodInsnNode;
import org.objectweb.asm.tree.MethodNode;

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
 * a call of {@code register} is the next {@code register} token on its line, a constructor's the
 * next one written as a call of one. An instruction whose
 * name no token spells there is the compiler's own (a null check, a string concatenation, an
 * iterator) and gives no fact. Declarations are found the same way from the source text: a
 * function's {@code fun} line before its first instruction, a property's {@code val} or {@code
 * var}, a type's {@code class}, {@code object} or {@code interface}.
 *
 * <p>What the compiler did not bind is not claimed as bound unless the code proves the target.
 * Groovy's dynamic calls ({@code invokedynamic} through Groovy's {@code IndyInterface}) name a
 * method, not its owner, and are dispatched at run time on the run-time classes. A call is bound
 * when its receiver's run-time class is known ({@link GroovyTypes}: a class literal's static call,
 * a {@code new T()}, a local or field assigned once from one) and the method is decided: the only
 * one of its name and arity, or the overload whose parameters are exactly the arguments' run-time
 * classes (a string literal, a {@code def} local assigned once from one). Otherwise, on a class
 * the compiler or the code shows as the receiver, it is graded inferred (ambiguous over the
 * overloads the arguments' types allow); with no known receiver it is a name mention the linker
 * grades. Both carry the context {@code dynamic Groovy}, which answers name. A {@code
 * @CompileStatic} call is bound, as Kotlin's are.
 *
 * <p>What kotlinc leaves no exact trace of is said. An inline function's body is copied into its
 * callers and a {@code const val}'s value into its readers, so their declarations are marked {@code
 * partial}: no answer about one is complete, nor about a {@code @JvmName} function, which another
 * member's Kotlin calls by a name its classes do not hold. The marker variable kotlinc leaves beside a copied
 * body names the function, and each spelling of that name in the method is a name mention the
 * linker grades. A call Kotlin writes by a convention that spells no name ({@code a[i]}, {@code a +
 * b}, a delegated property's {@code getValue}) is a lead on its whole line, inferred.
 *
 * <p>A type a source spells where no instruction names it (a local's, a type argument, a cast the
 * compiler left out) is found by the source's names too ({@link LangTypeNames}).
 *
 * <p>A constant of another class (Java's {@code static final}) that either language copies is found by
 * the source's names ({@link LangConstants}).
 *
 * <p>A lambda handed to an inline function that keeps it ({@code sortedBy { it.name }}) is compiled
 * into a copy of that function's own class ({@link LangCopies}), whose lines only its source map
 * places ({@link LangSmap}). A use there that nothing places is a lead on its caller's name.
 *
 * <p>Dynamic Groovy's property reads and writes are {@link LangGroovyProperties}'.
 *
 * <p>Not read: a method's name computed at run time ({@code b."$name"()}), a property asked for by a
 * method ({@code b[name]}, {@code b.getProperty(name)}).
 */
final class LangFacts {

    private LangFacts() {}

    /** Changes whenever the facts written for some source change. */
    static final String VERSION = "8";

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

    private static final Set<String> KOTLIN_TYPE_WORDS =
            Set.of("class", "interface", "object", "trait", "enum", "record");

    /** In {@link Reader#decl}'s access flags, above ASM's own: the declaration is marked partial. */
    private static final int PARTIAL = 1 << 30;

    private static final Set<String> KOTLIN_MEMBER_WORDS = Set.of("fun", "val", "var");

    /** What a Groovy field's name follows when it is no class's name. */
    private static final Set<String> GROOVY_FIELD_WORDS = Set.of(
            "def",
            "final",
            "static",
            "private",
            "protected",
            "public",
            "volatile",
            "transient",
            "boolean",
            "byte",
            "char",
            "short",
            "int",
            "long",
            "float",
            "double");

    private static final Set<String> KOTLIN_MODIFIERS = Set.of(
            "public",
            "private",
            "protected",
            "internal",
            "open",
            "final",
            "abstract",
            "override",
            "inline",
            "infix",
            "operator",
            "suspend",
            "tailrec",
            "external",
            "const",
            "lateinit",
            "actual",
            "expect");

    private static final Pattern IMPORT =
            Pattern.compile("(?m)^[ \\t]*import\\s+(static\\s+)?([\\w.]+)(?:\\.\\*)?(?:\\s+as\\s+\\w+)?\\s*;?");

    private static final Pattern GROOVY_CLOSURE = Pattern.compile("^_(.+?)_closure\\d+$");

    // ---- entry ---------------------------------------------------------------------------------

    /**
     * Appends the facts of {@code sources} (Kotlin or Groovy, member-relative paths written) read
     * from {@code classDirs} to {@code to}, the compile's graph report before it is published
     * ({@link GraphFacts#part}); {@code lookup} is where the classes they use are read from (outputs
     * and the classpath), {@code libraries} the classpath entries that are packages. A failure loses
     * these facts, not the compile, and leaves {@code to} as it was.
     */
    static void append(
            Path to,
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
        long before = -1;
        try (LangClasses classes = new LangClasses(classDirs, lookup, libraries)) {
            Map<String, String> lines = facts(memberDir, sources, classDirs, classes);
            if (to.getParent() != null) Files.createDirectories(to.getParent());
            before = Files.exists(to) ? Files.size(to) : 0;
            try (Writer out = new BufferedWriter(new OutputStreamWriter(
                    Files.newOutputStream(to, StandardOpenOption.CREATE, StandardOpenOption.APPEND),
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
            if (before >= 0) {
                // No half line of these facts in what is published: javac's lines alone.
                try (FileChannel ch = FileChannel.open(to, StandardOpenOption.WRITE)) {
                    ch.truncate(before);
                } catch (IOException | RuntimeException refused) {
                    try {
                        Files.deleteIfExists(to); // nothing half written goes out: an empty report
                    } catch (IOException ignored) {
                        // a disk that refuses this refuses the publish too
                    }
                }
            }
        }
    }

    /** Each source's fragment line, by member-relative path. */
    static Map<String, String> facts(Path memberDir, List<Path> sources, List<Path> classDirs, LangClasses classes)
            throws IOException {
        Path base = memberDir.toAbsolutePath().normalize();
        Map<String, List<LangSource>> byName = new HashMap<>();
        TreeMap<String, LangSource> byRel = new TreeMap<>();
        for (Path s : sources) {
            Path abs = s.toAbsolutePath().normalize();
            byte[] bytes;
            try {
                bytes = Files.readAllBytes(abs);
            } catch (IOException gone) {
                continue;
            }
            String rel = GraphFacts.relative(base, abs);
            LangSource src = new LangSource(
                    rel, new String(bytes, StandardCharsets.UTF_8), "sha256:" + Hashing.sha256Hex(bytes));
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
        LangCopies copies = new LangCopies(nodes);
        for (ClassNode cn : nodes) {
            if (LangCopies.copied(cn.name)) {
                LangCopies.Caller caller = copies.caller(cn);
                LangSource src = caller != null ? sourceOf(caller.in(), byName) : anyKotlin(cn, byRel.values());
                if (src != null) src.copies.put(cn, caller);
                continue;
            }
            LangSource src = sourceOf(cn, byName);
            if (src != null) src.classes.add(cn);
        }
        GroovyTypes types = new GroovyTypes(classes, nodes);
        for (ClassNode cn : nodes) LangCallSites.rewrite(cn, types);
        Map<String, String> renamed = new HashMap<>();
        for (LangSource src : byRel.values()) src.renamed.forEach((jvm, t) -> renamed.put(jvm, t.text()));
        Map<String, String> out = new LinkedHashMap<>();
        for (LangSource src : byRel.values()) {
            try {
                new Reader(src, classes, types, renamed).read();
                out.put(src.rel, src.fragment());
            } catch (RuntimeException e) {
                Log.warn("pack-host: no graph facts for " + src.rel, e);
            }
        }
        return out;
    }

    /** The source a class was compiled from: of its file's name, in its package. */
    private static @Nullable LangSource sourceOf(ClassNode cn, Map<String, List<LangSource>> byName) {
        if (cn.sourceFile == null) return null;
        String pkg = pkgOf(cn);
        for (LangSource s : byName.getOrDefault(cn.sourceFile, List.of())) if (s.pkg.equals(pkg)) return s;
        return null;
    }

    /** Where the uses of a copy whose caller is not known are told: a Kotlin source of its package, else any. */
    private static @Nullable LangSource anyKotlin(ClassNode copy, Collection<LangSource> sources) {
        LangSource any = null;
        for (LangSource s : sources) {
            if (!s.kotlin) continue;
            if (s.pkg.equals(pkgOf(copy))) return s;
            if (any == null) any = s;
        }
        return any;
    }

    private static String pkgOf(ClassNode cn) {
        int slash = cn.name.lastIndexOf('/');
        return slash < 0 ? "" : cn.name.substring(0, slash).replace('/', '.');
    }

    /** The kind kotlinc wrote in a class's {@code @Metadata} ({@code k}): 0 when it is no Kotlin class. */
    static int kotlinKind(ClassNode cn) {
        for (AnnotationNode a : annotations(cn.visibleAnnotations, cn.invisibleAnnotations)) {
            if (!METADATA.equals(a.desc) || a.values == null) continue;
            for (int i = 0; i + 1 < a.values.size(); i += 2) {
                if ("k".equals(a.values.get(i)) && a.values.get(i + 1) instanceof Integer k) return k;
            }
            return 1;
        }
        return 0;
    }

    /** {@code getFoo}, {@code isFoo}, {@code setFoo} name property {@code foo} ({@code isFoo} for Kotlin's {@code isFoo}). */
    /** The property an accessor named {@code method} is for ({@code getName} → {@code name}), or null. */
    static @Nullable String propertyOf(String method) {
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

    static List<AnnotationNode> annotations(
            @Nullable List<AnnotationNode> visible, @Nullable List<AnnotationNode> invisible) {
        List<AnnotationNode> out = new ArrayList<>();
        if (visible != null) out.addAll(visible);
        if (invisible != null) out.addAll(invisible);
        return out;
    }

    // ---- reading one source's classes ----------------------------------------------------------

    private static final class Reader {
        private final LangSource src;
        private final LangClasses cls;
        private final LangCodeRefs codeRefs;
        private final String pkgSym;

        Reader(LangSource src, LangClasses cls, GroovyTypes types, Map<String, String> renamed) {
            this.src = src;
            this.cls = cls;
            this.codeRefs = new LangCodeRefs(src, cls, types, renamed);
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
            for (ClassNode cn : named) codeRefs.code(cn, null);
            for (ClassNode cn : local) codeRefs.code(cn, holderOfLocal(cn));
            src.copies.forEach((cn, caller) -> {
                String holder = caller == null ? null : holderOf(caller);
                Tok at = holder == null ? null : declared.get(holder);
                codeRefs.copy(cn, holder, at, line -> inlineBody(line, holder));
            });
            LangNames names = new LangNames(src, cls);
            new LangTypeNames(src, cls, names).read(this::holderAt);
            new LangConstants(src, cls, names).read(codeRefs.holders);
        }

        /** The declaration a type's name at {@code t} is part of: the one whose code or name is on its line, else its class. */
        private @Nullable String holderAt(Tok t) {
            String on = codeRefs.holders.get(t.line());
            if (on != null) return on;
            for (Map.Entry<String, Tok> d : declared.entrySet())
                if (d.getValue().line() == t.line()) return d.getKey();
            String inner = null;
            int at = -1;
            for (Map.Entry<String, int[]> e : extents.entrySet()) {
                int[] x = e.getValue();
                if (t.start() < x[0] || t.start() >= x[1] || x[0] <= at) continue;
                at = x[0];
                inner = e.getKey();
            }
            return inner == null ? null : cls.typeId(inner);
        }

        /** The declaration whose code asked for a copy. */
        private @Nullable String holderOf(LangCopies.Caller caller) {
            if (isLocal(caller.in())) return holderOfLocal(caller.in());
            if (caller.method() != null) return codeRefs.holderOf(caller.in(), caller.method());
            return kotlinKind(caller.in()) == 2 ? null : cls.typeId(caller.in().name);
        }

        /** Whether {@code line} is in the body of an inline function of this source other than {@code holder}: its uses are its own. */
        private boolean inlineBody(int line, @Nullable String holder) {
            int at = src.lineStarts[line - 1];
            for (Map.Entry<String, int[]> e : inlineBodies.entrySet()) {
                int[] ext = e.getValue();
                if (at >= ext[0] && at < ext[1] && !e.getKey().equals(holder)) return true;
            }
            return false;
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
            Matcher m = LangSource.PACKAGE.matcher(src.code);
            if (!m.find()) return;
            int s = m.start(1);
            int e = m.end(1);
            src.packageDecl(pkgSym, s, e, m.start(), m.end());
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
                    src.ref(null, to, "import", src.span(at, end), null, null);
                    break;
                }
            }
        }

        // ---- declarations ----------------------------------------------------------------------

        private final Map<String, Tok> typeToks = new HashMap<>();
        private final Map<String, int[]> extents = new HashMap<>();
        private final Map<String, Tok> declared = new LinkedHashMap<>(); // a declaration's name, by its symbol
        private final Map<String, int[]> inlineBodies = new HashMap<>(); // the inline functions' extents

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
            Map<String, Tok> props = fields(cn, within, owner, parent);
            Map<String, Integer> firstLines = new HashMap<>();
            for (MethodNode m : cn.methods) firstLines.put(m.name + m.desc, firstLine(m));
            for (MethodNode m : cn.methods)
                method(cn, m, typeTok, within, owner, parent, facade, generated, props, firstLines);
            bridges(cn, within, firstLines);
        }

        /** A class's fields, each declared at its property's name; returns the names' tokens by field. */
        private Map<String, Tok> fields(
                ClassNode cn, int @Nullable [] within, @Nullable String owner, @Nullable String parent) {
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
                        f.access | (modified(t, "const") ? PARTIAL : 0));
                annotationRefs(sym, t, f.visibleAnnotations, f.invisibleAnnotations);
                typeRefs(sym, t, f.signature != null ? f.signature : f.desc);
            }
            return props;
        }

        /**
         * A method, constructor or accessor, declared at its name's token (an accessor at its
         * property's, which it declares when no field backs it); its annotations, types and overrides.
         */
        private void method(
                ClassNode cn,
                MethodNode m,
                @Nullable Tok typeTok,
                int @Nullable [] within,
                @Nullable String owner,
                @Nullable String parent,
                boolean facade,
                Set<String> generated,
                Map<String, Tok> props,
                Map<String, Integer> firstLines) {
            // An inline function with a reified type is synthetic: its marker says the author wrote it.
            boolean reified = src.kotlin && LangCodeRefs.marks(m, m.name);
            if (m.name.equals("<clinit>") || (m.access & Opcodes.ACC_BRIDGE) != 0) return;
            if ((m.access & Opcodes.ACC_SYNTHETIC) != 0 && !reified) return;
            if (m.name.contains("$") && !m.name.startsWith("<")) return;
            String sym = cls.methodId(cn.name, m.name, m.desc);
            if (sym == null) return;
            boolean ctor = m.name.equals("<init>");
            if (ctor && facade) return;
            String prop = propertyOf(m.name);
            Tok t;
            Tok jvmNamed = null; // another member's Kotlin calls it by a name its classes do not hold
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
                if (t == null) t = jvmNamed = src.renamed.get(m.name);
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
                if (t == null && generated.contains(m.name)) return;
            }
            if (t == null) return;
            if (!implicit && sub == null) src.claimed.add(t);
            String name = ctor
                    ? cls.simpleName(cn.name)
                    : jvmNamed != null ? jvmNamed.text() : src.kotlin ? LangCodeRefs.spelled(m.name) : m.name;
            int[] ext = implicit || sub != null ? lineExtent(t) : extentFrom(t);
            if (!ctor && modified(t, "inline")) inlineBodies.put(sym, ext);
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
                    m.access
                            | (implicit ? 0x10000 : 0)
                            | (jvmNamed != null || !ctor && modified(t, "inline") ? PARTIAL : 0));
            annotationRefs(sym, t, m.visibleAnnotations, m.invisibleAnnotations);
            if (!implicit && sub == null) typeRefs(sym, t, m.signature != null ? m.signature : m.desc);
            if (!ctor && (m.access & (Opcodes.ACC_STATIC | Opcodes.ACC_PRIVATE)) == 0) overrides(cn, m, sym, t);
        }

        /** What each bridge's target overrides (a generic override: compareTo(Foo) over compareTo(Object)). */
        private void bridges(ClassNode cn, int @Nullable [] within, Map<String, Integer> firstLines) {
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

        /** Whether Kotlin modifier {@code word} stands before the {@code fun}, {@code val} or {@code var} naming {@code name}. */
        private boolean modified(Tok name, String word) {
            if (!src.kotlin) return false;
            Tok p = src.prev(name);
            while (p != null && !KOTLIN_MEMBER_WORDS.contains(p.text())) {
                if (p.line() < name.line() - 2) return false;
                p = src.prev(p);
            }
            for (p = p == null ? null : src.prev(p);
                    p != null && KOTLIN_MODIFIERS.contains(p.text());
                    p = src.prev(p)) {
                if (p.text().equals(word)) return true;
            }
            return false;
        }

        private static int firstLine(MethodNode m) {
            int min = Integer.MAX_VALUE;
            for (AbstractInsnNode in : m.instructions) {
                if (in instanceof LineNumberNode ln && ln.line < min) min = ln.line;
            }
            return min == Integer.MAX_VALUE ? -1 : min;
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
                            && (after == '=' || after == ';' || after == 0 || after == '}' || declaresAlone(p, t))
                            && p.line() == t.line()
                            && !p.text().equals("return")
                            && !p.text().equals("new")) {
                        return t;
                    }
                }
            }
            return fallback;
        }

        /** Whether {@code name} ends its line after a type or a modifier: a Groovy property with no value. */
        private boolean declaresAlone(Tok before, Tok name) {
            String rest = src.code.substring(name.end(), lineEnd(name.end()));
            return rest.isBlank()
                    && (Character.isUpperCase(before.text().charAt(0)) || GROOVY_FIELD_WORDS.contains(before.text()));
        }

        /** A function's name: Kotlin's after {@code fun} on its line, Groovy's followed by {@code (}, nearest before its first line. */
        private @Nullable Tok functionToken(String name, int @Nullable [] within, int firstLine) {
            String spelled = LangCodeRefs.spelled(name);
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
            declared.put(sym, t);
            int xs = Math.min(extent[0], t.start());
            int xe = Math.max(extent[1], t.end());
            JsonFields d = JsonFields.object()
                    .number("sym", src.sym(sym))
                    .string("kind", kind)
                    .optionalString("sub", sub)
                    .string("name", name)
                    .optionalString("vis", vis)
                    .token("span", src.span(t.start(), t.end()))
                    .token("extent", src.span(xs, xe));
            if (parent != null) d.number("parent", src.sym(parent));
            String sig = signature(t, extent);
            d.optionalNonEmptyString("sig", (access & 0x10000) == 0 ? sig : null);
            d.optionalNonEmptyString("doc", doc(xs));
            List<String> tags = new ArrayList<>();
            if ((access & Opcodes.ACC_STATIC) != 0 && !kind.equals("constant")) tags.add("static");
            if ((access & Opcodes.ACC_ABSTRACT) != 0 && kind.equals("method")) tags.add("abstract");
            for (AnnotationNode a : annotations(visible, invisible)) {
                if (compilerAnnotation(a.desc)) continue;
                tags.add("@" + cls.simpleName(Type.getType(a.desc).getInternalName()));
            }
            if ((access & 0x10000) != 0) tags.add("implicit");
            tags.sort(null);
            d.optionalArray("tags", tags);
            if ((access & PARTIAL) != 0) d.bool("partial", true);
            src.decls.add(d.finish());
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
                        src.ref(from, to, "reference", src.span(t.start(), t.end()), "annotation", null);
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
                if (t != null) src.ref(sym, to, s[1], src.span(t.start(), t.end()), null, null);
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
                    if (t.text().equals(simple)) src.ref(from, to, "type", src.span(t.start(), t.end()), null, null);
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
            List<Shape> supers = new ArrayList<>(cls.supertypes(owner));
            // Object's too: string templates, a hash table and a log call its methods where no source shows it.
            Shape object = cls.shape("java/lang/Object");
            if (object != null) supers.add(object);
            for (Shape s : supers) {
                for (MethodNode sm : s.methods()) {
                    if (!sm.name.equals(name) || !sm.desc.equals(desc)) continue;
                    if ((sm.access & (Opcodes.ACC_STATIC | Opcodes.ACC_PRIVATE | Opcodes.ACC_SYNTHETIC)) != 0) continue;
                    if (s.forwards().containsKey(sm.name + sm.desc)) continue; // no source writes it
                    String to = cls.methodId(s.name(), sm.name, sm.desc);
                    if (to != null && !to.equals(sym))
                        src.ref(sym, to, "overrides", src.span(t.start(), t.end()), null, null);
                }
            }
        }

        private static @Nullable String visibility(int access) {
            if ((access & Opcodes.ACC_PUBLIC) != 0) return "public";
            if ((access & Opcodes.ACC_PROTECTED) != 0) return "protected";
            if ((access & Opcodes.ACC_PRIVATE) != 0) return "private";
            return "package";
        }
    }
}
