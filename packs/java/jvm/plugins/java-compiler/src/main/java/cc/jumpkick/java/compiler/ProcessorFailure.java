// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import cc.jumpkick.host.Errors;
import java.net.URL;
import java.security.CodeSource;
import java.util.List;
import javax.annotation.processing.Processor;
import org.jspecify.annotations.Nullable;

/**
 * An annotation processor threw out of a compile: which one, whether it had started, what it threw
 * and the way out. The compile fails with it, and its class loader is not used again ({@link
 * ProcessorLoaders.ProcessorLoad#retire}): a class whose static initialiser failed fails otherwise
 * the next time it is asked for ({@code NoClassDefFoundError: Could not initialize class}), and a
 * processor may take that for something to live without. Lombok on a JDK newer than it knows did:
 * one build failed, and the next, on the same loader, passed with a warning and none of its work.
 */
final class ProcessorFailure extends RuntimeException {

    private static final long serialVersionUID = 1L;

    /** javac's own side of a call into a processor. */
    private static final String JAVAC = "com.sun.tools.javac.";

    private static final String ENVIRONMENT = JAVAC + "processing.JavacProcessingEnvironment";

    /** The compile's one error. */
    final String said;

    private ProcessorFailure(String message, Throwable cause) {
        super(message, cause);
        this.said = message;
    }

    /**
     * {@code thrown} as the failure of the processor it came out of, one of {@code processors} (none
     * known when javac found them itself); {@code thrown} itself when it came from no processor.
     */
    static RuntimeException of(RuntimeException thrown, List<Processor> processors) {
        for (Throwable t : Errors.chain(thrown)) {
            StackTraceElement[] frames = t.getStackTrace();
            for (int i = 1; i < frames.length; i++) {
                if (!frames[i].getClassName().startsWith(ENVIRONMENT)) continue;
                String called = frames[i - 1].getClassName();
                if (called.startsWith(JAVAC) || called.startsWith("java.")) break;
                boolean starting = frames[i].getClassName().endsWith("$ProcessorState");
                return new ProcessorFailure(
                        "the annotation processor " + named(called, processors)
                                + (starting ? " failed to start" : " failed") + wayOut() + "\n"
                                + ZincJavaCompiler.trace(t),
                        t);
            }
        }
        return thrown;
    }

    /** Where a processor failed, and what to do about it: the end of the sentence that says it did. */
    static String wayOut() {
        int jdk = Runtime.version().feature();
        return " on JDK " + jdk + ", so nothing was compiled: move to a version of it that supports JDK " + jdk
                + ", or take it out of the project's dependencies";
    }

    /**
     * The processor a method of class {@code called} was called on, and its jar: the one of {@code
     * processors} that is or extends it, else {@code called}.
     */
    private static String named(String called, List<Processor> processors) {
        Class<?> found = null;
        for (Processor p : processors) {
            for (Class<?> c = p.getClass(); c != null; c = c.getSuperclass()) {
                if (!c.getName().equals(called)) continue;
                if (found != null && found != p.getClass()) return called;
                found = p.getClass();
            }
        }
        if (found == null) return called;
        String jar = jar(found);
        return found.getName() + (jar == null ? "" : " (" + jar + ")");
    }

    private static @Nullable String jar(Class<?> c) {
        CodeSource source = c.getProtectionDomain().getCodeSource();
        URL at = source == null ? null : source.getLocation();
        if (at == null || !at.getPath().endsWith(".jar")) return null;
        String path = at.getPath();
        return path.substring(path.lastIndexOf('/') + 1);
    }
}
