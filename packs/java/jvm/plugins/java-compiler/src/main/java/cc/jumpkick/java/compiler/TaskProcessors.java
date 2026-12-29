// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import java.io.IOException;
import java.net.MalformedURLException;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.ServiceConfigurationError;
import java.util.ServiceLoader;
import javax.annotation.processing.Processor;

/**
 * The annotation processors of one javac task: a class loader of their own over the processor path,
 * and one instance of each processor registered there. Closed with the task.
 *
 * <p>Neither outlives the task, as in Maven, Gradle and javac itself. Instances cannot: {@link
 * javax.annotation.processing.AbstractProcessor#init} is single-shot. Classes may not: processors
 * keep static state and take it for the state of the running compile. Lombok sets a static flag when it
 * first runs, which lombok-mapstruct-binding reads to tell MapStruct that the types it looks at are
 * complete; on a loader that had run Lombok before, MapStruct mapped beans that had no accessors
 * yet, and the second compile failed where the first had passed. So a task is a compile's unit
 * here, not the compile: an incremental compile runs one javac task per cycle, and its second
 * cycle is owed the same start.
 */
final class TaskProcessors implements AutoCloseable {

    private final URLClassLoader loader;
    private final List<Processor> processors;

    private TaskProcessors(URLClassLoader loader, List<Processor> processors) {
        this.loader = loader;
        this.processors = processors;
    }

    /**
     * Loads the processors that {@code options} name ({@code -processor a.B,c.D}), as javac does, else
     * those {@code processorPath} registers.
     */
    static TaskProcessors load(List<Path> processorPath, String... options) {
        int at = Arrays.asList(options).lastIndexOf("-processor");
        if (at < 0 || at + 1 >= options.length) return load(processorPath);
        URLClassLoader loader = new URLClassLoader(urls(processorPath), ClassLoader.getPlatformClassLoader());
        List<Processor> processors = new ArrayList<>();
        for (String name : options[at + 1].split(",")) {
            try {
                processors.add((Processor)
                        loader.loadClass(name.strip()).getDeclaredConstructor().newInstance());
            } catch (ReflectiveOperationException | ClassCastException e) {
                close(loader);
                throw new IllegalStateException(
                        "-processor names " + name.strip()
                                + ", which is no annotation processor on the processor path: " + e,
                        e);
            } catch (LinkageError e) {
                close(loader);
                throw unlinkable(e);
            }
        }
        return new TaskProcessors(loader, List.copyOf(processors));
    }

    /**
     * Loads the processors {@code processorPath} registers. Every registration is read, not the first
     * alone, and one that is broken fails here, where the compile turns it into a diagnosed result.
     */
    static TaskProcessors load(List<Path> processorPath) {
        URLClassLoader loader = new URLClassLoader(urls(processorPath), ClassLoader.getPlatformClassLoader());
        List<Processor> processors = new ArrayList<>();
        try {
            for (Processor p : ServiceLoader.load(Processor.class, loader)) processors.add(p);
        } catch (ServiceConfigurationError e) {
            close(loader);
            throw unusable(e);
        } catch (LinkageError e) {
            close(loader);
            throw unlinkable(e);
        }
        return new TaskProcessors(loader, List.copyOf(processors));
    }

    /**
     * The loader. Its parent is the platform loader, so {@link Processor} resolves and {@link
     * ServiceLoader} inherits no registration from the worker's own classpath.
     */
    URLClassLoader loader() {
        return loader;
    }

    /** The processors, in the order the path registers them; none when it registers none. */
    List<Processor> processors() {
        return processors;
    }

    @Override
    public void close() {
        close(loader);
    }

    private static void close(URLClassLoader loader) {
        try {
            loader.close();
        } catch (IOException ignored) {
            // nothing compiles against it any more; unload is best-effort
        }
    }

    /** {@code processorPath} as a class loader takes it. */
    static URL[] urls(List<Path> processorPath) {
        URL[] urls = new URL[processorPath.size()];
        for (int i = 0; i < urls.length; i++) {
            try {
                urls[i] = processorPath.get(i).toUri().toURL();
            } catch (MalformedURLException e) {
                throw new IllegalArgumentException("bad processor path entry: " + processorPath.get(i), e);
            }
        }
        return urls;
    }

    /** A processor that is registered and not there, or whose constructor or class initialiser threw. */
    private static IllegalStateException unusable(ServiceConfigurationError e) {
        Throwable cause = e.getCause();
        return new IllegalStateException(
                "broken annotation processor registration: " + e.getMessage()
                        + (cause == null ? "" : ProcessorFailure.wayOut() + "\n" + ZincJavaCompiler.trace(cause)),
                e);
    }

    /**
     * A processor whose class does not link on the processor path (a class it needs is on no entry
     * of it): named, as a compile failure, not an {@link Error} past every catch of the compile.
     */
    static IllegalStateException unlinkable(LinkageError e) {
        if (e instanceof UnsupportedClassVersionError) {
            return new IllegalStateException(
                    "an annotation processor on the processor path is built for a newer JDK than the one that"
                            + " compiles (" + e.getMessage() + "): take a version of it for JDK "
                            + Runtime.version().feature(),
                    e);
        }
        return new IllegalStateException(
                "an annotation processor on the processor path cannot load (" + e + "): a class it needs is"
                        + " not on the processor path; add its dependency there, or turn processing off"
                        + " with -proc:none",
                e);
    }
}
