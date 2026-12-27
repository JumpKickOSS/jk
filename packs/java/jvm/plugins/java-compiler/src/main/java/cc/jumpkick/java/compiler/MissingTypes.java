// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import cc.jumpkick.host.PathUtil;
import java.io.ByteArrayOutputStream;
import java.io.DataOutputStream;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.Iterator;
import java.util.List;
import java.util.Map;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import sbt.internal.inc.ClassToAPI;
import sbt.internal.inc.classpath.ClasspathUtil;
import scala.jdk.javaapi.CollectionConverters;

/**
 * Empty stand-ins for types a library's classes name and no classpath entry has. Zinc's Java
 * analysis loads each compiled class and reflects over it and its supertypes, which the JVM refuses
 * whole when one member's signature names a type it cannot load; javac never minds, as long as no
 * source uses that member. The analysis reads a type in a signature by its name alone, so an empty
 * class of that name gives it what the real one would, and the module stays incremental.
 *
 * <p>They are kept in the workdir as a directory that ends the analysis's classpath, so a real type
 * always wins, and that javac never sees ({@link RecordingJavaCompiler}): a source that names a
 * missing type fails as it should. A {@code java.*} type cannot be stood in for, since the JVM
 * defines those from the JDK alone: {@link AnalysisOffCompile} has that case.
 */
final class MissingTypes {

    private static final Pattern BINARY_NAME =
            Pattern.compile("\\p{javaJavaIdentifierStart}\\p{javaJavaIdentifierPart}*"
                    + "(\\.\\p{javaJavaIdentifierStart}\\p{javaJavaIdentifierPart}*)*");

    private static final int ACC_PUBLIC = 0x0001;
    private static final int ACC_SUPER = 0x0020;
    private static final int ACC_INTERFACE = 0x0200;
    private static final int ACC_ABSTRACT = 0x0400;

    private final Path dir;

    private MissingTypes(Path dir) {
        this.dir = dir;
    }

    static MissingTypes in(Path workdir) {
        return new MissingTypes(workdir.resolve("missing-types"));
    }

    /** The directory the stand-ins are in; absent while there are none. */
    Path directory() {
        return dir;
    }

    boolean any() {
        return Files.isDirectory(dir);
    }

    /**
     * The class files of the stand-ins: what an analysis may have recorded as a library. None when they
     * cannot be read, which forecasts their users' compile.
     */
    List<Path> files() {
        List<Path> out = new ArrayList<>();
        try {
            if (any()) PathUtil.forEachRegularFile(dir, (file, attrs) -> out.add(file));
        } catch (IOException unreadable) {
            return List.of();
        }
        return out;
    }

    /**
     * Stand in for every type the analysis of the classes in {@code classOutput} would miss, found by
     * reading each as the analysis does. A class that still cannot be read is left to the analysis,
     * which says why.
     */
    void complete(Path classOutput, List<Path> classpath) {
        try {
            standIn(classOutput, classpath);
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    private void standIn(Path classOutput, List<Path> classpath) throws IOException {
        // Found anew: a library that changed may use one as another kind of type.
        PathUtil.deleteRecursivelyOrThrow(dir);
        List<String> unread = new ArrayList<>();
        PathUtil.forEachRegularFile(classOutput, (file, attrs) -> {
            String rel = PathUtil.slashedUnder(classOutput, file);
            if (rel.endsWith(".class") && !rel.endsWith("module-info.class"))
                unread.add(rel.substring(0, rel.length() - ".class".length()).replace('/', '.'));
        });
        // The kind each type this pass stood in for has: true an interface.
        Map<String, Boolean> made = new HashMap<>();
        // A loader remembers a type it did not find, so each round of stand-ins gets a new one.
        boolean added = true;
        while (added) {
            added = false;
            try (URLClassLoader loader = loader(classOutput, classpath)) {
                for (Iterator<String> names = unread.iterator(); names.hasNext(); ) {
                    try {
                        Class<?> type = Class.forName(names.next(), false, loader);
                        ClassToAPI.apply(CollectionConverters.asScala(List.<Class<?>>of(type))
                                .toSeq());
                        names.remove();
                    } catch (LinkageError | TypeNotPresentException | ClassNotFoundException e) {
                        if (standInFor(e, made, loader)) added = true;
                        else names.remove();
                    }
                }
            }
        }
    }

    /** The loader Zinc's analysis reads the classes through, the stand-ins last. */
    private URLClassLoader loader(Path classOutput, List<Path> classpath) throws IOException {
        List<URL> urls = new ArrayList<>();
        urls.add(classOutput.toUri().toURL());
        for (Path entry : classpath) urls.add(entry.toUri().toURL());
        Files.createDirectories(dir); // a directory's URL ends in a slash only when it is there
        urls.add(dir.toUri().toURL());
        return new URLClassLoader(urls.toArray(new URL[0]), ClasspathUtil.rootLoader());
    }

    /** Whether a stand-in, a new one or one of the other kind, may let the class {@code e} is about be read. */
    private boolean standInFor(Throwable e, Map<String, Boolean> made, ClassLoader loader) throws IOException {
        if (e instanceof IncompatibleClassChangeError) {
            // A type some class extends, stood in for as an interface, as most missing supertypes are.
            boolean changed = false;
            for (String word : String.valueOf(e.getMessage()).split("[\\s,]+")) {
                if (Boolean.TRUE.equals(made.get(word))) {
                    write(word, false);
                    made.put(word, false);
                    changed = true;
                }
            }
            return changed;
        }
        String name = missing(e);
        if (name == null) return false;
        if (made.containsKey(name)) return true; // stood in for this round, after the loader missed it
        if (loader.getResource(name.replace('.', '/') + ".class") != null) return false; // there, and broken
        write(name, true);
        made.put(name, true);
        return true;
    }

    /**
     * Whether {@code e}, thrown by the analysis, is about a type that can be stood in for, or may be
     * about a stand-in that is no longer the kind of type the libraries use it as.
     */
    boolean concerns(Throwable e) {
        return missing(e) != null || e instanceof IncompatibleClassChangeError && any();
    }

    private static @Nullable String missing(Throwable e) {
        String name;
        if (e instanceof TypeNotPresentException absent) name = absent.typeName();
        else if (e instanceof NoClassDefFoundError error) name = AnalysisOffCompile.missingType(error);
        else return null;
        return !name.startsWith("java.") && BINARY_NAME.matcher(name).matches() ? name : null;
    }

    private void write(String name, boolean isInterface) throws IOException {
        Path file = dir.resolve(name.replace('.', '/') + ".class");
        Files.createDirectories(file.getParent());
        Files.write(file, classFile(name.replace('.', '/'), isInterface));
    }

    /** An empty public type: no members, {@code Object} its superclass. */
    private static byte[] classFile(String internalName, boolean isInterface) throws IOException {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        DataOutputStream out = new DataOutputStream(bytes);
        out.writeInt(0xCAFEBABE);
        out.writeInt(52); // minor 0, major 52: Java 8, which every worker JDK reads
        out.writeShort(5); // the constant pool's count, one more than its entries
        out.writeByte(1);
        out.writeUTF(internalName);
        out.writeByte(7);
        out.writeShort(1);
        out.writeByte(1);
        out.writeUTF("java/lang/Object");
        out.writeByte(7);
        out.writeShort(3);
        out.writeShort(ACC_PUBLIC | (isInterface ? ACC_INTERFACE | ACC_ABSTRACT : ACC_SUPER));
        out.writeShort(2); // this class
        out.writeShort(4); // its superclass
        for (int none = 0; none < 4; none++) out.writeShort(0); // interfaces, fields, methods, attributes
        return bytes.toByteArray();
    }
}
