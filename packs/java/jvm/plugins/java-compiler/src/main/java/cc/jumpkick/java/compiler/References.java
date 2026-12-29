// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import cc.jumpkick.config.EnvValues;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.PathUtil;
import com.sun.source.doctree.DocCommentTree;
import com.sun.source.doctree.ReferenceTree;
import com.sun.source.tree.AssignmentTree;
import com.sun.source.tree.ClassTree;
import com.sun.source.tree.CompilationUnitTree;
import com.sun.source.tree.CompoundAssignmentTree;
import com.sun.source.tree.IdentifierTree;
import com.sun.source.tree.ImportTree;
import com.sun.source.tree.MemberReferenceTree;
import com.sun.source.tree.MemberSelectTree;
import com.sun.source.tree.MethodTree;
import com.sun.source.tree.Tree;
import com.sun.source.tree.UnaryTree;
import com.sun.source.tree.VariableTree;
import com.sun.source.util.DocSourcePositions;
import com.sun.source.util.DocTreePath;
import com.sun.source.util.DocTreePathScanner;
import com.sun.source.util.DocTrees;
import com.sun.source.util.JavacTask;
import com.sun.source.util.TaskEvent;
import com.sun.source.util.TaskListener;
import com.sun.source.util.TreePath;
import com.sun.source.util.TreePathScanner;
import java.io.BufferedReader;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Comparator;
import java.util.HashMap;
import java.util.IdentityHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import javax.lang.model.element.Element;
import javax.lang.model.element.ElementKind;
import javax.lang.model.element.ExecutableElement;
import javax.lang.model.element.TypeElement;
import javax.lang.model.type.ArrayType;
import javax.lang.model.type.DeclaredType;
import javax.lang.model.type.ExecutableType;
import javax.lang.model.type.TypeMirror;
import javax.lang.model.util.Elements;
import javax.lang.model.util.Types;
import org.jspecify.annotations.Nullable;

/**
 * The reference index: every name in a compiled Java source that resolves to a type, method,
 * constructor, field, enum constant or record component, with the symbol it resolves to and the
 * exact span of the name, recorded while jk's own javac attributes the source. A rename reads the
 * spans instead of searching the text; the bytecode only says which classes use a symbol, not where.
 *
 * <p>Read after each type is analyzed and before javac lowers it (lambdas and enums are rewritten
 * after ANALYZE, positions with them). One file per source, under {@link #dirFor} — {@code
 * target/incremental/classes-refs/<source path>.refs} for main — whose first line carries the
 * source's SHA-256, so a reader takes a file only while it describes the source as it is. Written
 * only for a compile that passed. No failure here fails the compile: a source whose names could not
 * all be read (Lombok 1.18.38 and 1.18.40 hand javac 25 doc comments that lack a method its doc
 * parser calls) has no index at all, rather than one that lacks some of its names without
 * saying so, and its {@link Names} are told. What an incremental compile recompiles does not hang
 * on this: Zinc reads that from the class files and {@link ConstantDeps}.
 *
 * <p>Format, after the header line {@code # jk-refs 3 <sha256>}: one line per name, in source order,
 * {@code <kind><id>\t<delta>} — kind {@code d} (the declaration's own name; a constructor's name
 * records its class), {@code r} (a reference in code, imports included), {@code w} (a field or
 * variable assigned there: the target of {@code =}, a compound assignment, {@code ++} or {@code --})
 * or {@code j} (a Javadoc reference); {@code id} the symbol's number in the file; {@code delta} the name's start, in
 * characters of the source as javac read it, after the previous line's start. A symbol's first use
 * is preceded by its line {@code =<symbol>}, which gives it the next number. Symbols: {@code T
 * <binary name>}, {@code M <owner>#<name><descriptor>} (constructors as {@code <init>}), {@code F
 * <owner>#<name>}. Nothing a reader can rebuild is written: a name's end is its start plus the
 * symbol's simple name, which the source spells there (nothing else is recorded), and its line comes
 * from the source.
 */
public final class References implements TaskListener {

    static final String HEADER = "# jk-refs 3 ";

    /**
     * A reader of every name this listener attributes, told as javac resolved it: the index above
     * keeps only what a rename targets, a reader may want more (a code graph: declarations with
     * their trees, locals, constructors at {@code new}, {@code this(…)} and {@code super(…)}).
     * Called on javac's thread while the element and the tree are live; it must not throw.
     */
    public interface Names {
        /**
         * One name: {@code kind} as in the index ({@code d}, {@code r}, {@code w}, {@code j}),
         * {@code element} what javac resolved it to (a constructor as the constructor, a local as
         * itself), {@code start} and {@code end} its characters in {@code cu}'s source, {@code
         * path} the tree being scanned there (a declaration's own tree for {@code d}).
         */
        void name(char kind, Element element, int start, int end, TreePath path, CompilationUnitTree cu);

        /** The names of {@code cu} could not all be read: what was told of it is not the whole. */
        void unread(CompilationUnitTree cu);
    }

    /** Opens the {@link Names} of one javac task writing {@code classOutput}; null reads none. */
    public interface NamesFactory {
        @Nullable
        Names open(JavacTask task, Path classOutput);
    }

    private static volatile @Nullable NamesFactory namesFactory;

    /** Every later compile in this JVM tells its names to what {@code factory} opens (null: none). */
    public static void readNamesWith(@Nullable NamesFactory factory) {
        namesFactory = factory;
    }

    /** The names reader of a task writing {@code classOutput}, when one is set. */
    static @Nullable Names namesFor(JavacTask task, Path classOutput) {
        NamesFactory f = namesFactory;
        return f == null ? null : f.open(task, classOutput);
    }

    /** On unless {@code jk.java.references=false}: what its cost is measured against. */
    static final boolean ENABLED =
            EnvValues.parseBool(System.getProperty("jk.java.references", "")).orElse(true);

    /** Where the references of {@code classOutput}'s sources live: beside the facts index. */
    static Path dirFor(Path classOutput) {
        Path classes = classOutput.toAbsolutePath().normalize();
        Path target = classes.getParent();
        if (target == null) throw new IllegalArgumentException("a class output has a parent: " + classOutput);
        return target.resolve("incremental").resolve(classes.getFileName() + "-refs");
    }

    /**
     * Whether the index of {@code classOutput}'s sources was written in another format: its first
     * file found does not start with {@link #HEADER}. An incremental compile rewrites only the
     * sources it compiles, so a format change compiles the module whole once; with indexing off, or
     * no index yet, nothing is stale.
     */
    static boolean staleFormat(Path classOutput) {
        if (!ENABLED) return false;
        boolean[] stale = {false};
        try {
            PathUtil.anyRegularFile(dirFor(classOutput), dir -> false, file -> {
                if (!file.getFileName().toString().endsWith(".refs")) return false;
                try (BufferedReader in = Files.newBufferedReader(file, StandardCharsets.UTF_8)) {
                    String first = in.readLine();
                    stale[0] = first == null || !first.startsWith(HEADER);
                } catch (IOException unreadable) {
                    stale[0] = true;
                }
                return true;
            });
        } catch (IOException | RuntimeException unlisted) {
            return false;
        }
        return stale[0];
    }

    /** One reference: what it names and where the name is. */
    record Ref(char kind, String symbol, int start, int end, long line) {}

    private final DocTrees trees;
    private final Elements elements;
    private final Types types;
    private final Map<CompilationUnitTree, List<Ref>> units = new IdentityHashMap<>();

    /** Each source's digest as it stood when javac began parsing it. */
    private final Map<Path, String> parsed = new HashMap<>();

    private final Set<Tree> scanned = Collections.newSetFromMap(new IdentityHashMap<>());

    /** Symbols already built, by element: most names are of a few symbols, and building one erases types. */
    private final Map<Element, String> symbols = new HashMap<>();

    private final @Nullable Names names;

    /** The units whose names could not all be read, and what the first of them failed on. */
    private final Set<CompilationUnitTree> unread = Collections.newSetFromMap(new IdentityHashMap<>());

    private String why = "";

    References(JavacTask task) {
        this(task, null);
    }

    References(JavacTask task, @Nullable Names names) {
        this.trees = DocTrees.instance(task);
        this.elements = task.getElements();
        this.types = task.getTypes();
        this.names = names;
    }

    @Override
    public void started(TaskEvent e) {
        if (e.getKind() != TaskEvent.Kind.PARSE || e.getSourceFile() == null) return;
        try {
            Path source = Path.of(e.getSourceFile().toUri()).toAbsolutePath().normalize();
            parsed.put(source, sha256(Files.readAllBytes(source)));
        } catch (IOException | RuntimeException unreadable) {
            // No digest, no index: write skips a source it cannot vouch for.
        }
    }

    @Override
    public void finished(TaskEvent e) {
        if (e.getKind() != TaskEvent.Kind.ANALYZE) return;
        CompilationUnitTree cu = e.getCompilationUnit();
        TypeElement type = e.getTypeElement();
        if (cu == null || type == null || unread.contains(cu)) return;
        try {
            read(cu, type);
        } catch (Throwable failed) {
            if (!passedOver(failed)) throw failed;
            unread.add(cu);
            units.remove(cu);
            if (why.isEmpty()) why = cu.getSourceFile().getName() + ": " + failed;
            Names n = names;
            if (n != null) n.unread(cu);
        }
    }

    /**
     * Whether a compile goes on past {@code failed}, met while its names were read: always, but for
     * a JVM that is out of memory or broken. A stack too deep for this scan is not that.
     */
    public static boolean passedOver(Throwable failed) {
        return !(failed instanceof VirtualMachineError) || failed instanceof StackOverflowError;
    }

    /** Which sources have no index because their names could not all be read; empty when all have one. */
    String unread() {
        return unread.isEmpty()
                ? ""
                : "the references of " + unread.size() + " source files could not be read, the first " + why;
    }

    private void read(CompilationUnitTree cu, TypeElement type) {
        List<Ref> refs = units.get(cu);
        if (refs == null) {
            refs = new ArrayList<>();
            units.put(cu, refs);
            Scanner imports = new Scanner(cu, refs);
            TreePath root = new TreePath(cu);
            for (ImportTree i : cu.getImports()) imports.scan(new TreePath(root, i), null);
        }
        TreePath path = trees.getPath(type);
        if (path == null || scanned.contains(path.getLeaf())) return;
        new Scanner(cu, refs).scan(path, null);
    }

    /**
     * Writes one file per analyzed source under {@link #dirFor}{@code (classOutput)}, at the source's
     * path relative to {@code moduleRoot} (an absolute path's digest when the source is outside it).
     */
    void write(Path classOutput, Path moduleRoot) throws IOException {
        Path dir = dirFor(classOutput);
        Path root = moduleRoot.toAbsolutePath().normalize();
        for (CompilationUnitTree cu : unread) {
            Path source = file(cu);
            if (source != null) Files.deleteIfExists(dir.resolve(relative(root, source) + ".refs"));
        }
        for (Map.Entry<CompilationUnitTree, List<Ref>> unit : units.entrySet()) {
            Path source = file(unit.getKey());
            if (source == null || !Files.isRegularFile(source)) continue;
            Path target = dir.resolve(relative(root, source) + ".refs");
            String digest = sha256(Files.readAllBytes(source));
            if (!digest.equals(parsed.get(source))) {
                // Saved while it compiled: the spans describe text the file no longer holds, and a
                // rename trusting the new digest would edit the wrong offsets.
                Files.deleteIfExists(target);
                continue;
            }
            StringBuilder out = new StringBuilder(HEADER).append(digest).append('\n');
            Map<String, Integer> ids = new HashMap<>();
            int previous = 0;
            List<Ref> refs = new ArrayList<>(unit.getValue());
            refs.sort(Comparator.comparingInt(Ref::start));
            String last = null;
            for (Ref r : refs) {
                // The same name reached twice (a tree visited from two paths) is written once.
                if (r.start() == previous && r.symbol().equals(last)) continue;
                last = r.symbol();
                Integer id = ids.get(r.symbol());
                if (id == null) {
                    id = ids.size();
                    ids.put(r.symbol(), id);
                    out.append('=').append(r.symbol()).append('\n');
                }
                out.append(r.kind())
                        .append(id)
                        .append('\t')
                        .append(r.start() - previous)
                        .append('\n');
                previous = r.start();
            }
            AtomicWrites.replace(target, out.toString());
        }
    }

    /** The unit's file; null for one that is on no disk, as Manifold makes up. */
    private static @Nullable Path file(CompilationUnitTree cu) {
        try {
            return Path.of(cu.getSourceFile().toUri()).toAbsolutePath().normalize();
        } catch (RuntimeException notAFile) {
            return null;
        }
    }

    /** {@code source}'s path below {@code root}, slash-separated; a digest of it when it is elsewhere. */
    static String relative(Path root, Path source) {
        if (source.startsWith(root)) return root.relativize(source).toString().replace('\\', '/');
        return "abs/"
                + sha256(source.toString().getBytes(StandardCharsets.UTF_8)).substring(0, 16) + "/"
                + source.getFileName();
    }

    static String sha256(byte[] bytes) {
        return Hashing.sha256Hex(bytes);
    }

    /** The symbol {@code el} is recorded under, or {@code null} for one a rename does not target. */
    @Nullable
    String symbol(@Nullable Element el) {
        if (el == null) return null;
        String known = symbols.get(el);
        if (known == null) {
            String built = build(el);
            known = built == null ? "" : built;
            symbols.put(el, known);
        }
        return known.isEmpty() ? null : known;
    }

    private @Nullable String build(Element el) {
        return switch (el.getKind()) {
            case CLASS, INTERFACE, ENUM, RECORD, ANNOTATION_TYPE -> "T " + binary((TypeElement) el);
            case METHOD, CONSTRUCTOR -> {
                Element owner = el.getEnclosingElement();
                if (!(owner instanceof TypeElement t)) yield null;
                yield "M " + binary(t) + "#" + el.getSimpleName() + descriptor((ExecutableElement) el);
            }
            case FIELD, ENUM_CONSTANT, RECORD_COMPONENT -> {
                Element owner = el.getEnclosingElement();
                if (!(owner instanceof TypeElement t)) yield null;
                yield "F " + binary(t) + "#" + el.getSimpleName();
            }
            default -> null;
        };
    }

    private String binary(TypeElement t) {
        return elements.getBinaryName(t).toString();
    }

    /** The JVM descriptor of a method's erasure, as the class files name it. */
    String descriptor(ExecutableElement method) {
        ExecutableType erased = (ExecutableType) types.erasure(method.asType());
        StringBuilder d = new StringBuilder("(");
        for (TypeMirror p : erased.getParameterTypes()) d.append(descriptor(p));
        return d.append(')').append(descriptor(erased.getReturnType())).toString();
    }

    private String descriptor(TypeMirror t) {
        return switch (t.getKind()) {
            case BOOLEAN -> "Z";
            case BYTE -> "B";
            case CHAR -> "C";
            case SHORT -> "S";
            case INT -> "I";
            case LONG -> "J";
            case FLOAT -> "F";
            case DOUBLE -> "D";
            case VOID -> "V";
            case ARRAY -> "[" + descriptor(((ArrayType) t).getComponentType());
            case DECLARED ->
                "L" + binary((TypeElement) ((DeclaredType) t).asElement()).replace('.', '/') + ";";
            case TYPEVAR, INTERSECTION, WILDCARD -> descriptor(types.erasure(t));
            default -> "Ljava/lang/Object;";
        };
    }

    /** Whether a raw doc comment can hold a reference: a link, a see, a throws or a value tag. */
    static boolean hasReferenceTag(String raw) {
        return raw.contains("@link")
                || raw.contains("@see")
                || raw.contains("@throws")
                || raw.contains("@exception")
                || raw.contains("@value");
    }

    /** Collects one source's references; one per compilation unit and type event. */
    private final class Scanner extends TreePathScanner<Void, Void> {

        private final CompilationUnitTree cu;
        private final List<Ref> refs;
        private final DocSourcePositions positions;
        private @Nullable String text;

        Scanner(CompilationUnitTree cu, List<Ref> refs) {
            this.cu = cu;
            this.refs = refs;
            this.positions = trees.getSourcePositions();
        }

        private String text() {
            if (text == null) {
                try {
                    text = cu.getSourceFile().getCharContent(true).toString();
                } catch (IOException unreadable) {
                    text = "";
                }
            }
            return text;
        }

        private void add(char kind, @Nullable Element candidate, int start, int end) {
            // A constructor is spelled with its class's name, so it is recorded as the class: a
            // reader takes a span's length from the symbol's name, and `<init>` is not spelled.
            Element el = candidate != null
                            && candidate.getKind() == ElementKind.CONSTRUCTOR
                            && candidate.getEnclosingElement() instanceof TypeElement type
                    ? type
                    : candidate;
            if (el == null || start < 0 || end <= start) return;
            // A tree javac made up (an enum constant's `new`, a record's accessor) has a position but
            // no text of its own: only a span that spells the name it records is kept.
            Element owner = el.getEnclosingElement();
            CharSequence name = el.getKind() == ElementKind.CONSTRUCTOR
                    ? (owner == null ? "" : owner.getSimpleName())
                    : el.getSimpleName();
            String t = text();
            if (end - start != name.length() || !t.regionMatches(start, name.toString(), 0, name.length())) return;
            Names n = names;
            if (n != null && candidate != null) n.name(kind, candidate, start, end, getCurrentPath(), cu);
            String symbol = symbol(el);
            if (symbol == null) return;
            refs.add(new Ref(kind, symbol, start, end, cu.getLineMap().getLineNumber(start)));
        }

        /** {@code w} when {@code node}, the current path's leaf, is what its parent assigns; else {@code r}. */
        private char use(Tree node) {
            TreePath parent = getCurrentPath().getParentPath();
            Tree up = parent == null ? null : parent.getLeaf();
            boolean written;
            if (up instanceof AssignmentTree a) {
                written = a.getVariable() == node;
            } else if (up instanceof CompoundAssignmentTree c) {
                written = c.getVariable() == node;
            } else if (up instanceof UnaryTree u) {
                Tree.Kind k = u.getKind();
                written = u.getExpression() == node
                        && (k == Tree.Kind.PREFIX_INCREMENT
                                || k == Tree.Kind.PREFIX_DECREMENT
                                || k == Tree.Kind.POSTFIX_INCREMENT
                                || k == Tree.Kind.POSTFIX_DECREMENT);
            } else {
                written = false;
            }
            return written ? 'w' : 'r';
        }

        @Override
        public Void visitIdentifier(IdentifierTree node, Void unused) {
            // `this(…)` and `super(…)` resolve to constructors, but the word is not the class's name.
            if (node.getName().contentEquals("this") || node.getName().contentEquals("super")) {
                // Not in the index (the span does not spell the class), but a reader of names sees
                // the constructor `this(…)` and `super(…)` call.
                Names n = names;
                Element el = n == null ? null : trees.getElement(getCurrentPath());
                if (n != null && el != null && el.getKind() == ElementKind.CONSTRUCTOR) {
                    int start = (int) positions.getStartPosition(cu, node);
                    if (start >= 0)
                        n.name('r', el, start, start + node.getName().length(), getCurrentPath(), cu);
                }
                return super.visitIdentifier(node, unused);
            }
            int start = (int) positions.getStartPosition(cu, node);
            add(
                    use(node),
                    trees.getElement(getCurrentPath()),
                    start,
                    start + node.getName().length());
            return super.visitIdentifier(node, unused);
        }

        @Override
        public Void visitMemberSelect(MemberSelectTree node, Void unused) {
            if (node.getIdentifier().contentEquals("class")) return super.visitMemberSelect(node, unused);
            int end = (int) positions.getEndPosition(cu, node);
            add(
                    use(node),
                    trees.getElement(getCurrentPath()),
                    end - node.getIdentifier().length(),
                    end);
            return super.visitMemberSelect(node, unused);
        }

        @Override
        public Void visitMemberReference(MemberReferenceTree node, Void unused) {
            if (!node.getName().contentEquals("<init>")) {
                int end = (int) positions.getEndPosition(cu, node);
                add(
                        'r',
                        trees.getElement(getCurrentPath()),
                        end - node.getName().length(),
                        end);
            }
            return super.visitMemberReference(node, unused);
        }

        @Override
        public Void visitClass(ClassTree node, Void unused) {
            scanned.add(node);
            String name = node.getSimpleName().toString();
            if (!name.isEmpty()) {
                int at = find(name, (int) positions.getStartPosition(cu, node), bodyStart(node), Follow.DECLARED_TYPE);
                Element el = trees.getElement(getCurrentPath());
                if (at >= 0) add('d', el, at, at + name.length());
                docs(el);
            }
            return super.visitClass(node, unused);
        }

        @Override
        public Void visitMethod(MethodTree node, Void unused) {
            Element el = trees.getElement(getCurrentPath());
            Element owner = el == null ? null : el.getEnclosingElement();
            if (el != null && el.getKind() == ElementKind.CONSTRUCTOR && owner != null) {
                String name = owner.getSimpleName().toString();
                int from = (int) positions.getStartPosition(cu, node);
                int to = bodyStart(node);
                int at = find(name, from, to, Follow.PAREN);
                // A record's compact canonical constructor has no parameter list: `Square {`.
                if (at < 0) at = find(name, from, to + 1, Follow.BRACE);
                if (at >= 0) add('d', owner, at, at + name.length());
            } else if (el != null) {
                String name = node.getName().toString();
                Tree ret = node.getReturnType();
                int from = ret == null
                        ? (int) positions.getStartPosition(cu, node)
                        : (int) positions.getEndPosition(cu, ret);
                int at = find(name, from, bodyStart(node), Follow.PAREN);
                if (at >= 0) add('d', el, at, at + name.length());
            }
            docs(el);
            return super.visitMethod(node, unused);
        }

        @Override
        public Void visitVariable(VariableTree node, Void unused) {
            Element el = trees.getElement(getCurrentPath());
            // A local has no symbol in the index; a reader of names is told of it too.
            if (el != null && (symbol(el) != null || names != null)) {
                String name = node.getName().toString();
                Tree type = node.getType();
                // An enum constant's type is synthetic: its position is not before the name.
                long typeEnd = type == null || el.getKind() == ElementKind.ENUM_CONSTANT
                        ? -1
                        : positions.getEndPosition(cu, type);
                int from = typeEnd > 0 ? (int) typeEnd : (int) positions.getStartPosition(cu, node);
                int at = find(name, from, (int) positions.getEndPosition(cu, node), Follow.ANY);
                if (at >= 0) add('d', el, at, at + name.length());
                docs(el);
            }
            return super.visitVariable(node, unused);
        }

        /** Javadoc {@code {@link}}, {@code @see} and their kin: each reference's own name. */
        private void docs(@Nullable Element owner) {
            if (owner == null) return;
            TreePath path = getCurrentPath();
            // Parsing a doc comment costs more than the rest of the scan: only one that can hold a
            // reference is parsed.
            String raw = trees.getDocComment(path);
            if (raw == null || !hasReferenceTag(raw)) return;
            DocCommentTree doc = trees.getDocCommentTree(path);
            if (doc == null) return;
            new DocTreePathScanner<Void, Void>() {
                @Override
                public Void visitReference(ReferenceTree ref, Void unused) {
                    Element el = trees.getElement(getCurrentPath());
                    String sig = ref.getSignature();
                    int start = (int) positions.getStartPosition(cu, doc, ref);
                    if (el != null && start >= 0) {
                        int hash = sig.indexOf('#');
                        boolean member = el.getKind() != ElementKind.CLASS
                                && el.getKind() != ElementKind.INTERFACE
                                && el.getKind() != ElementKind.ENUM
                                && el.getKind() != ElementKind.RECORD
                                && el.getKind() != ElementKind.ANNOTATION_TYPE;
                        Element owner = el.getEnclosingElement();
                        if (member && hash >= 0) {
                            String name = el.getKind() == ElementKind.CONSTRUCTOR && owner != null
                                    ? owner.getSimpleName().toString()
                                    : el.getSimpleName().toString();
                            int at = sig.indexOf(name, hash + 1);
                            if (at >= 0) add('j', el, start + at, start + at + name.length());
                            // `{@link Area#of(Shape)}`: the type before `#` is a reference too.
                            if (hash > 0 && owner != null) {
                                String type = owner.getSimpleName().toString();
                                int head = sig.substring(0, hash).lastIndexOf(type);
                                if (head >= 0) add('j', owner, start + head, start + head + type.length());
                            }
                        } else if (!member) {
                            String head = hash >= 0 ? sig.substring(0, hash) : sig;
                            String name = el.getSimpleName().toString();
                            int at = head.lastIndexOf(name);
                            if (at >= 0) add('j', el, start + at, start + at + name.length());
                        }
                    }
                    return super.visitReference(ref, unused);
                }
            }.scan(new DocTreePath(path, doc), null);
        }

        private int bodyStart(Tree node) {
            Tree body = node instanceof MethodTree m ? m.getBody() : null;
            if (body != null) return (int) positions.getStartPosition(cu, body);
            // A class's implicit members (an enum's values(), a default constructor) sit at its name,
            // so its first member does not bound the search; the declaration keyword comes first.
            return (int) positions.getEndPosition(cu, node);
        }

        /**
         * Where the declared {@code name} is between {@code from} and {@code to}: the first whole-word
         * occurrence that {@code follow} accepts; -1 when there is none.
         */
        private int find(String name, int from, int to, Follow follow) {
            String t = text();
            if (from < 0 || from >= t.length()) return -1;
            int end = to < 0 || to > t.length() ? t.length() : to;
            for (int at = t.indexOf(name, from); at >= 0 && at + name.length() <= end; at = t.indexOf(name, at + 1)) {
                int after = at + name.length();
                if (at > 0 && Character.isJavaIdentifierPart(t.charAt(at - 1))) continue;
                if (after < t.length() && Character.isJavaIdentifierPart(t.charAt(after))) continue;
                if (follow.accepts(t, at, after)) return at;
            }
            return -1;
        }
    }

    /** What must stand around a declared name for an occurrence of it to be the declaration. */
    enum Follow {
        ANY,
        /** A method or constructor: its parameter list. */
        PAREN,
        /** A record's compact constructor: its body. */
        BRACE,
        /** A type: after {@code class}, {@code interface}, {@code enum}, {@code record} or {@code @interface}. */
        DECLARED_TYPE;

        boolean accepts(String t, int at, int after) {
            return switch (this) {
                case ANY -> true;
                case PAREN -> next(t, after) == '(';
                case BRACE -> next(t, after) == '{';
                case DECLARED_TYPE -> {
                    int i = at - 1;
                    while (i >= 0 && Character.isWhitespace(t.charAt(i))) i--;
                    int wordEnd = i + 1;
                    while (i >= 0 && Character.isJavaIdentifierPart(t.charAt(i))) i--;
                    String word = t.substring(i + 1, wordEnd);
                    yield word.equals("class")
                            || word.equals("interface")
                            || word.equals("enum")
                            || word.equals("record");
                }
            };
        }

        private static char next(String t, int from) {
            int i = from;
            while (i < t.length() && Character.isWhitespace(t.charAt(i))) i++;
            return i < t.length() ? t.charAt(i) : 0;
        }
    }
}
