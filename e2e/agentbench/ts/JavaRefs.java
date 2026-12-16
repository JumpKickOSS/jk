import com.sun.source.tree.ClassTree;
import com.sun.source.tree.CompilationUnitTree;
import com.sun.source.tree.LambdaExpressionTree;
import com.sun.source.tree.MemberReferenceTree;
import com.sun.source.tree.MethodInvocationTree;
import com.sun.source.tree.MethodTree;
import com.sun.source.tree.NewClassTree;
import com.sun.source.tree.Tree;
import com.sun.source.util.JavacTask;
import com.sun.source.util.TreePath;
import com.sun.source.util.TreePathScanner;
import com.sun.source.util.Trees;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.stream.Stream;
import javax.lang.model.element.Element;
import javax.lang.model.element.ExecutableElement;
import javax.lang.model.element.TypeElement;
import javax.tools.JavaCompiler;
import javax.tools.StandardJavaFileManager;
import javax.tools.ToolProvider;

/**
 * The agent bench's Java truths, from javac's own attribution (the Java side of tsrefs.mjs): who
 * calls a method, read from the compiler's symbols, not from text.
 *
 * <pre>
 *   java JavaRefs.java ROOT [--cp CLASSPATH] --src DIR [--src DIR...] calls   CLASS#METHOD
 *   java JavaRefs.java ROOT [--cp CLASSPATH] --src DIR [--src DIR...] callers CLASS#METHOD   (transitive)
 *   java JavaRefs.java ROOT [--cp CLASSPATH] --src DIR [--src DIR...] fanout                (every method's files)
 *   java JavaRefs.java ROOT [--cp CLASSPATH] --src DIR [--src DIR...] edges                 (callee, caller, file)
 * </pre>
 *
 * CLASS is a binary name (org.apache.commons.lang3.StringUtils), METHOD a simple name: every
 * overload counts. A call is a method invocation, a method reference or (for a constructor,
 * METHOD "&lt;init&gt;") an instance creation. Each line printed is JSON: {"file", "line",
 * "caller", "name", "end"} (the offsets of the method's name, -1 for a creation, and of the call's
 * end, in chars), the caller as Type.method of the innermost declared method around it (a lambda's
 * is its method's; a field initializer's is the type's "&lt;init&gt;"), paths relative to ROOT.
 */
public final class JavaRefs {
    record Site(String file, long line, String caller, String callee, long name, long end) {}

    public static void main(String[] args) throws IOException {
        Path root = Path.of(args[0]).toAbsolutePath();
        String cp = "";
        List<Path> srcs = new ArrayList<>();
        int i = 1;
        for (; i < args.length && args[i].startsWith("--"); i += 2) {
            if (args[i].equals("--cp")) {
                cp = args[i + 1];
            } else if (args[i].equals("--src")) {
                srcs.add(root.resolve(args[i + 1]));
            }
        }
        String mode = args[i];
        String target = i + 1 < args.length ? args[i + 1] : "";
        List<Path> files = new ArrayList<>();
        for (Path s : srcs) {
            try (Stream<Path> w = Files.walk(s)) {
                w.filter(p -> p.toString().endsWith(".java")).sorted().forEach(files::add);
            }
        }
        List<Site> sites = scan(root, cp, files);
        switch (mode) {
            case "calls" -> sites.stream().filter(s -> s.callee.equals(target)).forEach(JavaRefs::print);
            case "callers" -> {
                Map<String, Set<String>> into = new LinkedHashMap<>();
                for (Site s : sites) {
                    into.computeIfAbsent(s.callee, k -> new LinkedHashSet<>()).add(s.caller);
                }
                Set<String> seen = new TreeSet<>();
                ArrayDeque<String> todo = new ArrayDeque<>(List.of(target));
                while (!todo.isEmpty()) {
                    String t = todo.pop();
                    for (String c : into.getOrDefault(t, Set.of())) {
                        String key = c.substring(0, c.indexOf('|'));
                        if (seen.add(c)) {
                            todo.push(key);
                        }
                    }
                }
                seen.forEach(c -> System.out.println("{\"caller\": \"" + c.substring(c.indexOf('|') + 1) + "\", \"id\": \"" + c.substring(0, c.indexOf('|')) + "\"}"));
            }
            case "fanout" -> {
                Map<String, Set<String>> by = new LinkedHashMap<>();
                for (Site s : sites) {
                    by.computeIfAbsent(s.callee, k -> new TreeSet<>()).add(s.file);
                }
                by.forEach((k, v) -> System.out.println(v.size() + " " + k));
            }
            case "edges" -> sites.forEach(s -> System.out.println(s.callee + "\t" + s.caller.substring(0, s.caller.indexOf('|')) + "\t" + s.file));
            default -> throw new IllegalArgumentException(mode);
        }
    }

    static void print(Site s) {
        System.out.println("{\"file\": \"" + s.file + "\", \"line\": " + s.line + ", \"caller\": \"" + s.caller.substring(s.caller.indexOf('|') + 1)
                + "\", \"name\": " + s.name + ", \"end\": " + s.end + "}");
    }

    static List<Site> scan(Path root, String cp, List<Path> files) throws IOException {
        JavaCompiler javac = ToolProvider.getSystemJavaCompiler();
        StandardJavaFileManager fm = javac.getStandardFileManager(null, null, null);
        List<String> opts = new ArrayList<>(List.of("-proc:none", "-encoding", "UTF-8", "-Xmaxerrs", "100000"));
        if (!cp.isEmpty()) {
            opts.addAll(List.of("-cp", cp));
        }
        JavacTask task = (JavacTask) javac.getTask(null, fm, d -> { }, opts, null, fm.getJavaFileObjectsFromPaths(files));
        Iterable<? extends CompilationUnitTree> units = task.parse();
        task.analyze();
        Trees trees = Trees.instance(task);
        List<Site> out = new ArrayList<>();
        for (CompilationUnitTree unit : units) {
            String file = root.relativize(Path.of(unit.getSourceFile().toUri())).toString();
            new TreePathScanner<Void, Void>() {
                void add(Tree t) {
                    Element e = trees.getElement(getCurrentPath());
                    if (!(e instanceof ExecutableElement ex) || !(ex.getEnclosingElement() instanceof TypeElement owner)) {
                        return;
                    }
                    String callee = owner.getQualifiedName() + "#" + ex.getSimpleName();
                    var pos = trees.getSourcePositions();
                    long line = unit.getLineMap().getLineNumber(pos.getStartPosition(unit, t));
                    // Where the method's name starts (a rename's edit) and where the call ends.
                    long name = -1;
                    if (t instanceof MethodInvocationTree mi) {
                        name = pos.getEndPosition(unit, mi.getMethodSelect()) - ex.getSimpleName().length();
                    } else if (t instanceof MemberReferenceTree) {
                        name = pos.getEndPosition(unit, t) - ex.getSimpleName().length();
                    }
                    out.add(new Site(file, line, caller(getCurrentPath()), callee, name, pos.getEndPosition(unit, t)));
                }

                @Override
                public Void visitMethodInvocation(MethodInvocationTree t, Void v) {
                    add(t);
                    return super.visitMethodInvocation(t, v);
                }

                @Override
                public Void visitMemberReference(MemberReferenceTree t, Void v) {
                    add(t);
                    return super.visitMemberReference(t, v);
                }

                @Override
                public Void visitNewClass(NewClassTree t, Void v) {
                    add(t);
                    return super.visitNewClass(t, v);
                }

                String caller(TreePath p) {
                    String method = null;
                    for (TreePath q = p; q != null; q = q.getParentPath()) {
                        Tree t = q.getLeaf();
                        if (t instanceof MethodTree m && method == null) {
                            method = m.getName().toString();
                        } else if (t instanceof ClassTree c) {
                            Element e = trees.getElement(q);
                            if (e instanceof TypeElement te && !c.getSimpleName().isEmpty()) {
                                String m = method == null ? "<init>" : method;
                                return te.getQualifiedName() + "#" + m + "|" + c.getSimpleName() + "." + m;
                            }
                            method = null; // an anonymous class's method belongs to the method around the class
                        } else if (t instanceof LambdaExpressionTree) {
                            continue;
                        }
                    }
                    return "?#?|?";
                }
            }.scan(unit, null);
        }
        return out;
    }
}
