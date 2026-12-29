// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.PathUtil;
import cc.jumpkick.task.ClassAbi;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;
import org.objectweb.asm.AnnotationVisitor;
import org.objectweb.asm.ClassReader;
import org.objectweb.asm.ClassVisitor;
import org.objectweb.asm.Opcodes;

/**
 * What of the classes a Kotlin compile reads its incremental compiler cannot be trusted with. It
 * finds the uses of a changed class by the names it noted of them, and it notes none for much of
 * what Kotlin makes of a class: {@code b.v} for {@code getV} and {@code setV}, {@code F { }} for an
 * interface of one method, a constructor under the class's name, a {@code when} over an enum's
 * constants, an annotation's missing argument, and what a package's or an annotation's own
 * annotations say of code that never names them. So a kept state holds only while the
 * declarations of these stay as they were: every class not written by kotlinc, and of kotlinc's own
 * the interfaces and the annotations, whose uses it misses the same way. A method's body is no
 * declaration, nor is a class in one. The rest of kotlinc's own classes it follows itself.
 */
final class KotlinReads {

    private static final String METADATA = "Lkotlin/Metadata;";

    private KotlinReads() {}

    /**
     * The declarations on {@code classpath}: of each directory those of its classes, of each jar
     * its path, size and time, since another jar is another library.
     */
    static String classpath(List<Path> classpath) throws IOException {
        List<String> lines = new ArrayList<>();
        for (Path entry : classpath) {
            if (Files.isDirectory(entry)) {
                lines.add(entry.toAbsolutePath().toString());
                read(entry, false).forEach((name, api) -> lines.add(name + " " + api));
            } else {
                BasicFileAttributes attrs = Files.readAttributes(entry, BasicFileAttributes.class);
                lines.add(entry.toAbsolutePath() + " " + attrs.size() + " " + attrs.lastModifiedTime());
            }
        }
        return String.join("\n", lines);
    }

    /** The interfaces and annotations a compile left in {@code classes}, each with its declarations' digest. */
    static Map<String, String> own(Path classes) throws IOException {
        return Files.isDirectory(classes) ? read(classes, true) : Map.of();
    }

    /** Whether one of {@code before} is gone or another in {@code after}; a new one has no uses that were compiled. */
    static boolean moved(Map<String, String> before, Map<String, String> after) {
        return before.entrySet().stream().anyMatch(e -> !e.getValue().equals(after.get(e.getKey())));
    }

    private static Map<String, String> read(Path tree, boolean interfaces) throws IOException {
        Map<String, String> out = new TreeMap<>();
        PathUtil.forEachRegularFile(tree, (file, attrs) -> {
            if (!file.toString().endsWith(".class")) return;
            byte[] bytes = Files.readAllBytes(file);
            if (counts(bytes, interfaces)) {
                out.put(PathUtil.slashedUnder(tree, file), ClassAbi.of(bytes).apiHex());
            }
        });
        return out;
    }

    private static boolean counts(byte[] bytes, boolean interfaces) {
        Kind kind = new Kind();
        try {
            new ClassReader(bytes)
                    .accept(kind, ClassReader.SKIP_CODE | ClassReader.SKIP_DEBUG | ClassReader.SKIP_FRAMES);
        } catch (IllegalArgumentException | IndexOutOfBoundsException unreadable) {
            return true; // ClassAbi takes it whole
        }
        if (kind.inBody) return false;
        return kind.isInterface || !(kind.kotlin || interfaces);
    }

    private static final class Kind extends ClassVisitor {
        private boolean kotlin;
        private boolean isInterface;
        /** A class of a method's body, or one a compiler made for it. */
        private boolean inBody;

        Kind() {
            super(Opcodes.ASM9);
        }

        @Override
        public void visit(
                int version, int access, String name, String signature, String superName, String[] interfaces) {
            isInterface = (access & Opcodes.ACC_INTERFACE) != 0;
            // package-info is a synthetic interface.
            inBody = (access & Opcodes.ACC_SYNTHETIC) != 0 && !isInterface;
        }

        @Override
        public void visitOuterClass(String owner, String name, String descriptor) {
            inBody = true;
        }

        @Override
        public @Nullable AnnotationVisitor visitAnnotation(String descriptor, boolean visible) {
            kotlin |= METADATA.equals(descriptor);
            return null;
        }
    }
}
