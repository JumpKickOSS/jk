// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import java.net.URLClassLoader;
import java.util.List;
import javax.tools.ForwardingJavaFileManager;
import javax.tools.JavaFileManager;
import javax.tools.StandardLocation;
import org.jspecify.annotations.Nullable;

/**
 * The file manager a compile hands javac when its processor path has a pooled loader
 * ({@link ProcessorLoaders}): javac's own lookups on the processor path load through that loader
 * instead of one javac builds for the task.
 *
 * <p>javac asks its file manager for a processor-path class loader in every task (its processing
 * environment does so whether or not the processors were installed with {@code setProcessors}),
 * loads its {@code -Xplugin} plugins through it, Error Prone among them and through Error Prone its
 * checkers (NullAway), and closes it when the task ends. Each compile therefore defined those
 * classes afresh and threw them away, and the JIT compiled them again in every compile: on jk's own
 * tree the pack host loaded 251,000 classes and unloaded 240,000 over a cold build, three edits and
 * the test suite, and its C1/C2 threads were 147 of a cold build's 246 CPU-s and 28 of a warm ABI
 * edit's 54 (e2e/BENCH.md, "Branch {@code jit-cpu}"). Through the pooled loader a plugin's classes
 * live as long as the loader, which one compile at a time holds; each task still makes its own
 * plugin instance.
 *
 * <p>javac gets a view, a loader that defines nothing and asks the pooled one for every class and
 * resource, because it closes the loader it was handed when the task ends; the pool closes the
 * pooled one when it retires it.
 */
final class SharedProcessorPath extends ForwardingJavaFileManager<JavaFileManager> {

    private final ClassLoader view;

    SharedProcessorPath(JavaFileManager fm, URLClassLoader pooled) {
        super(fm);
        this.view = new View(pooled);
    }

    @Override
    public ClassLoader getClassLoader(Location location) {
        return location == StandardLocation.ANNOTATION_PROCESSOR_PATH ? view : super.getClassLoader(location);
    }

    /**
     * Whether javac's {@code -processorpath} is the one the pooled loader was built from: the
     * worker spells it unless the module's options name a processor path of their own (or a
     * processor module path, which javac reads through a service loader of its own). A compile that
     * asks javac to export its internals to the processor loader ({@code -XDaccessInternalAPI})
     * keeps javac's own loader: javac would export them to the view's module, not the pooled one's.
     */
    static boolean javacReadsPooledPath(@Nullable List<String> extra) {
        if (extra == null) return true;
        for (String o : extra) {
            if (o.equals("-processorpath")
                    || o.equals("--processor-path")
                    || o.equals("--processor-module-path")
                    || o.startsWith("-XDaccessInternalAPI")) return false;
        }
        return true;
    }

    /** A loader with nothing of its own: the pooled loader defines every class it hands out. */
    private static final class View extends ClassLoader {
        View(ClassLoader pooled) {
            super("jk-processor-path", pooled);
        }
    }
}
