// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import cc.jumpkick.java.compiler.ProvenanceFileManager.Jdk18;
import com.sun.source.util.JavacTask;
import com.sun.source.util.TaskEvent;
import com.sun.source.util.TaskListener;
import java.io.IOException;
import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.util.Iterator;
import java.util.List;
import javax.annotation.processing.ProcessingEnvironment;
import javax.annotation.processing.Processor;
import javax.tools.FileObject;
import javax.tools.ForwardingJavaFileManager;
import javax.tools.JavaFileManager;
import javax.tools.JavaFileObject;
import org.jspecify.annotations.Nullable;

/**
 * One task's processors, handed to javac so that the origins of each file they write reach {@link
 * ProvenanceFileManager} whatever file manager lies between it and javac's Filer.
 *
 * <p>Lombok's processor, when javac starts it, puts a manager of its own over the task's, in the
 * Filer too; plugins (Manifold) do as much. Such a manager overrides the plain {@code
 * getJavaFileForOutput}, and from then on the JDK's forwarding manager turns the Filer's call, which
 * lists a file's origins, into the plain one, for every processor of the task. So a manager that
 * notes the origins ({@link Carrier}) is kept over whatever the Filer has: javac takes a processor
 * from the iterator only when it starts it, after the ones before it, and tells its listeners of
 * each round before a processor runs in it. A processor that wraps the manager as it starts and
 * writes in that same round, the last on the path, is not caught up with: its files come without
 * origins, and the next compile is whole.
 *
 * <p>The processors are handed over as they are, not behind a delegate, because javac names a
 * processor's class in what it says of it. javac's Filer is reached by reflection; where it cannot
 * be, no origins are carried and what is written through a wrapper is recorded without any.
 */
final class FilerOrigins implements Iterable<Processor>, TaskListener {

    private static final @Nullable Method CONTEXT;
    private static final @Nullable Method ENVIRONMENT;
    private static final @Nullable Field FILE_MANAGER;

    static {
        Method context = null;
        Method environment = null;
        Field fileManager = null;
        try {
            context = Class.forName("com.sun.tools.javac.api.BasicJavacTask").getMethod("getContext");
            environment = Class.forName("com.sun.tools.javac.processing.JavacProcessingEnvironment")
                    .getMethod("instance", Class.forName("com.sun.tools.javac.util.Context"));
            fileManager =
                    Class.forName("com.sun.tools.javac.processing.JavacFiler").getDeclaredField("fileManager");
            fileManager.setAccessible(true);
        } catch (ReflectiveOperationException | RuntimeException | LinkageError unreachable) {
            fileManager = null;
        }
        CONTEXT = context;
        ENVIRONMENT = environment;
        FILE_MANAGER = fileManager;
    }

    private final JavacTask task;
    private final ApProvenance provenance;
    private final List<Processor> processors;

    FilerOrigins(JavacTask task, ApProvenance provenance, List<Processor> processors) {
        this.task = task;
        this.provenance = provenance;
        this.processors = processors;
    }

    /** Test seam: whether javac's Filer can be reached. */
    static boolean reached() {
        return FILE_MANAGER != null;
    }

    @Override
    public Iterator<Processor> iterator() {
        Iterator<Processor> all = processors.iterator();
        return new Iterator<>() {
            @Override
            public boolean hasNext() {
                return all.hasNext();
            }

            @Override
            public Processor next() {
                carry();
                return all.next();
            }
        };
    }

    @Override
    public void started(TaskEvent e) {
        if (e.getKind() == TaskEvent.Kind.ANNOTATION_PROCESSING_ROUND) carry();
    }

    /** Puts a {@link Carrier} over the Filer's manager, unless one is there. */
    private void carry() {
        Method context = CONTEXT;
        Method environment = ENVIRONMENT;
        Field fileManager = FILE_MANAGER;
        if (context == null || environment == null || fileManager == null) return;
        try {
            Object env = environment.invoke(null, context.invoke(task));
            if (!(env instanceof ProcessingEnvironment processing)) return;
            Object filer = processing.getFiler();
            if (fileManager.get(filer) instanceof JavaFileManager now && !(now instanceof Carrier)) {
                fileManager.set(filer, new Carrier(now, provenance));
            }
        } catch (ReflectiveOperationException | RuntimeException unreachable) {
            // As where it cannot be reached at all: files come without origins.
        }
    }

    /** Notes the origins the Filer names while the managers below answer it. */
    private static final class Carrier extends ForwardingJavaFileManager<JavaFileManager> {
        private final ApProvenance provenance;

        Carrier(JavaFileManager fm, ApProvenance provenance) {
            super(fm);
            this.provenance = provenance;
        }

        /** The Filer's call on JDK 18 and later: a plain method here, as {@link ProvenanceFileManager}'s is. */
        public JavaFileObject getJavaFileForOutputForOriginatingFiles(
                Location location, String className, JavaFileObject.Kind kind, FileObject... originatingFiles)
                throws IOException {
            provenance.carry(originatingFiles);
            try {
                return (JavaFileObject)
                        Jdk18.call(Jdk18.JAVA_FILE, fileManager, location, className, kind, originatingFiles);
            } finally {
                provenance.arrived();
            }
        }

        /** The Filer's call for a resource; see the method above. */
        public FileObject getFileForOutputForOriginatingFiles(
                Location location, String pkg, String relativeName, FileObject... originatingFiles) throws IOException {
            provenance.carry(originatingFiles);
            try {
                return (FileObject) Jdk18.call(Jdk18.FILE, fileManager, location, pkg, relativeName, originatingFiles);
            } finally {
                provenance.arrived();
            }
        }
    }
}
