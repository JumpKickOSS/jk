// Count prints the class and method declarations javac's parser finds, one
// "kind<TAB>name" line each, as the oracle for the Java correctness check.
// Run: java Count.java File.java
import com.sun.source.tree.*;
import com.sun.source.util.*;
import java.util.*;
import javax.tools.*;

public class Count {
    public static void main(String[] args) throws Exception {
        JavaCompiler c = ToolProvider.getSystemJavaCompiler();
        StandardJavaFileManager fm = c.getStandardFileManager(null, null, null);
        JavacTask task = (JavacTask) c.getTask(null, fm, d -> {}, List.of("-proc:none"), null,
                fm.getJavaFileObjects(args));
        Deque<String> owners = new ArrayDeque<>();
        for (CompilationUnitTree cu : task.parse()) {
            new TreeScanner<Void, Void>() {
                @Override public Void visitClass(ClassTree t, Void v) {
                    String n = t.getSimpleName().toString();
                    if (!n.isEmpty()) System.out.println("type\t" + n);
                    owners.push(n);
                    try { return super.visitClass(t, v); } finally { owners.pop(); }
                }
                @Override public Void visitMethod(MethodTree t, Void v) {
                    String n = t.getName().toString();
                    if (n.equals("<init>")) n = owners.peek();
                    System.out.println("method\t" + n);
                    return super.visitMethod(t, v);
                }
            }.scan(cu, null);
        }
    }
}
