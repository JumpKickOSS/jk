// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.EnvValues;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.java.compiler.References;
import cc.jumpkick.jsonl.MiniJson;
import com.sun.source.tree.AnnotationTree;
import com.sun.source.tree.ClassTree;
import com.sun.source.tree.CompilationUnitTree;
import com.sun.source.tree.ImportTree;
import com.sun.source.tree.LineMap;
import com.sun.source.tree.MethodTree;
import com.sun.source.tree.ModifiersTree;
import com.sun.source.tree.NewClassTree;
import com.sun.source.tree.ParameterizedTypeTree;
import com.sun.source.tree.Tree;
import com.sun.source.tree.VariableTree;
import com.sun.source.util.JavacTask;
import com.sun.source.util.SourcePositions;
import com.sun.source.util.TaskEvent;
import com.sun.source.util.TaskListener;
import com.sun.source.util.TreePath;
import com.sun.source.util.Trees;
import java.io.BufferedReader;
import java.io.BufferedWriter;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStreamWriter;
import java.io.Writer;
import java.lang.reflect.Field;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collection;
import java.util.HashMap;
import java.util.HashSet;
import java.util.IdentityHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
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
import javax.lang.model.element.ElementKind;
import javax.lang.model.element.ExecutableElement;
import javax.lang.model.element.Modifier;
import javax.lang.model.element.NestingKind;
import javax.lang.model.element.PackageElement;
import javax.lang.model.element.TypeElement;
import javax.lang.model.type.ArrayType;
import javax.lang.model.type.DeclaredType;
import javax.lang.model.type.TypeKind;
import javax.lang.model.type.TypeMirror;
import javax.lang.model.util.Elements;
import javax.lang.model.util.Types;
import javax.tools.FileObject;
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
    static final String VERSION = "1";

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
        return c == null ? null : new TaskNames(task, c);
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
            out.append("{\"unit\":").append(q(path));
            out.append(",\"tier\":\"exact\",\"extractor\":\"")
                    .append(EXTRACTOR)
                    .append("\",\"version\":\"")
                    .append(VERSION);
            out.append("\",\"files\":[{\"path\":").append(q(path));
            out.append(",\"digest\":\"").append(digest).append("\",\"kind\":\"code\"}],\"symbols\":[");
            for (int i = 0; i < symbols.size(); i++) {
                if (i > 0) out.append(',');
                out.append(q(symbols.get(i)));
            }
            out.append("],\"decls\":[");
            join(out, decls);
            out.append("],\"refs\":[");
            join(out, refs);
            out.append("]}");
        }

        private static void join(Appendable out, Collection<String> parts) throws IOException {
            boolean first = true;
            for (String p : parts) {
                if (!first) out.append(',');
                first = false;
                out.append(p);
            }
        }
    }

    // ---- one javac run -------------------------------------------------------------------

    /** The names of one javac task; javac calls it on one thread. */
    private static final class TaskNames implements References.Names {
        private final Collected out;
        private final Trees trees;
        private final Elements elements;
        private final Types types;
        private final SourcePositions positions;
        private final Map<CompilationUnitTree, FileFacts> units = new IdentityHashMap<>();
        private final Map<Element, String> globals = new HashMap<>();
        private final Map<Tree, Element> holders = new IdentityHashMap<>();
        private final Map<TypeElement, String[]> origins = new HashMap<>();

        TaskNames(JavacTask task, Collected out) {
            this.out = out;
            this.trees = Trees.instance(task);
            this.elements = task.getElements();
            this.types = task.getTypes();
            this.positions = trees.getSourcePositions();
            // Every unit javac enters has facts, if only its package: a package-info.java names
            // nothing, and without a fragment it stayed syntactic (231 files on jk's tree, every
            // answer there "mixed").
            task.addTaskListener(new TaskListener() {
                @Override
                public void finished(TaskEvent e) {
                    if (e.getKind() == TaskEvent.Kind.ENTER && e.getCompilationUnit() != null) {
                        try {
                            unit(e.getCompilationUnit());
                        } catch (RuntimeException ignored) {
                            // A unit we cannot read gets no facts; the compile goes on.
                        }
                    }
                }
            });
        }

        @Override
        public void name(char kind, Element element, int start, int end, TreePath path, CompilationUnitTree cu) {
            try {
                FileFacts ff = unit(cu);
                if (ff != null) take(ff, kind, element, start, end, path, cu);
            } catch (RuntimeException e) {
                // A fact we cannot build is left out; the compile goes on.
            }
        }

        private @Nullable FileFacts unit(CompilationUnitTree cu) {
            FileFacts ff = units.get(cu);
            if (ff != null || units.containsKey(cu)) return ff;
            try {
                Path source =
                        Path.of(cu.getSourceFile().toUri()).toAbsolutePath().normalize();
                ff = new FileFacts(
                        source, cu.getSourceFile().getCharContent(true).toString(), cu.getLineMap());
                packageDecl(ff, cu);
                out.files.put(source, ff);
            } catch (IOException | RuntimeException unreadable) {
                ff = null;
            }
            units.put(cu, ff);
            return ff;
        }

        private void packageDecl(FileFacts ff, CompilationUnitTree cu) {
            if (cu.getPackage() == null) return;
            Tree name = cu.getPackageName();
            String pkg = name.toString();
            int s = (int) positions.getStartPosition(cu, name);
            int e = (int) positions.getEndPosition(cu, name);
            int x = (int) positions.getStartPosition(cu, cu.getPackage());
            int xe = (int) positions.getEndPosition(cu, cu.getPackage());
            String sym = "java . . . " + namespaces(pkg);
            ff.decls.add("{\"sym\":" + ff.sym(sym) + ",\"kind\":\"module\",\"sub\":\"package\",\"name\":" + q(pkg)
                    + ",\"span\":" + ff.span(s, e) + ",\"extent\":" + ff.span(x, xe) + "}");
        }

        private void take(
                FileFacts ff, char kind, Element el, int start, int end, TreePath path, CompilationUnitTree cu) {
            if (kind == 'd') {
                declare(ff, el, start, end, path, cu);
                return;
            }
            ElementKind k = el.getKind();
            if (k == ElementKind.PACKAGE || k == ElementKind.MODULE) return;
            String to = symbol(ff, el);
            if (to == null) return;
            // A Javadoc link belongs to the declaration it documents (the path is that declaration).
            String from = kind == 'j' ? holder(ff, path) : holder(ff, path.getParentPath());
            String span = ff.span(start, end);
            Tree leaf = path.getLeaf();
            TreePath up = path.getParentPath();
            String rel;
            String ctx = null;
            if (kind == 'w') {
                rel = "write";
            } else if (kind == 'j') {
                rel = "reference";
                ctx = "doc";
            } else if (inImport(path)) {
                rel = "import";
            } else if (k == ElementKind.METHOD || k == ElementKind.CONSTRUCTOR) {
                rel = "call";
            } else if (isType(k)) {
                rel = typeUse(path, leaf, up);
                if (rel.equals("annotation")) {
                    rel = "reference";
                    ctx = "annotation";
                }
                // `new T(…)`: the type, and a call of the constructor javac chose.
                NewClassTree nc = newClassOf(leaf, up);
                if (nc != null && up != null) {
                    TreePath ncPath = nc == up.getLeaf() ? up : up.getParentPath();
                    Element ctor = ncPath == null ? null : trees.getElement(ncPath);
                    if (ctor != null && ctor.getKind() == ElementKind.CONSTRUCTOR && nc.getClassBody() == null) {
                        String c = symbol(ff, ctor);
                        if (c != null) ref(ff, from, c, "call", span, null);
                    }
                }
            } else {
                rel = "read";
            }
            ref(ff, from, to, rel, span, ctx);
        }

        private static void ref(
                FileFacts ff, @Nullable String from, String to, String rel, String span, @Nullable String ctx) {
            StringBuilder b = new StringBuilder(64);
            b.append('{');
            if (from != null) b.append("\"from\":").append(ff.sym(from)).append(',');
            b.append("\"to\":")
                    .append(ff.sym(to))
                    .append(",\"rel\":\"")
                    .append(rel)
                    .append("\",\"span\":")
                    .append(span);
            if (ctx != null) b.append(",\"ctx\":\"").append(ctx).append('"');
            ff.refs.add(b.append('}').toString());
        }

        private static boolean inImport(TreePath path) {
            for (TreePath p = path; p != null; p = p.getParentPath()) {
                Tree t = p.getLeaf();
                if (t instanceof ImportTree) return true;
                if (t instanceof ClassTree || t instanceof MethodTree) return false;
            }
            return false;
        }

        /** How a type name is used: a supertype clause, an annotation, else a type use. */
        private static String typeUse(TreePath path, Tree leaf, @Nullable TreePath up) {
            Tree node = leaf;
            TreePath at = up;
            // `extends Foo<Bar>`: the name's parent is the parameterized type.
            if (at != null && at.getLeaf() instanceof ParameterizedTypeTree pt && pt.getType() == node) {
                node = pt;
                at = at.getParentPath();
            }
            if (at == null) return "type";
            Tree parent = at.getLeaf();
            if (parent instanceof AnnotationTree a && a.getAnnotationType() == node) return "annotation";
            if (parent instanceof ClassTree c) {
                boolean iface = c.getKind() == Tree.Kind.INTERFACE || c.getKind() == Tree.Kind.ANNOTATION_TYPE;
                if (c.getExtendsClause() == node) return "inherits";
                for (Tree t : c.getImplementsClause()) {
                    if (t == node) return iface ? "inherits" : "implements";
                }
            }
            return "type";
        }

        private static @Nullable NewClassTree newClassOf(Tree leaf, @Nullable TreePath up) {
            if (up == null) return null;
            Tree parent = up.getLeaf();
            if (parent instanceof NewClassTree nc && nc.getIdentifier() == leaf) return nc;
            if (parent instanceof ParameterizedTypeTree pt && pt.getType() == leaf) {
                TreePath upper = up.getParentPath();
                if (upper != null && upper.getLeaf() instanceof NewClassTree nc && nc.getIdentifier() == parent)
                    return nc;
            }
            return null;
        }

        // ---- declarations ------------------------------------------------------------

        private void declare(FileFacts ff, Element named, int start, int end, TreePath path, CompilationUnitTree cu) {
            Tree leaf = path.getLeaf();
            Element el = named;
            boolean implicit = false;
            if (leaf instanceof MethodTree) {
                Element m = trees.getElement(path);
                if (m != null) el = m;
                // A default constructor's tree is javac's: it is declared at its class's name.
                implicit = m != null
                        && m.getKind() == ElementKind.CONSTRUCTOR
                        && named.getKind() != ElementKind.CONSTRUCTOR
                        && positions.getEndPosition(cu, leaf) <= positions.getStartPosition(cu, leaf) + 1;
            }
            String sym = symbol(ff, el);
            if (sym == null) return;
            ElementKind k = el.getKind();
            String kind;
            String sub = null;
            switch (k) {
                case CLASS -> {
                    kind = "type";
                    sub = "class";
                }
                case INTERFACE -> {
                    kind = "interface";
                    sub = "interface";
                }
                case ENUM -> {
                    kind = "enum";
                    sub = "enum";
                }
                case RECORD -> {
                    kind = "type";
                    sub = "record";
                }
                case ANNOTATION_TYPE -> {
                    kind = "interface";
                    sub = "annotation";
                }
                case METHOD -> {
                    kind = "method";
                    if (el.getEnclosingElement().getKind() == ElementKind.ANNOTATION_TYPE) sub = "element";
                }
                case CONSTRUCTOR -> {
                    kind = "constructor";
                    if (leaf instanceof MethodTree mt && isCompact(mt, cu)) sub = "compact";
                }
                case FIELD -> kind = constantField(el) ? "constant" : "field";
                case ENUM_CONSTANT -> {
                    kind = "constant";
                    sub = "enum-constant";
                }
                case RECORD_COMPONENT -> {
                    kind = "field";
                    sub = "component";
                }
                case PARAMETER, EXCEPTION_PARAMETER -> kind = "parameter";
                case TYPE_PARAMETER -> {
                    kind = "parameter";
                    sub = "type-parameter";
                }
                case LOCAL_VARIABLE, RESOURCE_VARIABLE, BINDING_VARIABLE -> kind = "variable";
                default -> {
                    return;
                }
            }
            boolean local = sym.startsWith("local ");
            String parent = parentOf(ff, el, path);
            StringBuilder b = new StringBuilder(128);
            b.append("{\"sym\":")
                    .append(ff.sym(sym))
                    .append(",\"kind\":\"")
                    .append(kind)
                    .append('"');
            if (sub != null) b.append(",\"sub\":\"").append(sub).append('"');
            b.append(",\"name\":")
                    .append(q(
                            el.getKind() == ElementKind.CONSTRUCTOR
                                    ? el.getEnclosingElement().getSimpleName().toString()
                                    : el.getSimpleName().toString()));
            String vis = local && !isMember(k) ? null : visibility(el);
            if (vis != null) b.append(",\"vis\":\"").append(vis).append('"');
            b.append(",\"span\":").append(ff.span(start, end));
            int xs = (int) positions.getStartPosition(cu, leaf);
            int xe = (int) positions.getEndPosition(cu, leaf);
            if (implicit || xs < 0 || xe < xs) {
                xs = start;
                xe = end;
            }
            b.append(",\"extent\":").append(ff.span(xs, xe));
            if (parent != null) b.append(",\"parent\":").append(ff.sym(parent));
            if (isMember(k) || isType(k)) {
                String sig = implicit ? null : signature(ff, leaf, cu, xs, xe);
                if (sig != null && !sig.isEmpty()) b.append(",\"sig\":").append(q(sig));
                String doc = doc(el);
                if (doc != null && !doc.isEmpty()) b.append(",\"doc\":").append(q(doc));
                List<String> tags = tags(el, implicit);
                if (!tags.isEmpty()) {
                    b.append(",\"tags\":[");
                    for (int i = 0; i < tags.size(); i++) {
                        if (i > 0) b.append(',');
                        b.append(q(tags.get(i)));
                    }
                    b.append(']');
                }
            }
            ff.decls.add(b.append('}').toString());
            if (k == ElementKind.METHOD) overrides(ff, (ExecutableElement) el, sym, ff.span(start, end));
        }

        private boolean isCompact(MethodTree mt, CompilationUnitTree cu) {
            // A compact canonical constructor has no parameter list in the source.
            long s = positions.getStartPosition(cu, mt);
            long b = mt.getBody() == null ? -1 : positions.getStartPosition(cu, mt.getBody());
            if (s < 0 || b < 0) return false;
            String head = cu.getSourceFile() == null ? "" : textOf(cu, (int) s, (int) b);
            return !head.contains("(");
        }

        private String textOf(CompilationUnitTree cu, int s, int e) {
            FileFacts ff = units.get(cu);
            if (ff == null || s < 0 || e > ff.text.length() || e < s) return "";
            return ff.text.substring(s, e);
        }

        private static boolean isMember(ElementKind k) {
            return switch (k) {
                case METHOD, CONSTRUCTOR, FIELD, ENUM_CONSTANT, RECORD_COMPONENT -> true;
                default -> false;
            };
        }

        private static boolean isType(ElementKind k) {
            return k.isClass() || k.isInterface();
        }

        private static boolean constantField(Element el) {
            Set<Modifier> mods = el.getModifiers();
            Element owner = el.getEnclosingElement();
            return mods.contains(Modifier.STATIC) && mods.contains(Modifier.FINAL)
                    || owner != null && owner.getKind().isInterface();
        }

        private static @Nullable String visibility(Element el) {
            Set<Modifier> mods = el.getModifiers();
            if (mods.contains(Modifier.PUBLIC)) return "public";
            if (mods.contains(Modifier.PROTECTED)) return "protected";
            if (mods.contains(Modifier.PRIVATE)) return "private";
            Element owner = el.getEnclosingElement();
            if (owner != null && owner.getKind().isInterface()) return "public";
            if (el.getKind() == ElementKind.ENUM_CONSTANT) return "public";
            if (el.getKind() == ElementKind.RECORD_COMPONENT) return "private";
            return "package";
        }

        private static List<String> tags(Element el, boolean implicit) {
            List<String> out = new ArrayList<>();
            for (Modifier m : el.getModifiers()) {
                switch (m) {
                    case PUBLIC, PROTECTED, PRIVATE -> {}
                    default -> out.add(m.toString().toLowerCase(Locale.ROOT));
                }
            }
            for (var a : el.getAnnotationMirrors()) {
                out.add("@" + a.getAnnotationType().asElement().getSimpleName());
            }
            if (implicit) out.add("implicit");
            return out;
        }

        /** The header from the first modifier after the annotations up to the body, on one line. */
        private @Nullable String signature(FileFacts ff, Tree leaf, CompilationUnitTree cu, int xs, int xe) {
            int from = xs;
            ModifiersTree mods = leaf instanceof ClassTree c
                    ? c.getModifiers()
                    : leaf instanceof MethodTree m
                            ? m.getModifiers()
                            : leaf instanceof VariableTree v ? v.getModifiers() : null;
            if (mods != null && !mods.getAnnotations().isEmpty()) {
                int after = (int) positions.getEndPosition(
                        cu, mods.getAnnotations().get(mods.getAnnotations().size() - 1));
                if (after > from) from = after;
            }
            int to = xe;
            if (leaf instanceof MethodTree m && m.getBody() != null) {
                to = (int) positions.getStartPosition(cu, m.getBody());
            } else if (leaf instanceof ClassTree) {
                int brace = ff.text.indexOf('{', from);
                if (brace >= 0 && brace < xe) to = brace;
            } else if (leaf instanceof VariableTree v && v.getInitializer() != null) {
                int init = (int) positions.getStartPosition(cu, v.getInitializer());
                int eq = init > from ? ff.text.lastIndexOf('=', init) : -1;
                if (eq > from) to = eq;
            }
            if (from < 0 || to > ff.text.length() || to <= from) return null;
            String s = ff.text.substring(from, to).replaceAll("\\s+", " ").strip();
            if (s.endsWith(";")) s = s.substring(0, s.length() - 1).strip();
            return s.length() > 240 ? s.substring(0, 240) : s;
        }

        private @Nullable String doc(Element el) {
            String raw = elements.getDocComment(el);
            if (raw == null) return null;
            String s = raw.strip();
            int end = s.indexOf("\n\n");
            if (end >= 0) s = s.substring(0, end);
            int dot = s.indexOf(". ");
            int nl = s.indexOf(".\n");
            if (nl >= 0 && (dot < 0 || nl < dot)) dot = nl;
            if (dot >= 0) s = s.substring(0, dot + 1);
            s = s.replaceAll("\\s+", " ").strip();
            return s.length() > 240 ? s.substring(0, 240) : s;
        }

        /** The declaration holding the tree at {@code path}: a type, method, or field. */
        private @Nullable String holder(FileFacts ff, @Nullable TreePath path) {
            Element el = holderElement(path);
            return el == null ? null : symbol(ff, el);
        }

        private @Nullable Element holderElement(@Nullable TreePath path) {
            ArrayDeque<Tree> walked = new ArrayDeque<>();
            Element found = null;
            for (TreePath p = path; p != null; p = p.getParentPath()) {
                Tree t = p.getLeaf();
                if (holders.containsKey(t)) {
                    found = holders.get(t);
                    break;
                }
                walked.push(t);
                if (t instanceof ClassTree || t instanceof MethodTree) {
                    found = trees.getElement(p);
                    break;
                }
                if (t instanceof VariableTree) {
                    Element v = trees.getElement(p);
                    if (v != null && isMember(v.getKind())) {
                        found = v;
                        break;
                    }
                }
                if (t instanceof CompilationUnitTree) break;
            }
            for (Tree t : walked) holders.put(t, found);
            return found;
        }

        private @Nullable String parentOf(FileFacts ff, Element el, TreePath path) {
            ElementKind k = el.getKind();
            if (isMember(k) || isType(k)) {
                Element owner = el.getEnclosingElement();
                if (owner != null && (isType(owner.getKind()))) return symbol(ff, owner);
                if (owner != null && owner.getKind() == ElementKind.PACKAGE) {
                    PackageElement pe = (PackageElement) owner;
                    return pe.isUnnamed()
                            ? null
                            : "java . . . " + namespaces(pe.getQualifiedName().toString());
                }
            }
            // A local, or a local class: the declaration around its tree.
            return holder(ff, path.getParentPath());
        }

        /** Every supertype method {@code m} overrides, transitively; not Object's (every class has them). */
        private void overrides(FileFacts ff, ExecutableElement m, String sym, String span) {
            if (m.getModifiers().contains(Modifier.STATIC) || m.getModifiers().contains(Modifier.PRIVATE)) return;
            if (!(m.getEnclosingElement() instanceof TypeElement owner)) return;
            Set<TypeElement> seen = new HashSet<>();
            ArrayDeque<TypeMirror> todo = new ArrayDeque<>(types.directSupertypes(owner.asType()));
            String name = m.getSimpleName().toString();
            while (!todo.isEmpty()) {
                TypeMirror t = todo.pop();
                if (!(t instanceof DeclaredType dt) || !(dt.asElement() instanceof TypeElement te) || !seen.add(te))
                    continue;
                if (te.getQualifiedName().contentEquals("java.lang.Object")) continue;
                for (Element e : te.getEnclosedElements()) {
                    if (e.getKind() == ElementKind.METHOD
                            && e.getSimpleName().contentEquals(name)
                            && elements.overrides(m, (ExecutableElement) e, owner)) {
                        String to = symbol(ff, e);
                        if (to != null) ref(ff, sym, to, "overrides", span, null);
                    }
                }
                todo.addAll(types.directSupertypes(t));
            }
        }

        // ---- symbols -----------------------------------------------------------------

        /** The graph id of {@code el}, or null for what the graph has no id for. */
        private @Nullable String symbol(FileFacts ff, Element el) {
            String known = globals.get(el);
            if (known != null) return known;
            String local = ff.locals.get(el);
            if (local != null) return local;
            String built = build(ff, el);
            if (built == null) return null;
            if (built.startsWith("local ")) return built; // build registered it per file
            globals.put(el, built);
            return built;
        }

        private @Nullable String build(FileFacts ff, Element el) {
            ElementKind k = el.getKind();
            if (isType(k)) {
                TypeElement t = (TypeElement) el;
                NestingKind n = t.getNestingKind();
                if (n == NestingKind.LOCAL || n == NestingKind.ANONYMOUS) return ff.local(el);
                String head = n == NestingKind.TOP_LEVEL
                        ? packageFields(t) + namespaces(packageOf(t))
                        : symbol(ff, t.getEnclosingElement());
                if (head == null) return null;
                if (head.startsWith("local ")) return ff.local(el);
                return head + GraphFacts.name(t.getSimpleName().toString()) + "#";
            }
            switch (k) {
                case METHOD, CONSTRUCTOR -> {
                    Element owner = el.getEnclosingElement();
                    String head = owner == null ? null : symbol(ff, owner);
                    if (head == null) return null;
                    if (head.startsWith("local ")) return ff.local(el);
                    String nm = k == ElementKind.CONSTRUCTOR
                            ? "<init>"
                            : el.getSimpleName().toString();
                    String dis = disambiguator((ExecutableElement) el);
                    return head + GraphFacts.name(nm) + "(" + (dis.isEmpty() ? "" : GraphFacts.name(dis)) + ").";
                }
                case FIELD, ENUM_CONSTANT, RECORD_COMPONENT -> {
                    Element owner = el.getEnclosingElement();
                    String head = owner == null ? null : symbol(ff, owner);
                    if (head == null) return null;
                    if (head.startsWith("local ")) return ff.local(el);
                    return head + GraphFacts.name(el.getSimpleName().toString()) + ".";
                }
                case PARAMETER,
                        LOCAL_VARIABLE,
                        EXCEPTION_PARAMETER,
                        RESOURCE_VARIABLE,
                        BINDING_VARIABLE,
                        TYPE_PARAMETER -> {
                    return ff.local(el);
                }
                default -> {
                    return null;
                }
            }
        }

        private String packageOf(TypeElement t) {
            PackageElement p = elements.getPackageOf(t);
            return p == null || p.isUnnamed() ? "" : p.getQualifiedName().toString();
        }

        /** The erased parameter types, simple names unless an overload of the same name would read the same. */
        private String disambiguator(ExecutableElement m) {
            String simple = params(m, false);
            Element owner = m.getEnclosingElement();
            if (owner != null) {
                for (Element e : owner.getEnclosedElements()) {
                    if (e != m
                            && e.getKind() == m.getKind()
                            && e.getSimpleName().contentEquals(m.getSimpleName())
                            && params((ExecutableElement) e, false).equals(simple)) {
                        return params(m, true);
                    }
                }
            }
            return simple;
        }

        private String params(ExecutableElement m, boolean qualified) {
            StringBuilder b = new StringBuilder();
            for (var p : m.getParameters()) {
                if (b.length() > 0) b.append(',');
                b.append(typeName(types.erasure(p.asType()), qualified));
            }
            return b.toString();
        }

        private String typeName(TypeMirror t, boolean qualified) {
            if (t.getKind() == TypeKind.ARRAY) return typeName(((ArrayType) t).getComponentType(), qualified) + "[]";
            if (t instanceof DeclaredType dt && dt.asElement() instanceof TypeElement te) {
                if (qualified) return te.getQualifiedName().toString();
                StringBuilder b = new StringBuilder(te.getSimpleName());
                for (Element o = te.getEnclosingElement(); o instanceof TypeElement ot; o = ot.getEnclosingElement()) {
                    b.insert(0, ot.getSimpleName() + ".");
                }
                return b.toString();
            }
            if (t.getKind() == TypeKind.TYPEVAR) return typeName(types.erasure(t), qualified);
            return t.toString();
        }

        /** "java <manager> <package> <version> " of a top-level type: empty fields for the workspace. */
        private String packageFields(TypeElement t) {
            String[] o = origins.computeIfAbsent(t, this::origin);
            return "java " + field(o[0]) + " " + field(o[1]) + " " + field(o[2]) + " ";
        }

        private String[] origin(TypeElement t) {
            URI uri = classfile(t);
            if (uri == null) return new String[] {"", "", ""};
            String s = uri.toString();
            // The platform's classes: from jrt:/, or from ct.sym under --release; named by module.
            if (s.startsWith("jrt:/") || s.contains("ct.sym") || s.contains("/lib/modules")) {
                var module = elements.getModuleOf(t);
                String name = module == null || module.isUnnamed()
                        ? ""
                        : module.getQualifiedName().toString();
                if (name.isEmpty() && s.startsWith("jrt:/")) {
                    int slash = s.indexOf('/', 5);
                    name = slash > 5 ? s.substring(5, slash) : "";
                }
                return new String[] {"jdk", name, ""};
            }
            if (s.startsWith("jar:")) {
                int bang = s.indexOf("!/");
                try {
                    Path jar = Path.of(URI.create(s.substring(4, bang < 0 ? s.length() : bang)))
                            .toAbsolutePath()
                            .normalize();
                    if (out.libraries.contains(jar)) return Artifacts.of(jar);
                } catch (RuntimeException e) {
                    return new String[] {"", "", ""};
                }
            }
            return new String[] {"", "", ""};
        }

        private static @Nullable Field classfileField;

        /** Where javac read the class from (javac's ClassSymbol.classfile): a source, a class file, a jar entry. */
        private static @Nullable URI classfile(TypeElement t) {
            try {
                Field f = classfileField;
                if (f == null) {
                    f = t.getClass().getField("classfile");
                    classfileField = f;
                }
                Object fo = f.get(t);
                return fo instanceof FileObject file ? file.toUri() : null;
            } catch (ReflectiveOperationException | RuntimeException e) {
                return null;
            }
        }
    }

    // ---- library artifacts -----------------------------------------------------------------

    /** The package fields of a library jar: maven coordinates from its pom.properties, else its name. */
    static final class Artifacts {
        private static final Map<Path, String[]> KNOWN = new ConcurrentHashMap<>();

        static String[] of(Path jar) {
            return KNOWN.computeIfAbsent(jar, Artifacts::read);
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
     * Writes the facts of every current source to {@code output}: this compile's for the sources it
     * compiled, the last compile's (kept in {@code stateFile}) for those it did not, each only while
     * it describes the source as it is. Returns how many sources have facts.
     */
    static int write(Collected c, List<Path> sources, @Nullable Path stateFile, Path output) throws IOException {
        // Streamed in source order, a fragment at a time: one report held whole (a builder inflated
        // to UTF-16 by any non-Latin-1 character, its string, its bytes) was most of what the facts
        // allocated, and a peak of several hundred MiB in the compiler when large members ended
        // together.
        TreeMap<String, Path> byRel = new TreeMap<>();
        for (Path s : sources) {
            Path abs = s.toAbsolutePath().normalize();
            byRel.put(relative(c.memberDir, abs), abs);
        }
        Map<String, String> previous = new HashMap<>();
        if (stateFile != null && Files.isRegularFile(stateFile)) {
            // Only the lines of sources this compile did not read: the others are written afresh.
            try (BufferedReader r = Files.newBufferedReader(stateFile, StandardCharsets.UTF_8)) {
                for (String line; (line = r.readLine()) != null; ) {
                    String[] h = head(line);
                    if (h == null || !VERSION.equals(h[1])) continue;
                    Path abs = byRel.get(h[0]);
                    if (abs != null && !c.files.containsKey(abs)) previous.put(h[0], line);
                }
            }
        }
        if (output.getParent() != null) Files.createDirectories(output.getParent());
        Path tmp = output.resolveSibling(output.getFileName() + ".tmp");
        int written = 0;
        try (Writer out = new BufferedWriter(
                new OutputStreamWriter(Files.newOutputStream(tmp), StandardCharsets.UTF_8), 1 << 16)) {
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
                String old = previous.get(rel);
                String[] h = old == null ? null : head(old);
                if (h != null && h[2].equals(digest)) {
                    out.write(old);
                    out.write('\n');
                    written++;
                }
            }
        }
        Files.move(tmp, output, StandardCopyOption.REPLACE_EXISTING);
        if (stateFile != null) {
            if (stateFile.getParent() != null) Files.createDirectories(stateFile.getParent());
            Files.copy(output, stateFile, StandardCopyOption.REPLACE_EXISTING);
        }
        return written;
    }

    /** {@code source} relative to {@code dir}, slash-separated ({@code ../} where it is outside). */
    static String relative(Path dir, Path source) {
        return dir.relativize(source).toString().replace('\\', '/');
    }

    // ---- JSON ------------------------------------------------------------------------------

    static String q(String s) {
        return MiniJson.write(s);
    }

    static void str(StringBuilder b, String s) {
        b.append(MiniJson.write(s));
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

    /** Where a compile keeps the facts of the sources it did not compile again: in its state. */
    static final String STATE_FILE = "graph-facts.jsonl";

    /**
     * One compile's facts, for the worker: opened before the compile when the action declares a
     * {@code graph} output, written after it passed, closed in every case.
     */
    static final class Session implements AutoCloseable {
        private final Path work;
        private final Collected collected;
        private final @Nullable Path stateFile;
        private final Path output;

        private Session(Path work, Collected collected, @Nullable Path stateFile, Path output) {
            this.work = work;
            this.collected = collected;
            this.stateFile = stateFile;
            this.output = output;
        }

        /**
         * Starts collecting for a compile into {@code work}; null when the action wants no facts.
         * An incremental compile whose kept facts are missing or of another version is made full
         * (its Zinc state {@code zincDir} removed): it would leave the sources it skips without
         * facts.
         */
        static @Nullable Session open(PackWorkerMain.Exec x, Path work, @Nullable Path state, @Nullable Path zincDir)
                throws IOException {
            Path output = x.optionalOutput("graph");
            if (output == null) return null;
            if (OFF) {
                // What the facts cost is measured against this: the report is empty, the compile as before.
                if (output.getParent() != null) Files.createDirectories(output.getParent());
                Files.write(output, new byte[0]);
                return null;
            }
            Path stateFile = state == null ? null : state.resolve(STATE_FILE);
            if (zincDir != null && Files.isDirectory(zincDir) && !covers(stateFile)) {
                PathUtil.deleteRecursively(zincDir);
            }
            List<Path> libraries = new ArrayList<>();
            for (Map<String, Object> in : J.maps(x.params, "inputs")) {
                // A package jkd fetched comes with its digest; a sibling's output does not.
                if ("classpath".equals(J.str(in, "role")) && J.str(in, "digest") != null) {
                    libraries.add(Path.of(J.str(in, "path", "")));
                }
            }
            return new Session(work, begin(work, x.cwd(), libraries), stateFile, output);
        }

        /** A compile with nothing to describe (no sources) still leaves its declared facts output, empty. */
        static void leaveOutput(PackWorkerMain.Exec x) throws IOException {
            Path output = x.optionalOutput("graph");
            if (output == null || Files.exists(output)) return;
            if (output.getParent() != null) Files.createDirectories(output.getParent());
            Files.write(output, new byte[0]);
        }

        /** The compile passed: writes the facts of {@code sources}. A failure loses the facts, not the compile. */
        void passed(List<Path> sources) {
            try {
                write(collected, sources, stateFile, output);
            } catch (IOException | RuntimeException e) {
                Log.warn("pack-host: the graph facts were not written: " + e);
            }
        }

        @Override
        public void close() {
            end(work);
        }
    }

    /** Whether the kept facts file is there and every line of this writer's version. */
    static boolean covers(@Nullable Path stateFile) {
        if (stateFile == null || !Files.isRegularFile(stateFile)) return false;
        try {
            for (String line : Files.readAllLines(stateFile, StandardCharsets.UTF_8)) {
                String[] h = head(line);
                if (h == null || !VERSION.equals(h[1])) return false;
            }
        } catch (IOException unreadable) {
            return false;
        }
        return true;
    }
}
