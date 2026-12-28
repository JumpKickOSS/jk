// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import java.net.URLClassLoader;
import java.util.List;
import javax.tools.ForwardingJavaFileManager;
import javax.tools.JavaFileManager;
import javax.tools.StandardLocation;

/**
 * The file manager a compile hands javac when it has a processor path: javac's own lookups there
 * load through a loader of the compile's instead of one javac builds for the task.
 *
 * <p>javac asks its file manager for a processor-path class loader in every task (its processing
 * environment does so whether or not the processors were installed with {@code setProcessors}),
 * loads its {@code -Xplugin} plugins through it, Error Prone among them and through Error Prone its
 * checkers (NullAway), and closes it when the task ends. The loader it gets here is the one the
 * task's processors are on ({@link TaskProcessors}), so a plugin and a processor of one path share
 * their classes as they do under javac alone; for Error Prone, the one kept between compiles
 * ({@link PluginLoaders}). Loaded for each compile, its classes were defined afresh and thrown away,
 * and the JIT compiled them again: on jk's own tree the pack host loaded 251,000 classes and
 * unloaded 240,000 over a cold build, three edits and the test suite, and its C1/C2 threads were
 * 147 of a cold build's 246 CPU-s and 28 of a warm ABI edit's 54 (e2e/BENCH.md, "Branch {@code
 * jit-cpu}"). Each task still makes its own plugin instance.
 *
 * <p>javac gets a view, a loader that defines nothing and asks the compile's for every class and
 * resource, because it closes the loader it was handed when the task ends.
 */
final class SharedProcessorPath extends ForwardingJavaFileManager<JavaFileManager> {

    private final ClassLoader view;

    SharedProcessorPath(JavaFileManager fm, URLClassLoader loader) {
        super(fm);
        this.view = new View(loader);
    }

    @Override
    public ClassLoader getClassLoader(Location location) {
        return location == StandardLocation.ANNOTATION_PROCESSOR_PATH ? view : super.getClassLoader(location);
    }

    /**
     * Whether javac's {@code -processorpath} is the compile's processor path: the worker spells it
     * unless the module's options name a processor path of their own (or a processor module path,
     * which javac reads through a service loader of its own). A compile that asks javac to export
     * its internals to the processor loader ({@code -XDaccessInternalAPI}) keeps javac's own
     * loader: javac would export them to the view's module, not to the one behind it.
     */
    static boolean javacReadsPath(List<String> extra) {
        for (String o : extra) {
            if (o.equals("-processorpath")
                    || o.equals("--processor-path")
                    || o.equals("--processor-module-path")
                    || o.startsWith("-XDaccessInternalAPI")) return false;
        }
        return true;
    }

    /** A loader with nothing of its own: the one behind it defines every class it hands out. */
    private static final class View extends ClassLoader {
        View(ClassLoader loader) {
            super("jk-processor-path", loader);
        }
    }
}
