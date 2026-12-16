// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.OutputDirs;
import cc.jumpkick.host.PathUtil;
import com.sun.source.doctree.DocCommentTree;
import com.sun.source.doctree.ReferenceTree;
import com.sun.source.tree.ClassTree;
import com.sun.source.tree.CompilationUnitTree;
import com.sun.source.tree.IdentifierTree;
import com.sun.source.tree.ImportTree;
import com.sun.source.tree.MemberSelectTree;
import com.sun.source.tree.MethodTree;
import com.sun.source.tree.NewClassTree;
import com.sun.source.tree.Tree;
import com.sun.source.tree.VariableTree;
import com.sun.source.util.DocSourcePositions;
import com.sun.source.util.DocTreePath;
import com.sun.source.util.DocTreePathScanner;
import com.sun.source.util.DocTrees;
import com.sun.source.util.JavacTask;
import com.sun.source.util.SourcePositions;
import com.sun.source.util.TreePath;
import com.sun.source.util.TreePathScanner;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import javax.lang.model.SourceVersion;
import javax.lang.model.element.Element;
import javax.lang.model.element.ElementKind;
import javax.lang.model.element.ExecutableElement;
import javax.lang.model.element.Modifier;
import javax.lang.model.element.PackageElement;
import javax.lang.model.element.TypeElement;
import javax.lang.model.type.TypeMirror;
import javax.lang.model.util.Elements;
import javax.lang.model.util.Types;
import javax.tools.FileObject;
import javax.tools.ForwardingJavaFileManager;
import javax.tools.JavaCompiler;
import javax.tools.JavaFileManager;
import javax.tools.JavaFileObject;
import javax.tools.StandardJavaFileManager;
import javax.tools.StandardLocation;
import javax.tools.ToolProvider;
import org.jspecify.annotations.Nullable;

/**
 * graph/extract with {@code moveType} or {@code moves}: the change that moves a Java type to
 * another package (a rename of the type to a qualified name in another package), or a Java file to
 * another directory, which moves its types to the package of that directory. jkd writes the
 * change and proves it with a build of every member it touched; this pack's exact facts otherwise
 * come with its compiles, so graph/extract answers nothing else.
 *
 * <p>The answer is javac's: the workspace's Java sources are read with the libraries the members'
 * last compiles read ({@link CompileClasspaths}), and every source that could name the moved types
 * (one spelling a moved name, one of the old package, the moved file) is attributed. Every
 * reference javac resolved is edited as Java scopes it: the package declaration; each import
 * naming a moved type, its nested types or its members (single-type, on-demand, static), changed,
 * or dropped where it now names the importing file's own package; an import added where a simple
 * name reached the type through its old package or an on-demand import of it; a qualified name's
 * package; a Javadoc link, qualified where no import would hold it; an import of the type a simple
 * name meant where the move would shadow it (a file of the new package) or make it ambiguous (an
 * on-demand import of the new package); the moved file's imports of the old package's types it
 * used without one, and those of the new package dropped; module-info's exports, opens, uses and
 * provides. Nested types move with their type.
 *
 * <p>Refused with the reason and a {@code Try:} line, before anything is written: a package-private
 * type or member the move would cut from its uses (either way), an override that would stop
 * overriding, a file declaring more than one top-level type, a nested type, the default package, a
 * name clash in the new package, a package of another member (a split package), a generated source,
 * a Kotlin, Groovy or Scala source naming the type, a rename together with the move.
 */
final class TypeMoves {

    private TypeMoves() {}

    /** A move refused before anything is written: the reason, and a Try: line. */
    static final class Refusal extends Exception {
        private static final long serialVersionUID = 1L;

        Refusal(String message) {
            super(message);
        }
    }

    /** A Java source of the workspace: its path, text, package and source root (null off the layout). */
    record Source(
            Path file,
            String rel,
            String text,
            String pkg,
            @Nullable Path root,
            boolean generated) {
        boolean packageInfo() {
            return file.getFileName().toString().equals("package-info.java");
        }

        boolean moduleInfo() {
            return file.getFileName().toString().equals("module-info.java");
        }
    }

    /** graph/extract with moveType or moves. */
    static Map<String, Object> answer(Map<String, Object> p) throws IOException {
        Path root = Path.of(J.str(p, "root", ".")).toAbsolutePath().normalize();
        Map<String, Object> mt = J.map(p, "moveType");
        List<Map<String, Object>> moves = J.maps(p, "moves");
        try {
            if (!mt.isEmpty()) {
                return moveType(
                        root,
                        J.str(mt, "symbol", ""),
                        J.str(mt, "file", ""),
                        J.str(mt, "to", ""),
                        CompileClasspaths.under(root));
            }
            if (moves.size() == 1) {
                return moveFile(
                        root,
                        J.str(moves.getFirst(), "from", ""),
                        J.str(moves.getFirst(), "to", ""),
                        CompileClasspaths.under(root));
            }
        } catch (Refusal r) {
            return J.obj("diagnostics", J.list(J.obj("severity", "error", "message", r.getMessage())));
        }
        if (moves.size() > 1) throw new Rpc.Failure(Rpc.REQUEST_FAILED, "the Java pack moves one file at a time");
        throw new Rpc.Failure(
                Rpc.REQUEST_FAILED,
                "the Java pack answers graph/extract for a type or file move only: its exact facts come with its compiles");
    }

    // ---- the request ------------------------------------------------------------------------

    /** The change moving the type {@code symbol} (a graph id) of {@code file} to the qualified name {@code to}. */
    static Map<String, Object> moveType(Path root, String symbol, String file, String to, List<Path> classpath)
            throws IOException, Refusal {
        String qualified = qualifiedOf(symbol);
        Workspace ws = Workspace.scan(root);
        Source src = ws.byRel.get(slash(file));
        if (src == null || src.moduleInfo() || src.packageInfo())
            throw new Refusal(file + " is no Java source of this workspace jk reads.\nTry: move it by hand.");
        String name = qualified.substring(qualified.lastIndexOf('.') + 1);
        if (qualified.isEmpty() || !qualified.equals(src.pkg().isEmpty() ? name : src.pkg() + "." + name)) {
            throw new Refusal(qualified
                    + " is a nested type: jk moves a top-level type with its nested types, not a nested one alone.\n"
                    + "Try: make it a top-level type in its own file by hand, then move that.");
        }
        int dot = to.trim().lastIndexOf('.');
        String toName = to.trim().substring(dot + 1);
        if (!toName.equals(name)) {
            throw new Refusal("a move keeps the type's name, and " + to.trim() + " renames " + name + " to " + toName
                    + ".\n" + "Try: rename it first (jk code rename " + qualified + " " + toName + "), then move "
                    + src.pkg() + "." + toName + ".");
        }
        Target t = target(ws, src, dot < 0 ? "" : to.trim().substring(0, dot));
        String dest = ws.rel(srcRootOf(src)
                .resolve(t.pkg.replace('.', '/'))
                .resolve(src.file().getFileName().toString()));
        Map<String, Object> out = new Plan(ws, src, t, classpath, name).run();
        @SuppressWarnings("unchecked")
        List<Object> notes = (List<Object>) out.get("notes");
        if (t.note != null) notes.addFirst(t.note);
        out.put("moves", J.list(J.obj("from", src.rel(), "to", dest)));
        return out;
    }

    /** The edits moving the Java file {@code from} to {@code to} (workspace-relative): its types to the new directory's package. */
    static Map<String, Object> moveFile(Path root, String from, String to, List<Path> classpath)
            throws IOException, Refusal {
        if (!from.endsWith(".java")) return J.obj("edits", J.list());
        Workspace ws = Workspace.scan(root);
        Source src = ws.byRel.get(slash(from));
        if (src == null) return J.obj("edits", J.list());
        String newName = Path.of(to).getFileName().toString();
        Path destDir = root.resolve(to).normalize().getParent();
        if (src.moduleInfo() || src.packageInfo()) {
            if (destDir != null
                    && destDir.equals(src.file().getParent())
                    && newName.equals(src.file().getFileName().toString())) return J.obj("edits", J.list());
            throw new Refusal(src.file().getFileName()
                    + " belongs to its directory and keeps its name; jk does not move it.\n" + "Try: move the types of "
                    + (src.pkg().isEmpty() ? "the package" : src.pkg()) + " one by one.");
        }
        Path srcRoot = srcRootOf(src);
        String oldStem = src.file().getFileName().toString().replaceFirst("\\.java$", "");
        String newStem = newName.replaceFirst("\\.java$", "");
        if (!oldStem.equals(newStem) && declaresTop(src, oldStem)) {
            throw new Refusal(src.rel() + " declares " + oldStem
                    + ", which names its file; a move that renames the file would not compile.\n"
                    + "Try: jk code rename " + (src.pkg().isEmpty() ? "" : src.pkg() + ".") + oldStem + " " + newStem
                    + " (it renames the file), then move the file.");
        }
        Path destRoot = null;
        for (Path r : ws.rootsOfMember(ws.memberOf(srcRoot))) {
            if (destDir != null
                    && destDir.startsWith(r)
                    && (destRoot == null || r.getNameCount() > destRoot.getNameCount())) destRoot = r;
        }
        if (destRoot == null || destDir == null) {
            throw new Refusal(to + " is under no Java source root of " + ws.memberName(ws.memberOf(srcRoot))
                    + ", so it would be in no package.\n" + "Try: give a path under " + ws.rel(srcRoot) + "/.");
        }
        String pkg = destRoot.relativize(destDir).toString().replace('\\', '/').replace('/', '.');
        if (pkg.equals(src.pkg())) return J.obj("edits", J.list());
        Target t = new Target(checkedPackage(pkg, to), null);
        if (t.pkg.isEmpty()) {
            throw new Refusal(to + " would be in the default package, which no other package can import.\n"
                    + "Try: give a path in a package directory under " + ws.rel(destRoot) + "/.");
        }
        Map<String, Object> out = new Plan(ws, src, t, classpath, null).run();
        out.remove("moves");
        return out;
    }

    /** The package a move goes to, and the note saying how a short one was read. */
    record Target(String pkg, @Nullable String note) {}

    /**
     * The package {@code qualifier} names: a qualified package as written; a simple name, the one
     * package of the workspace ending in it, else a package beside the old one.
     */
    static Target target(Workspace ws, Source src, String qualifier) throws Refusal {
        String q = qualifier.trim();
        if (q.isEmpty()) {
            throw new Refusal("the new name gives no package.\nTry: give a qualified name, as com.acme.stock."
                    + nameOf(src) + ".");
        }
        if (!q.contains(".")) {
            Set<String> ends = new TreeSet<>();
            for (Source s : ws.sources) {
                if (s.pkg().equals(q) || s.pkg().endsWith("." + q)) ends.add(s.pkg());
            }
            String pkg;
            if (ends.size() == 1) pkg = ends.iterator().next();
            else if (ends.isEmpty())
                pkg = src.pkg().contains(".") ? src.pkg().substring(0, src.pkg().lastIndexOf('.') + 1) + q : q;
            else
                throw new Refusal(q + " names more than one package: " + String.join(", ", ends) + ".\n"
                        + "Try: give the package qualified, as "
                        + ends.iterator().next() + "." + nameOf(src) + ".");
            return new Target(
                    checkedPackage(pkg, q), pkg.equals(q) ? null : "Read " + q + " as the package " + pkg + ".");
        }
        return new Target(checkedPackage(q, q), null);
    }

    private static String checkedPackage(String pkg, String asked) throws Refusal {
        for (String seg : pkg.split("\\.", -1)) {
            if (!SourceVersion.isIdentifier(seg) || SourceVersion.isKeyword(seg)) {
                throw new Refusal(asked + " is no Java package name: \"" + seg + "\" is not an identifier.\n"
                        + "Try: give a package of identifiers, as com.acme.stock.");
            }
        }
        return pkg;
    }

    private static String nameOf(Source src) {
        return src.file().getFileName().toString().replaceFirst("\\.java$", "");
    }

    private static Path srcRootOf(Source src) throws Refusal {
        if (src.root() == null) {
            throw new Refusal(src.rel() + " declares package " + src.pkg()
                    + " but is not in its directory, so jk cannot tell its source root.\n" + "Try: move it into "
                    + src.pkg().replace('.', '/') + "/ under its source root first.");
        }
        return src.root();
    }

    private static boolean declaresTop(Source src, String name) {
        return Pattern.compile(
                        "(?m)^\\s*(?:(?:public|final|abstract|sealed|non-sealed|strictfp|static)\\s+|@\\w+(?:\\([^)]*\\))?\\s+)*(?:class|interface|enum|record|@interface)\\s+"
                                + Pattern.quote(name) + "\\b")
                .matcher(src.text())
                .find();
    }

    /** The qualified name of a type's graph id: {@code java . . . a/b/Outer#Inner#} is a.b.Outer.Inner. */
    static String qualifiedOf(String symbol) {
        String s = symbol.trim();
        int sp = s.lastIndexOf(' ');
        if (sp >= 0) s = s.substring(sp + 1);
        if (s.endsWith("#")) s = s.substring(0, s.length() - 1);
        if (s.endsWith(".")) s = s.substring(0, s.length() - 1);
        return s.replace('/', '.').replace('#', '.');
    }

    static String slash(String p) {
        return p.replace('\\', '/');
    }

    // ---- the workspace's sources --------------------------------------------------------------

    /** The workspace's Java sources, read once a request. */
    static final class Workspace {
        private static final Pattern PACKAGE = Pattern.compile("(?m)^\\s*package\\s+([\\p{L}\\p{N}_$.\\s]+?)\\s*;");
        private static final Set<String> MANIFESTS = Set.of(
                ManifestNames.MANIFEST,
                "pom.xml",
                "build.gradle",
                "build.gradle.kts",
                "settings.gradle",
                "settings.gradle.kts");
        private static final Set<String> OTHER_LANGS = Set.of(".kt", ".kts", ".groovy", ".scala");

        final Path root;
        final List<Source> sources = new ArrayList<>();
        final Map<String, Source> byRel = new LinkedHashMap<>();
        /** The Kotlin, Groovy and Scala sources: jk does not edit them. */
        final List<Path> others = new ArrayList<>();

        private Workspace(Path root) {
            this.root = root;
        }

        static Workspace scan(Path root) throws IOException {
            Workspace ws = new Workspace(root);
            PathUtil.forEachRegularFile(
                    root,
                    dir -> {
                        if (dir.equals(root)) return false;
                        String n = dir.getFileName().toString();
                        if (n.startsWith(".") || n.equals("node_modules")) return true;
                        return OutputDirs.isBuildOutputDir(dir);
                    },
                    (file, attrs) -> {
                        String n = file.getFileName().toString();
                        if (n.endsWith(".java") && attrs.size() < (8 << 20)) ws.add(file);
                        else if (OTHER_LANGS.stream().anyMatch(n::endsWith)) ws.others.add(file);
                    });
            return ws;
        }

        private void add(Path file) throws IOException {
            String text = new String(Files.readAllBytes(file), StandardCharsets.UTF_8);
            Matcher m = PACKAGE.matcher(stripComments(text));
            String pkg = m.find() ? m.group(1).replaceAll("\\s", "") : "";
            Path dir = file.getParent();
            Path r = dir;
            if (!pkg.isEmpty()) {
                String[] segs = pkg.split("\\.");
                for (int i = segs.length - 1; i >= 0 && r != null; i--) {
                    r = r.getFileName() != null && r.getFileName().toString().equals(segs[i]) ? r.getParent() : null;
                }
            }
            String rel = rel(file);
            boolean generated = rel.contains("/generated/")
                    || rel.contains("/generated-sources/")
                    || rel.contains("/generated-test-sources/")
                    || generatedHeader(text);
            Source s = new Source(file, rel, text, pkg, r, generated);
            sources.add(s);
            byRel.put(rel, s);
        }

        String rel(Path p) {
            return slash(root.relativize(p.toAbsolutePath().normalize()).toString());
        }

        /** The directory of the member holding {@code p}: the nearest one with a manifest, else the root. */
        Path memberOf(Path p) {
            for (Path d = p; d != null && d.startsWith(root); d = d.getParent()) {
                Path dir = d;
                if (MANIFESTS.stream().anyMatch(m -> Files.isRegularFile(dir.resolve(m)))) return d;
            }
            return root;
        }

        /** "member a/b", or "the root member". */
        String memberName(Path member) {
            String r = rel(member);
            return r.isEmpty() ? "the root member" : "member " + r;
        }

        /** The source roots of the member at {@code member}. */
        List<Path> rootsOfMember(Path member) {
            Set<Path> out = new LinkedHashSet<>();
            for (Source s : sources) {
                if (s.root() != null && memberOf(s.root()).equals(member)) out.add(s.root());
            }
            return new ArrayList<>(out);
        }

        List<Path> roots() {
            Set<Path> out = new LinkedHashSet<>();
            for (Source s : sources) if (s.root() != null) out.add(s.root());
            return new ArrayList<>(out);
        }

        @Nullable
        Source at(Path file) {
            return byRel.get(rel(file));
        }
    }

    /** A source a tool writes says so in its first lines. */
    static boolean generatedHeader(String text) {
        String head = text.length() > 2000 ? text.substring(0, 2000) : text;
        return head.contains("DO NOT EDIT")
                || head.contains("@Generated(")
                || head.contains("@javax.annotation.Generated")
                || head.contains("@javax.annotation.processing.Generated")
                || head.contains("@jakarta.annotation.Generated");
    }

    /** {@code text} with its comments blanked (string literals kept), offsets unchanged. */
    static String stripComments(String text) {
        StringBuilder b = new StringBuilder(text);
        int i = 0;
        int n = text.length();
        while (i < n) {
            char c = text.charAt(i);
            if (c == '"' || c == '\'') {
                int j = i + 1;
                while (j < n && text.charAt(j) != c && text.charAt(j) != '\n') j += text.charAt(j) == '\\' ? 2 : 1;
                i = j + 1;
            } else if (c == '/' && i + 1 < n && text.charAt(i + 1) == '/') {
                while (i < n && text.charAt(i) != '\n') b.setCharAt(i++, ' ');
            } else if (c == '/' && i + 1 < n && text.charAt(i + 1) == '*') {
                int end = text.indexOf("*/", i + 2);
                end = end < 0 ? n : end + 2;
                for (; i < end; i++) if (text.charAt(i) != '\n') b.setCharAt(i, ' ');
            } else {
                i++;
            }
        }
        return b.toString();
    }

    // ---- the plan -----------------------------------------------------------------------------

    /** One move's analysis and edits. */
    static final class Plan {
        private final Workspace ws;
        private final Source moved;
        private final String from;
        private final String to;
        private final List<Path> classpath;
        /** The type a type move names (the others refuse), or null: every top-level type of the file. */
        private final @Nullable String only;

        private final Map<String, FileEdits> edits = new TreeMap<>();
        private final Set<String> refusals = new LinkedHashSet<>();
        private final Set<String> importsAdded = new TreeSet<>();
        private final Set<String> importsChanged = new TreeSet<>();
        private final Set<String> importsDropped = new TreeSet<>();

        private @Nullable Trees3 t;
        private final Set<TypeElement> tops = new LinkedHashSet<>();
        private final Set<TypeElement> movedTypes = new LinkedHashSet<>();
        private final Map<String, TypeElement> topNames = new LinkedHashMap<>();

        Plan(Workspace ws, Source moved, Target target, List<Path> classpath, @Nullable String only) {
            this.ws = ws;
            this.moved = moved;
            this.from = moved.pkg();
            this.to = target.pkg();
            this.classpath = classpath;
            this.only = only;
        }

        Map<String, Object> run() throws IOException, Refusal {
            if (from.isEmpty()) {
                throw new Refusal(moved.rel() + " is in the default package; jk moves types between named packages.\n"
                        + "Try: give it a package declaration by hand first.");
            }
            if (from.equals(to))
                throw new Refusal(moved.rel() + " is already in " + to + ".\nTry: give another package.");
            if (moved.generated()) {
                throw new Refusal(
                        moved.rel() + " is generated (it says so); a move would be undone when it is generated again.\n"
                                + "Try: change what generates it.");
            }
            checkSplitPackage();
            Analysis a = analyze();
            t = a.t;
            CompilationUnitTree movedCu = a.cus.get(moved.file());
            if (movedCu == null) throw new IllegalStateException("javac did not read " + moved.rel());
            for (Tree d : movedCu.getTypeDecls()) {
                if (d instanceof ClassTree) {
                    Element e = a.t.trees.getElement(TreePath.getPath(movedCu, d));
                    if (e instanceof TypeElement te) tops.add(te);
                }
            }
            if (tops.isEmpty()) throw new Refusal(moved.rel() + " declares no type to move.\nTry: move it by hand.");
            if (only != null
                    && (tops.size() > 1
                            || !tops.iterator().next().getSimpleName().contentEquals(only))) {
                List<String> names =
                        tops.stream().map(e -> e.getSimpleName().toString()).toList();
                throw new Refusal(moved.rel() + " declares " + String.join(", ", names) + ": " + only
                        + " shares its file with other top-level types, which a move of " + only
                        + " alone would leave behind.\n"
                        + "Try: move the file, which moves them all: jk code rename file:" + moved.rel() + " "
                        + ws.rel(srcRootOf(moved).resolve(to.replace('.', '/'))) + "/");
            }
            for (TypeElement te : tops) {
                collectTypes(te);
                topNames.put(te.getSimpleName().toString(), te);
                checkClash(te);
            }
            checkOtherLanguages();
            boolean fromEmpties = ws.sources.stream()
                    .noneMatch(s -> s.pkg().equals(from) && !s.file().equals(moved.file()) && !s.moduleInfo());
            for (Map.Entry<Path, CompilationUnitTree> e : a.cus.entrySet()) {
                Source s = ws.at(e.getKey());
                if (s == null || s.moduleInfo()) continue;
                if (s.file().equals(moved.file())) movedFile(e.getValue(), s);
                else otherFile(e.getValue(), s, fromEmpties);
            }
            List<String> notes = new ArrayList<>();
            moduleInfos(fromEmpties, notes);
            if (!refusals.isEmpty()) {
                String head = String.join("\n", refusals.stream().limit(6).toList());
                throw new Refusal(
                        head
                                + "\nTry: make what is named public (protected, for an override) by hand, or move it with the type, then move.");
            }
            for (FileEdits f : edits.values()) {
                Source s = ws.byRel.get(f.path);
                if (s != null && s.generated() && !f.isEmpty() && !s.file().equals(moved.file())) {
                    throw new Refusal(
                            f.path + " names " + qualified(tops.iterator().next())
                                    + " and is generated (it says so); an edit would be undone when it is generated again.\n"
                                    + "Try: change what generates it to name " + to + ", then move.");
                }
            }
            List<String> nested = new ArrayList<>();
            for (TypeElement te : movedTypes)
                if (!tops.contains(te)) nested.add(te.getSimpleName().toString());
            if (!nested.isEmpty())
                notes.add("With it: its nested type" + (nested.size() == 1 ? " " : "s ") + andList(nested) + ".");
            if (!importsAdded.isEmpty() || !importsChanged.isEmpty() || !importsDropped.isEmpty()) {
                List<String> parts = new ArrayList<>();
                if (!importsChanged.isEmpty()) parts.add("changed in " + count(importsChanged.size(), "file"));
                if (!importsAdded.isEmpty()) parts.add("added in " + count(importsAdded.size(), "file"));
                if (!importsDropped.isEmpty()) parts.add("dropped in " + count(importsDropped.size(), "file"));
                notes.add("Imports " + String.join(", ", parts) + ".");
            }
            List<Object> spellings = new ArrayList<>();
            for (TypeElement te : tops) {
                String n = te.getSimpleName().toString();
                spellings.add(J.obj("old", from + "." + n, "new", to + "." + n));
                spellings.add(J.obj("old", from.replace('.', '/') + "/" + n, "new", to.replace('.', '/') + "/" + n));
            }
            return J.obj(
                    "edits", FileEdits.spanEdits(edits), "notes", new ArrayList<Object>(notes), "spellings", spellings);
        }

        private void collectTypes(TypeElement te) {
            movedTypes.add(te);
            for (Element e : te.getEnclosedElements()) if (e instanceof TypeElement n) collectTypes(n);
        }

        private Trees3 t() {
            Trees3 x = t;
            if (x == null) throw new IllegalStateException("no analysis");
            return x;
        }

        private FileEdits edits(Source s) {
            return edits.computeIfAbsent(s.rel(), k -> new FileEdits(s.rel(), s.text()));
        }

        // ---- checks before the edits ------------------------------------------------------------

        /** The new package in another member's sources: the move would split it. */
        private void checkSplitPackage() throws Refusal {
            Path member = ws.memberOf(srcRootOf(moved));
            for (Source s : ws.sources) {
                if (s.pkg().equals(to)
                        && s.root() != null
                        && !ws.memberOf(s.root()).equals(member)) {
                    String there = ws.memberName(ws.memberOf(s.root()));
                    throw new Refusal(to + " is a package of " + there + " (" + s.rel() + "); moving " + moved.rel()
                            + " into it from "
                            + ws.memberName(member) + " would split the package across members.\n"
                            + "Try: pick a package of " + ws.memberName(member) + ", or move the file into " + there
                            + " by hand.");
                }
            }
        }

        private void checkClash(TypeElement te) throws Refusal {
            String n = te.getSimpleName().toString();
            Elements el = t().elements;
            TypeElement there = el.getTypeElement(to + "." + n);
            Path dest = srcRootOf(moved)
                    .resolve(to.replace('.', '/'))
                    .resolve(moved.file().getFileName().toString());
            if (there != null || Files.exists(dest)) {
                throw new Refusal(to + " already declares " + n + (Files.exists(dest) ? " (" + ws.rel(dest) + ")" : "")
                        + ".\n" + "Try: rename one of them first, or pick another package.");
            }
            if (el.getPackageElement(to + "." + n) != null) {
                throw new Refusal(
                        to + "." + n + " is a package, and a type of the same name beside it would not compile.\n"
                                + "Try: pick another package.");
            }
        }

        /** A Kotlin, Groovy or Scala source naming a moved type: jk does not edit those. */
        private void checkOtherLanguages() throws IOException, Refusal {
            for (Path f : ws.others) {
                String text = Files.readString(f, StandardCharsets.UTF_8);
                for (TypeElement te : tops) {
                    String n = te.getSimpleName().toString();
                    boolean qualifiedUse = Pattern.compile("(?<![\\w.])" + Pattern.quote(from + "." + n) + "\\b")
                            .matcher(text)
                            .find();
                    boolean samePackage = Pattern.compile("(?m)^\\s*package\\s+" + Pattern.quote(from) + "\\s*;?\\s*$")
                                    .matcher(text)
                                    .find()
                            && Pattern.compile("\\b" + Pattern.quote(n) + "\\b")
                                    .matcher(text)
                                    .find();
                    boolean onDemand = Pattern.compile("(?m)^\\s*import\\s+" + Pattern.quote(from) + "\\.\\*")
                                    .matcher(text)
                                    .find()
                            && Pattern.compile("\\b" + Pattern.quote(n) + "\\b")
                                    .matcher(text)
                                    .find();
                    if (qualifiedUse || samePackage || onDemand) {
                        throw new Refusal(ws.rel(f) + " names " + from + "." + n + ", and jk edits Java sources only.\n"
                                + "Try: move the type by hand and fix " + ws.rel(f) + ", or move it after " + ws.rel(f)
                                + " no longer uses it.");
                    }
                }
            }
        }

        // ---- javac ------------------------------------------------------------------------------

        record Analysis(Trees3 t, Map<Path, CompilationUnitTree> cus) {}

        /**
         * javac's attribution of the sources that could name a moved type: the moved file, the old
         * package's (package-private access), and every one spelling a moved name; the rest of the
         * workspace on the source path, read only as far as those reach.
         */
        private Analysis analyze() throws IOException {
            Set<String> names = new LinkedHashSet<>();
            names.add(moved.file().getFileName().toString().replaceFirst("\\.java$", ""));
            Matcher m = Pattern.compile("\\b(?:class|interface|enum|record)\\s+([\\p{L}_$][\\p{L}\\p{N}_$]*)")
                    .matcher(stripComments(moved.text()));
            while (m.find()) names.add(m.group(1));
            Pattern spelled = Pattern.compile("(?<![\\p{L}\\p{N}_$])(?:"
                    + String.join("|", names.stream().map(Pattern::quote).toList()) + ")(?![\\p{L}\\p{N}_$])");
            List<Path> units = new ArrayList<>();
            List<Path> loose = new ArrayList<>();
            for (Source s : ws.sources) {
                if (s.moduleInfo()) continue;
                boolean want = s.file().equals(moved.file())
                        || s.pkg().equals(from)
                        || spelled.matcher(s.text()).find();
                if (want || s.root() == null) (want ? units : loose).add(s.file());
            }
            units.addAll(loose); // off the layout: on no source path, so read as units
            JavaCompiler javac = ToolProvider.getSystemJavaCompiler();
            StandardJavaFileManager std = javac.getStandardFileManager(d -> {}, Locale.ROOT, StandardCharsets.UTF_8);
            std.setLocationFromPaths(StandardLocation.SOURCE_PATH, ws.roots());
            std.setLocationFromPaths(StandardLocation.CLASS_PATH, classpath);
            JavaFileManager fm = new NoModules(std);
            List<String> options = List.of(
                    "-proc:none",
                    "-implicit:none",
                    "-nowarn",
                    "-Xlint:none",
                    "-XDshould-stop.ifError=FLOW",
                    "-encoding",
                    "UTF-8");
            JavacTask task =
                    (JavacTask) javac.getTask(null, fm, d -> {}, options, null, std.getJavaFileObjectsFromPaths(units));
            Map<Path, CompilationUnitTree> cus = new LinkedHashMap<>();
            for (CompilationUnitTree cu : task.parse())
                cus.put(Path.of(cu.getSourceFile().toUri()).toAbsolutePath().normalize(), cu);
            task.analyze();
            return new Analysis(new Trees3(DocTrees.instance(task), task.getElements(), task.getTypes()), cus);
        }

        // ---- the moved file ---------------------------------------------------------------------

        private void movedFile(CompilationUnitTree cu, Source s) {
            Trees3 x = t();
            SourcePositions sp = x.trees.getSourcePositions();
            FileEdits fe = edits(s);
            if (cu.getPackageName() != null) {
                fe.replace(
                        (int) sp.getStartPosition(cu, cu.getPackageName()),
                        (int) sp.getEndPosition(cu, cu.getPackageName()),
                        to);
            }
            Set<String> singles = new TreeSet<>();
            for (ImportTree imp : cu.getImports()) {
                String name = importName(cu, imp, sp);
                if (imp.isStatic()) {
                    rewriteMovedPrefix(cu, imp, sp, fe, name, false);
                    continue;
                }
                if (name.equals(to + ".*")) {
                    drop(cu, imp, sp, fe);
                    continue;
                }
                TypeElement imported = name.endsWith(".*") ? null : x.elements.getTypeElement(name);
                if (imported != null && movedTypes.contains(imported) && tops.contains(imported)) {
                    drop(cu, imp, sp, fe);
                    continue;
                }
                if (rewriteMovedPrefix(cu, imp, sp, fe, name, false)) continue;
                if (imported != null
                        && imported.getEnclosingElement() instanceof PackageElement pe
                        && pe.getQualifiedName().contentEquals(to)) {
                    drop(cu, imp, sp, fe);
                    continue;
                }
                if (!name.endsWith(".*")) singles.add(name.substring(name.lastIndexOf('.') + 1));
            }
            Set<String> add = new TreeSet<>();
            TreePathScanner<Void, Void> uses = new TreePathScanner<>() {
                @Override
                public Void visitIdentifier(IdentifierTree node, Void v) {
                    Element e = x.trees.getElement(getCurrentPath());
                    if (e instanceof TypeElement te
                            && te.getEnclosingElement() instanceof PackageElement pe
                            && !movedTypes.contains(te)) {
                        String pkg = pe.getQualifiedName().toString();
                        String n = te.getSimpleName().toString();
                        if (pkg.equals(from) && node.getName().contentEquals(n)) {
                            if (!singles.contains(n)) add.add(from + "." + n);
                        } else if (!pkg.equals(to)
                                && !singles.contains(n)
                                && node.getName().contentEquals(n)
                                && x.elements.getTypeElement(to + "." + n) != null) {
                            add.add(te.getQualifiedName().toString()); // the new package's own would shadow it
                        }
                    }
                    checkMovedReaches(e, getCurrentPath());
                    return super.visitIdentifier(node, v);
                }

                @Override
                public Void visitMemberSelect(MemberSelectTree node, Void v) {
                    Element e = x.trees.getElement(getCurrentPath());
                    qualifiedUse(cu, node, e, sp, fe, getCurrentPath());
                    if (e != null && !(e instanceof PackageElement)) checkMovedReaches(e, getCurrentPath());
                    return super.visitMemberSelect(node, v);
                }

                @Override
                public Void visitNewClass(NewClassTree node, Void v) {
                    checkMovedReaches(x.trees.getElement(getCurrentPath()), getCurrentPath());
                    return super.visitNewClass(node, v);
                }

                @Override
                public Void visitMethod(MethodTree node, Void v) {
                    Element e = x.trees.getElement(getCurrentPath());
                    if (e instanceof ExecutableElement m) overridesAcross(m, true);
                    return super.visitMethod(node, v);
                }
            };
            scanTypes(cu, uses);
            Set<String> docQualify = new TreeSet<>();
            docs(cu, (ref, target, first, start, end) -> {
                TypeElement top = topOf(target);
                if (top == null || movedTypes.contains(top)) {
                    if (top != null) rewriteDocPrefix(fe, ref, start, end);
                    return;
                }
                String pkg = packageOf(top);
                if (pkg.equals(from)
                        && first.equals(top.getSimpleName().toString())
                        && !singles.contains(first)
                        && !add.contains(from + "." + first)) {
                    docQualify.add(first);
                    int at = s.text().indexOf(first, start);
                    if (at >= 0 && at < end) fe.replace(at, at + first.length(), from + "." + first);
                }
            });
            addImports(cu, s, fe, add);
        }

        private String relOf(TreePath at) {
            Source s = ws.at(Path.of(at.getCompilationUnit().getSourceFile().toUri()));
            return s == null ? at.getCompilationUnit().getSourceFile().getName() : s.rel();
        }

        private String nameOfTops() {
            return andList(tops.stream().map(e -> e.getSimpleName().toString()).toList());
        }

        /** What the moved code reaches in the old package that the move would put out of its reach. */
        private void checkMovedReaches(@Nullable Element e, TreePath at) {
            if (e == null
                    || e instanceof PackageElement
                    || e.getKind() == ElementKind.PARAMETER
                    || e.getKind() == ElementKind.LOCAL_VARIABLE) return;
            TypeElement owner = e instanceof TypeElement te ? te : enclosingType(e);
            if (owner == null || movedTypes.contains(topOf(owner))) return;
            TypeElement top = topOf(owner);
            if (top == null || !packageOf(top).equals(from)) return;
            Set<Modifier> mods = e.getModifiers();
            if (mods.contains(Modifier.PUBLIC) || mods.contains(Modifier.PRIVATE)) return;
            if (mods.contains(Modifier.PROTECTED) && insideSubclassOf(at, owner)) return;
            refusals.add(nameOfTops() + " uses " + describe(e) + ", which is "
                    + (mods.contains(Modifier.PROTECTED) ? "protected" : "package-private") + " in " + from
                    + "; after the move it could not.");
        }

        // ---- every other file ---------------------------------------------------------------------

        private void otherFile(CompilationUnitTree cu, Source s, boolean fromEmpties) {
            Trees3 x = t();
            SourcePositions sp = x.trees.getSourcePositions();
            FileEdits fe = edits(s);
            String pkg = s.pkg();
            boolean inTo = pkg.equals(to);
            Set<String> singleOfMoved = new TreeSet<>(); // simple names a rewritten single-type import keeps
            Set<String> singles = new TreeSet<>();
            Set<String> onDemand = new TreeSet<>();
            for (ImportTree imp : cu.getImports()) {
                String name = importName(cu, imp, sp);
                if (!imp.isStatic() && name.endsWith(".*")) onDemand.add(name.substring(0, name.length() - 2));
                else if (!imp.isStatic()) singles.add(name.substring(name.lastIndexOf('.') + 1));
                if (!imp.isStatic() && name.equals(from + ".*") && fromEmpties) {
                    drop(cu, imp, sp, fe);
                    importsDropped.add(s.rel());
                    continue;
                }
                for (TypeElement top : tops) {
                    String q = from + "." + top.getSimpleName();
                    if (!imp.isStatic() && name.equals(q)) {
                        singleOfMoved.add(top.getSimpleName().toString());
                        if (inTo) {
                            drop(cu, imp, sp, fe);
                            importsDropped.add(s.rel());
                        } else {
                            rewriteMovedPrefix(cu, imp, sp, fe, name, true);
                            importsChanged.add(s.rel());
                        }
                    } else if (name.startsWith(q + ".")) {
                        rewriteMovedPrefix(cu, imp, sp, fe, name, true);
                        importsChanged.add(s.rel());
                    }
                }
            }
            Set<String> add = new TreeSet<>();
            Set<String> simpleUses = new TreeSet<>();
            boolean seesTo = inTo || onDemand.contains(to);
            TreePathScanner<Void, Void> uses = new TreePathScanner<>() {
                @Override
                public Void visitIdentifier(IdentifierTree node, Void v) {
                    Element e = x.trees.getElement(getCurrentPath());
                    if (e instanceof TypeElement te) {
                        String n = node.getName().toString();
                        if (tops.contains(te)) {
                            simpleUses.add(n);
                            if (!inTo && !singleOfMoved.contains(n)) add.add(to + "." + n);
                        } else if (topNames.containsKey(n)
                                && te.getSimpleName().contentEquals(n)
                                && seesTo
                                && !singles.contains(n)) {
                            // Another type of the moved name: the new package's would shadow it (a
                            // file of the new package) or make it ambiguous (an on-demand import).
                            Element encl = te.getEnclosingElement();
                            if (encl instanceof PackageElement pe
                                    && !pe.getQualifiedName().contentEquals(pkg))
                                add.add(te.getQualifiedName().toString());
                            else if (encl instanceof TypeElement outer
                                    && onDemand.contains(
                                            outer.getQualifiedName().toString()))
                                add.add(te.getQualifiedName().toString());
                        }
                    }
                    checkReachesMoved(e, getCurrentPath(), pkg);
                    return super.visitIdentifier(node, v);
                }

                @Override
                public Void visitMemberSelect(MemberSelectTree node, Void v) {
                    Element e = x.trees.getElement(getCurrentPath());
                    qualifiedUse(cu, node, e, sp, fe, getCurrentPath());
                    if (e != null && !(e instanceof PackageElement)) checkReachesMoved(e, getCurrentPath(), pkg);
                    return super.visitMemberSelect(node, v);
                }

                @Override
                public Void visitNewClass(NewClassTree node, Void v) {
                    checkReachesMoved(x.trees.getElement(getCurrentPath()), getCurrentPath(), pkg);
                    return super.visitNewClass(node, v);
                }

                @Override
                public Void visitMethod(MethodTree node, Void v) {
                    Element e = x.trees.getElement(getCurrentPath());
                    if (e instanceof ExecutableElement m && pkg.equals(from)) overridesAcross(m, false);
                    return super.visitMethod(node, v);
                }
            };
            scanTypes(cu, uses);
            if (add.stream()
                            .map(n -> n.substring(n.lastIndexOf('.') + 1))
                            .distinct()
                            .count()
                    < add.size()) {
                refusals.add(s.rel() + " uses two types named " + String.join(" and ", add)
                        + " by their simple name; one import cannot hold both.");
                return;
            }
            docs(cu, (ref, target, first, start, end) -> {
                TypeElement top = topOf(target);
                if (top == null || !movedTypes.contains(top)) return;
                if (rewriteDocPrefix(fe, ref, start, end)) return;
                String n = top.getSimpleName().toString();
                if (first.equals(n) && !inTo && !singleOfMoved.contains(n) && !add.contains(to + "." + n)) {
                    int at = s.text().indexOf(first, start);
                    if (at >= 0 && at < end) fe.replace(at, at + first.length(), to + "." + n);
                }
            });
            if (!add.isEmpty()) importsAdded.add(s.rel());
            addImports(cu, s, fe, add);
        }

        /** Another file's reach into the moved types that the move would cut: package-private, or protected from outside a subclass. */
        private void checkReachesMoved(@Nullable Element e, TreePath at, String pkg) {
            if (e == null || pkg.equals(to) || e instanceof PackageElement) return;
            TypeElement owner = e instanceof TypeElement te ? te : enclosingType(e);
            if (owner == null || !movedTypes.contains(topOf(owner))) return;
            if (e.getKind() == ElementKind.PARAMETER || e.getKind() == ElementKind.LOCAL_VARIABLE) return;
            Set<Modifier> mods = e.getModifiers();
            if (e instanceof TypeElement te && tops.contains(te)) {
                if (!mods.contains(Modifier.PUBLIC))
                    refusals.add(relOf(at) + " uses " + te.getQualifiedName()
                            + ", which is package-private; after the move to " + to + " it could not.");
                return;
            }
            if (mods.contains(Modifier.PUBLIC) || mods.contains(Modifier.PRIVATE)) return;
            if (owner.getKind() == ElementKind.INTERFACE || owner.getKind() == ElementKind.ANNOTATION_TYPE)
                return; // public members
            if (mods.contains(Modifier.PROTECTED) && insideSubclassOf(at, owner)) return;
            refusals.add(relOf(at) + " uses " + describe(e) + ", which is "
                    + (mods.contains(Modifier.PROTECTED) ? "protected" : "package-private") + "; after the move to "
                    + to + " it could not.");
        }

        /**
         * An override across the move: a moved method overriding a package-private one of the old
         * package, or a method of the old package overriding a package-private moved one, would
         * stop overriding without a word from javac.
         */
        private void overridesAcross(ExecutableElement m, boolean fromMoved) {
            Trees3 x = t();
            if (!(m.getEnclosingElement() instanceof TypeElement owner)) return;
            for (TypeMirror st : allSupertypes(owner.asType())) {
                Element se = x.types.asElement(st);
                if (!(se instanceof TypeElement sup)) continue;
                boolean supMoved = movedTypes.contains(topOf(sup));
                if (fromMoved == supMoved) continue;
                TypeElement supTop = topOf(sup);
                if (fromMoved && (supTop == null || !packageOf(supTop).equals(from))) continue;
                for (Element o : sup.getEnclosedElements()) {
                    if (!(o instanceof ExecutableElement om)
                            || o.getKind() != ElementKind.METHOD
                            || !om.getSimpleName().equals(m.getSimpleName())) continue;
                    Set<Modifier> mods = om.getModifiers();
                    if (mods.contains(Modifier.PUBLIC)
                            || mods.contains(Modifier.PROTECTED)
                            || mods.contains(Modifier.PRIVATE)) continue;
                    if (x.elements.overrides(m, om, owner)) {
                        refusals.add(describe(m) + " overrides " + describe(om)
                                + ", which is package-private; after the move it would no longer override it.");
                    }
                }
            }
        }

        private List<TypeMirror> allSupertypes(TypeMirror t0) {
            List<TypeMirror> out = new ArrayList<>();
            List<TypeMirror> todo = new ArrayList<>(t().types.directSupertypes(t0));
            while (!todo.isEmpty()) {
                TypeMirror s = todo.removeFirst();
                if (out.stream().anyMatch(o -> t().types.isSameType(o, s))) continue;
                out.add(s);
                todo.addAll(t().types.directSupertypes(s));
            }
            return out;
        }

        // ---- shared pieces ------------------------------------------------------------------------

        /** A qualified name of a moved type written with its old package: the package becomes the new one. */
        private void qualifiedUse(
                CompilationUnitTree cu,
                MemberSelectTree node,
                @Nullable Element e,
                SourcePositions sp,
                FileEdits fe,
                TreePath at) {
            if (!(e instanceof TypeElement te) || !tops.contains(te)) return;
            Element q = t().trees.getElement(new TreePath(at, node.getExpression()));
            if (!(q instanceof PackageElement)) return;
            long s = sp.getStartPosition(cu, node.getExpression());
            long en = sp.getEndPosition(cu, node.getExpression());
            if (s >= 0 && en > s) fe.replace((int) s, (int) en, to);
        }

        /** An import naming a moved type, its nested types or members, written with the new package. */
        private boolean rewriteMovedPrefix(
                CompilationUnitTree cu, ImportTree imp, SourcePositions sp, FileEdits fe, String name, boolean any) {
            for (TypeElement top : tops) {
                String q = from + "." + top.getSimpleName();
                if (name.equals(q) && !any) continue;
                if (name.equals(q) || name.startsWith(q + ".")) {
                    Tree qid = imp.getQualifiedIdentifier();
                    fe.replace(
                            (int) sp.getStartPosition(cu, qid),
                            (int) sp.getEndPosition(cu, qid),
                            to + name.substring(from.length()));
                    return true;
                }
            }
            return false;
        }

        /** A Javadoc link qualified with a moved type's old package: the new one. */
        private boolean rewriteDocPrefix(FileEdits fe, String ref, int start, int end) {
            for (TypeElement top : tops) {
                String q = from + "." + top.getSimpleName();
                if (ref.equals(q) || ref.startsWith(q + ".") || ref.startsWith(q + "#")) {
                    int at = fe.text.indexOf(q, start);
                    if (at >= 0 && at + q.length() <= end) {
                        fe.replace(at, at + from.length(), to);
                        return true;
                    }
                }
            }
            return false;
        }

        interface DocRef {
            void at(String ref, Element target, String first, int start, int end);
        }

        /** Each Javadoc link of the file that javac resolves: its text, target, first segment and span. */
        private void docs(CompilationUnitTree cu, DocRef f) {
            DocTrees dt = t().trees;
            DocSourcePositions dsp = dt.getSourcePositions();
            TreePathScanner<Void, Void> docScan = new TreePathScanner<>() {
                private void doc() {
                    DocCommentTree dc = dt.getDocCommentTree(getCurrentPath());
                    if (dc == null) return;
                    new DocTreePathScanner<Void, Void>() {
                        @Override
                        public Void visitReference(ReferenceTree node, Void v) {
                            String sig = node.getSignature();
                            int hash = sig.indexOf('#');
                            String type = hash < 0 ? sig : sig.substring(0, hash);
                            int paren = type.indexOf('(');
                            if (paren >= 0) type = type.substring(0, paren);
                            if (type.isBlank()) return null;
                            Element e = dt.getElement(getCurrentPath());
                            if (e == null) return null;
                            long s = dsp.getStartPosition(cu, dc, node);
                            long en = dsp.getEndPosition(cu, dc, node);
                            if (s < 0 || en < s) return null;
                            int dot = type.indexOf('.');
                            f.at(sig, e, dot < 0 ? type : type.substring(0, dot), (int) s, (int) en);
                            return null;
                        }
                    }.scan(new DocTreePath(getCurrentPath(), dc), null);
                }

                @Override
                public Void visitClass(ClassTree node, Void v) {
                    doc();
                    return super.visitClass(node, v);
                }

                @Override
                public Void visitMethod(MethodTree node, Void v) {
                    doc();
                    return super.visitMethod(node, v);
                }

                @Override
                public Void visitVariable(VariableTree node, Void v) {
                    doc();
                    return super.visitVariable(node, v);
                }
            };
            scanTypes(cu, docScan);
        }

        /** The imports dropped, which an added import is not placed beside. */
        private final Set<ImportTree> dropped = new HashSet<>();

        private void drop(CompilationUnitTree cu, ImportTree imp, SourcePositions sp, FileEdits fe) {
            dropped.add(imp);
            fe.deleteLine((int) sp.getStartPosition(cu, imp), (int) sp.getEndPosition(cu, imp));
        }

        /** Adds the imports {@code names} to the file, each among its single-type imports in order. */
        private void addImports(CompilationUnitTree cu, Source s, FileEdits fe, Set<String> names) {
            if (names.isEmpty()) return;
            SourcePositions sp = t().trees.getSourcePositions();
            String text = s.text();
            List<ImportTree> plain = new ArrayList<>();
            ImportTree lastStatic = null;
            for (ImportTree imp : cu.getImports()) {
                if (imp.isStatic()) lastStatic = imp;
                else if (!dropped.contains(imp)) plain.add(imp);
            }
            for (String n : names) {
                String line = "import " + n + ";\n";
                if (!plain.isEmpty()) {
                    ImportTree before = null;
                    for (ImportTree imp : plain) {
                        if (importName(cu, imp, sp).compareTo(n) > 0) {
                            before = imp;
                            break;
                        }
                    }
                    if (before != null) {
                        fe.insert(lineStart(text, (int) sp.getStartPosition(cu, before)), line);
                    } else {
                        fe.insert(lineAfter(text, (int) sp.getEndPosition(cu, plain.getLast())), line);
                    }
                } else if (lastStatic != null) {
                    fe.insert(lineAfter(text, (int) sp.getEndPosition(cu, lastStatic)), "\n" + line);
                } else if (cu.getPackage() != null) {
                    fe.insert(lineAfter(text, (int) sp.getEndPosition(cu, cu.getPackage())), "\n" + line);
                } else {
                    fe.insert(0, line + "\n");
                }
            }
        }

        // ---- module-info --------------------------------------------------------------------------

        /** module-info.java of the moved file's member: its exports and opens of the old package follow the type, its uses and provides name it anew. */
        private void moduleInfos(boolean fromEmpties, List<String> notes) throws Refusal {
            Path member = ws.memberOf(srcRootOf(moved));
            for (Source s : ws.sources) {
                if (!s.moduleInfo()
                        || s.root() == null
                        || !ws.memberOf(s.root()).equals(member)) continue;
                FileEdits fe = edits(s);
                String text = stripComments(s.text());
                for (TypeElement top : tops) {
                    Matcher q = Pattern.compile("(?<![\\w.])" + Pattern.quote(from + "." + top.getSimpleName()) + "\\b")
                            .matcher(text);
                    while (q.find()) fe.replace(q.start(), q.start() + from.length(), to);
                }
                Matcher d = Pattern.compile(
                                "(?m)^([ \\t]*)(exports|opens)\\s+([\\w.]+)\\s*((?:to\\s+[^;]+)?);[^\\n]*\\n?")
                        .matcher(text);
                Map<String, String> toHas = new LinkedHashMap<>();
                List<MatchResult3> fromDirs = new ArrayList<>();
                while (d.find()) {
                    if (d.group(3).equals(to)) toHas.put(d.group(2), d.group(4));
                    if (d.group(3).equals(from))
                        fromDirs.add(new MatchResult3(d.start(), d.end(), d.group(1), d.group(2), d.group(4)));
                }
                for (MatchResult3 m : fromDirs) {
                    String directive = m.indent + m.kind + " " + to
                            + (m.toClause.isBlank() ? "" : " " + m.toClause.trim()) + ";\n";
                    if (toHas.containsKey(m.kind)) {
                        if (!toHas.get(m.kind).isBlank()
                                && !toHas.get(m.kind).replaceAll("\\s", "").equals(m.toClause.replaceAll("\\s", ""))) {
                            throw new Refusal(s.rel() + " " + m.kind + " " + from + " and " + to
                                    + " to different modules; jk cannot tell to whom " + to
                                    + " should be " + (m.kind.equals("exports") ? "exported" : "opened")
                                    + " after the move.\n"
                                    + "Try: make the two " + m.kind + " directives agree in " + s.rel()
                                    + ", then move.");
                        }
                        if (fromEmpties) fe.replace(m.start, m.end, "");
                    } else if (fromEmpties) {
                        fe.replace(m.start, m.end, directive);
                        notes.add(s.rel() + ": " + m.kind + " " + to + " instead of " + from
                                + ", which the move leaves empty.");
                    } else {
                        fe.insert(m.end, directive);
                        notes.add(s.rel() + ": " + m.kind + " " + to + ", as it " + m.kind + " " + from + ".");
                    }
                }
            }
        }

        record MatchResult3(int start, int end, String indent, String kind, String toClause) {}

        // ---- small helpers ------------------------------------------------------------------------

        private @Nullable TypeElement topOf(@Nullable Element e) {
            Element c = e;
            TypeElement last = null;
            while (c != null && !(c instanceof PackageElement)) {
                if (c instanceof TypeElement te) last = te;
                c = c.getEnclosingElement();
            }
            return last;
        }

        private @Nullable TypeElement enclosingType(Element e) {
            Element c = e.getEnclosingElement();
            while (c != null && !(c instanceof TypeElement)) c = c.getEnclosingElement();
            return c instanceof TypeElement te ? te : null;
        }

        private String packageOf(Element e) {
            return t().elements.getPackageOf(e).getQualifiedName().toString();
        }

        private boolean insideSubclassOf(TreePath at, TypeElement owner) {
            Types types = t().types;
            for (TreePath p = at; p != null; p = p.getParentPath()) {
                if (p.getLeaf() instanceof ClassTree) {
                    Element c = t().trees.getElement(p);
                    if (c instanceof TypeElement ct
                            && types.isSubtype(types.erasure(ct.asType()), types.erasure(owner.asType()))) return true;
                }
            }
            return false;
        }

        private String describe(Element e) {
            TypeElement owner = e instanceof TypeElement te ? te : enclosingType(e);
            String o = owner == null ? "" : owner.getQualifiedName().toString();
            return switch (e.getKind()) {
                case CONSTRUCTOR -> "the constructor of " + o;
                case METHOD -> o + "." + e.getSimpleName() + "()";
                case FIELD, ENUM_CONSTANT -> o + "." + e.getSimpleName();
                default ->
                    e instanceof TypeElement te
                            ? te.getQualifiedName().toString()
                            : e.getSimpleName().toString();
            };
        }

        private String qualified(TypeElement te) {
            return te.getQualifiedName().toString();
        }
    }

    /** The trees, elements and types of one analysis. */
    record Trees3(DocTrees trees, Elements elements, Types types) {}

    /** The source path's module-info files left out: the analysis reads the sources as unnamed-module code. */
    static final class NoModules extends ForwardingJavaFileManager<StandardJavaFileManager> {
        NoModules(StandardJavaFileManager m) {
            super(m);
        }

        @Override
        public Iterable<JavaFileObject> list(
                Location location, String packageName, Set<JavaFileObject.Kind> kinds, boolean recurse)
                throws IOException {
            List<JavaFileObject> out = new ArrayList<>();
            for (JavaFileObject f : super.list(location, packageName, kinds, recurse)) {
                if (!f.isNameCompatible("module-info", JavaFileObject.Kind.SOURCE)) out.add(f);
            }
            return out;
        }

        @Override
        public @Nullable JavaFileObject getJavaFileForInput(
                Location location, String className, JavaFileObject.Kind kind) throws IOException {
            if (className.equals("module-info")) return null;
            return super.getJavaFileForInput(location, className, kind);
        }

        @Override
        public @Nullable FileObject getFileForInput(Location location, String packageName, String relativeName)
                throws IOException {
            if (relativeName.equals("module-info.java")) return null;
            return super.getFileForInput(location, packageName, relativeName);
        }
    }

    // ---- text helpers ---------------------------------------------------------------------------

    static String importName(CompilationUnitTree cu, ImportTree imp, SourcePositions sp) {
        Tree q = imp.getQualifiedIdentifier();
        long s = sp.getStartPosition(cu, q);
        long e = sp.getEndPosition(cu, q);
        try {
            CharSequence text = cu.getSourceFile().getCharContent(true);
            if (s >= 0 && e > s)
                return stripComments(text.subSequence((int) s, (int) e).toString())
                        .replaceAll("\\s", "");
        } catch (IOException ex) {
            // the tree's own spelling below
        }
        return q.toString().replaceAll("\\s", "");
    }

    /** Scans each type declaration of {@code cu} with {@code s}, under the unit's path. */
    static void scanTypes(CompilationUnitTree cu, TreePathScanner<Void, Void> s) {
        TreePath top = new TreePath(cu);
        for (Tree d : cu.getTypeDecls()) s.scan(new TreePath(top, d), null);
    }

    static int lineStart(String text, int at) {
        return text.lastIndexOf('\n', at - 1) + 1;
    }

    static int lineAfter(String text, int at) {
        int nl = text.indexOf('\n', at);
        return nl < 0 ? text.length() : nl + 1;
    }

    static String andList(List<String> items) {
        if (items.size() <= 1) return String.join("", items);
        return String.join(", ", items.subList(0, items.size() - 1)) + " and " + items.getLast();
    }

    static String count(int n, String what) {
        return n + " " + what + (n == 1 ? "" : "s");
    }
}
