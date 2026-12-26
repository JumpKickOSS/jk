// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;

/**
 * Code a compile runs, rather than links against, when it finds it on its classpath: an annotation
 * processor, a javac plugin, an Error Prone check, a Groovy AST transform, a Scala macro. What such
 * code does is in its method bodies and in what they call, so its interface says too little.
 */
public final class CompilerExtensions {

    private CompilerExtensions() {}

    /** The service files that register one. */
    private static final List<String> SERVICES = List.of(
            "META-INF/services/javax.annotation.processing.Processor",
            "META-INF/services/com.sun.source.util.Plugin",
            "META-INF/services/com.google.errorprone.bugpatterns.BugChecker",
            "META-INF/services/org.codehaus.groovy.transform.ASTTransformation");

    /**
     * What a class that is one without a registration names, in a line of its API: the annotation of
     * a Groovy local transform or macro method, a macro implementation's context (Scala 2) or quotes
     * (Scala 3).
     */
    private static final List<String> MARKS = List.of(
            "Lorg/codehaus/groovy/transform/GroovyASTTransformation;",
            "Lorg/codehaus/groovy/macro/runtime/Macro;",
            "Lscala/reflect/macros/",
            "Lscala/quoted/Quotes;");

    /** Whether the classes tree {@code entry} registers one by a service file. */
    public static boolean registeredIn(Path entry) {
        for (String service : SERVICES) if (Files.isRegularFile(entry.resolve(service))) return true;
        return false;
    }

    /** Whether {@code apiLine}, a line of {@link ClassAbi#apiLines}, is one's. */
    static boolean marks(String apiLine) {
        for (String mark : MARKS) if (apiLine.contains(mark)) return true;
        return false;
    }
}
