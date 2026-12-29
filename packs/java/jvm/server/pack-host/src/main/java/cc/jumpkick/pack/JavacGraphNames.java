// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static cc.jumpkick.pack.GraphFacts.field;
import static cc.jumpkick.pack.GraphFacts.name;
import static cc.jumpkick.pack.GraphFacts.namespaces;

import cc.jumpkick.java.compiler.References;
import cc.jumpkick.jsonl.JsonFields;
import cc.jumpkick.pack.GraphFacts.Artifacts;
import cc.jumpkick.pack.GraphFacts.Collected;
import cc.jumpkick.pack.GraphFacts.FileFacts;
import com.sun.source.tree.AnnotationTree;
import com.sun.source.tree.ClassTree;
import com.sun.source.tree.CompilationUnitTree;
import com.sun.source.tree.ImportTree;
import com.sun.source.tree.MemberSelectTree;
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
import java.io.IOException;
import java.lang.reflect.Field;
import java.net.URI;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashMap;
import java.util.HashSet;
import java.util.IdentityHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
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
 * The names of one javac task, turned into {@link GraphFacts}' facts: javac's listener ({@link
 * References}) hands every name it attributes, and this walks the tree around it for the fact's
 * kind, relation, span and the symbol's graph id. javac calls it on one thread.
 */
final class JavacGraphNames implements References.Names {
    private final Collected out;
    private final Trees trees;
    private final Elements elements;
    private final Types types;
    private final SourcePositions positions;
    private final Map<CompilationUnitTree, FileFacts> units = new IdentityHashMap<>();
    private final Set<CompilationUnitTree> staticImportsRead = Collections.newSetFromMap(new IdentityHashMap<>());
    private final Map<Element, String> globals = new HashMap<>();
    private final Map<Tree, Element> holders = new IdentityHashMap<>();
    private final JavacForwards forwarded;
    private final Map<TypeElement, String[]> origins = new HashMap<>();

    JavacGraphNames(JavacTask task, Collected out) {
        this.out = out;
        this.trees = Trees.instance(task);
        this.elements = task.getElements();
        this.types = task.getTypes();
        this.forwarded = new JavacForwards(elements, types);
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
                    } catch (Throwable failed) {
                        if (!References.passedOver(failed)) throw failed;
                        // A unit we cannot read gets no facts; the compile goes on.
                    }
                }
                if (e.getKind() == TaskEvent.Kind.ANALYZE
                        && e.getCompilationUnit() != null
                        && staticImportsRead.add(e.getCompilationUnit())) {
                    try {
                        staticImports(e.getCompilationUnit());
                    } catch (Throwable failed) {
                        if (!References.passedOver(failed)) throw failed;
                        unread(e.getCompilationUnit());
                    }
                }
            }
        });
    }

    /**
     * A static import of a member name ({@code import static org.mockito.Mockito.mock;}) imports
     * every static member of that name the type has, inherited ones included: all of an overloaded
     * method's overloads. javac resolves no single element for it, so no name is told for it, and
     * the syntactic tier's mention at the name stayed, matched by name to each overload (mockito:
     * 832 such import edges graded ambiguous kept every answer about {@code Mockito.mock} from
     * being complete). Each member is an import fact at the name, as a type's import is, up to
     * {@link #STATIC_IMPORT_MEMBERS}: past it the syntactic tier links the name to nothing (jkd's
     * graph.MaxAmbiguous), and a fact per overload was all cost (assertj's tests import {@code
     * assertThat}, 109 overloads: 174,640 import edges, its answer 2.6 s to 11.8 s, jkd 132 to 762
     * MiB).
     */
    /** The most members one static import names as import facts (jkd's graph.MaxAmbiguous). */
    static final int STATIC_IMPORT_MEMBERS = 8;

    private void staticImports(CompilationUnitTree cu) {
        FileFacts ff = unit(cu);
        if (ff == null) return;
        TreePath root = new TreePath(cu);
        for (ImportTree imp : cu.getImports()) {
            if (!imp.isStatic() || !(imp.getQualifiedIdentifier() instanceof MemberSelectTree ms)) continue;
            String name = ms.getIdentifier().toString();
            if (name.equals("*")) continue;
            TreePath impPath = new TreePath(root, imp);
            TreePath msPath = new TreePath(impPath, ms);
            if (!(trees.getElement(new TreePath(msPath, ms.getExpression())) instanceof TypeElement type)) continue;
            int end = (int) positions.getEndPosition(cu, ms);
            int start = end - name.length();
            if (start < 0 || !ff.text.regionMatches(start, name, 0, name.length())) continue;
            List<Element> named = new ArrayList<>();
            for (Element m : elements.getAllMembers(type)) {
                if (m.getSimpleName().contentEquals(name) && m.getModifiers().contains(Modifier.STATIC)) named.add(m);
            }
            if (named.size() > STATIC_IMPORT_MEMBERS) continue;
            String from = holder(ff, impPath);
            String span = ff.span(start, end);
            for (Element m : named) {
                String to = symbol(ff, m);
                if (to != null) ref(ff, from, to, "import", span, null);
            }
        }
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

    /** Facts that are not the whole are none: the source stays syntactic in the graph, and says so. */
    @Override
    public void unread(CompilationUnitTree cu) {
        FileFacts told = units.put(cu, null);
        if (told != null) out.files.remove(told.source);
    }

    private @Nullable FileFacts unit(CompilationUnitTree cu) {
        FileFacts ff = units.get(cu);
        if (ff != null || units.containsKey(cu)) return ff;
        try {
            Path source = Path.of(cu.getSourceFile().toUri()).toAbsolutePath().normalize();
            ff = new FileFacts(source, cu.getSourceFile().getCharContent(true).toString(), cu.getLineMap());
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
        ff.decls.add(JsonFields.object()
                .number("sym", ff.sym(sym))
                .string("kind", "module")
                .string("sub", "package")
                .string("name", pkg)
                .token("span", ff.span(s, e))
                .token("extent", ff.span(x, xe))
                .finish());
    }

    private void take(FileFacts ff, char kind, Element el, int start, int end, TreePath path, CompilationUnitTree cu) {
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
        JsonFields r = JsonFields.object();
        if (from != null) r.number("from", ff.sym(from));
        ff.refs.add(r.number("to", ff.sym(to))
                .string("rel", rel)
                .token("span", span)
                .optionalString("ctx", ctx)
                .finish());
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
            if (upper != null && upper.getLeaf() instanceof NewClassTree nc && nc.getIdentifier() == parent) return nc;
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
        JsonFields d = JsonFields.object()
                .number("sym", ff.sym(sym))
                .string("kind", kind)
                .optionalString("sub", sub)
                .string(
                        "name",
                        el.getKind() == ElementKind.CONSTRUCTOR
                                ? el.getEnclosingElement().getSimpleName().toString()
                                : el.getSimpleName().toString());
        String vis = local && !isMember(k) ? null : visibility(el);
        d.optionalString("vis", vis).token("span", ff.span(start, end));
        int xs = (int) positions.getStartPosition(cu, leaf);
        int xe = (int) positions.getEndPosition(cu, leaf);
        if (implicit || xs < 0 || xe < xs) {
            xs = start;
            xe = end;
        }
        d.token("extent", ff.span(xs, xe));
        if (parent != null) d.number("parent", ff.sym(parent));
        if (isMember(k) || isType(k)) {
            d.optionalNonEmptyString("sig", implicit ? null : signature(ff, leaf, cu, xs, xe));
            d.optionalNonEmptyString("doc", doc(el));
            d.optionalArray("tags", tags(el, implicit));
        }
        ff.decls.add(d.finish());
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

    /**
     * Every supertype method {@code m} overrides, transitively, {@code Object}'s too: string concatenation, a
     * hash table and a log call {@code toString}, {@code hashCode} and {@code equals} where no source shows it.
     */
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
                ExecutableElement written = forwarded.written((ExecutableElement) el);
                if (written != el) return symbol(ff, written);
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
        FileObject file = classfile(t);
        if (file == null) return new String[] {"", "", ""};
        String s = file.toUri().toString();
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
    static @Nullable FileObject classfile(TypeElement t) {
        try {
            Field f = classfileField;
            if (f == null) {
                f = t.getClass().getField("classfile");
                classfileField = f;
            }
            Object fo = f.get(t);
            return fo instanceof FileObject file ? file : null;
        } catch (ReflectiveOperationException | RuntimeException e) {
            return null;
        }
    }
}
