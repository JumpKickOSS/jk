// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;
import org.objectweb.asm.ClassWriter;
import org.objectweb.asm.Opcodes;

/** Which changes of a class on the class path start a Kotlin state over. */
class KotlinReadsTest {

    @ParameterizedTest
    @CsvSource({
        "java class, 0, false, true",
        "kotlin class, 0, true, false",
        "kotlin interface, 1536, true, true",
        "kotlin annotation, 9728, true, true",
        "package-info, 5632, false, true",
        "switch map, 4096, false, false",
    })
    void aDeclarationCounts(String what, int access, boolean kotlin, boolean counts, @TempDir Path dir)
            throws Exception {
        write(dir, access, kotlin, false, "()I", 1);
        String before = KotlinReads.classpath(List.of(dir));
        write(dir, access, kotlin, false, "()J", 1);
        assertThat(!KotlinReads.classpath(List.of(dir)).equals(before)).as(what).isEqualTo(counts);
    }

    @Test
    void aBodyAndAClassInOneDoNot(@TempDir Path dir) throws Exception {
        write(dir, 0, false, false, "()I", 1);
        String before = KotlinReads.classpath(List.of(dir));
        write(dir, 0, false, false, "()I", 2);
        assertThat(KotlinReads.classpath(List.of(dir))).isEqualTo(before);
        Path sub = Files.createDirectories(dir.resolve("sub"));
        write(sub, 0, false, true, "()I", 1);
        assertThat(KotlinReads.classpath(List.of(dir))).isEqualTo(before);
    }

    @Test
    void anotherJarCounts(@TempDir Path dir) throws Exception {
        Path jar = Files.writeString(dir.resolve("a.jar"), "a");
        String before = KotlinReads.classpath(List.of(jar));
        assertThat(KotlinReads.classpath(List.of(jar))).isEqualTo(before);
        Files.writeString(jar, "ab");
        assertThat(KotlinReads.classpath(List.of(jar))).isNotEqualTo(before);
    }

    @Test
    void aNewInterfaceOfTheModuleHasNoUsesYet() {
        assertThat(KotlinReads.moved(Map.of("F", "1"), Map.of("F", "1", "G", "1")))
                .isFalse();
        assertThat(KotlinReads.moved(Map.of("F", "1"), Map.of("F", "2"))).isTrue();
        assertThat(KotlinReads.moved(Map.of("F", "1"), Map.of())).isTrue();
    }

    @Test
    void aWorkerEndsAtHalfItsMetaspace() {
        assertThat(LangCompilers.spent(511, 1024)).isFalse();
        assertThat(LangCompilers.spent(512, 1024)).isTrue();
        assertThat(LangCompilers.spent(512, -1)).isFalse();
    }

    private static void write(Path dir, int access, boolean kotlin, boolean inBody, String descriptor, int value)
            throws Exception {
        ClassWriter w = new ClassWriter(0);
        w.visit(Opcodes.V17, Opcodes.ACC_PUBLIC | access, "A", null, "java/lang/Object", null);
        if (inBody) w.visitOuterClass("B", "m", "()V");
        if (kotlin) w.visitAnnotation("Lkotlin/Metadata;", true).visitEnd();
        boolean isInterface = (access & Opcodes.ACC_INTERFACE) != 0;
        var m = w.visitMethod(
                Opcodes.ACC_PUBLIC | (isInterface ? Opcodes.ACC_ABSTRACT : Opcodes.ACC_STATIC),
                "m",
                descriptor,
                null,
                null);
        if (!isInterface) {
            boolean wide = descriptor.endsWith("J");
            m.visitCode();
            m.visitLdcInsn(wide ? (Object) (long) value : (Object) value);
            m.visitInsn(wide ? Opcodes.LRETURN : Opcodes.IRETURN);
            m.visitMaxs(2, 0);
        }
        m.visitEnd();
        w.visitEnd();
        Files.write(dir.resolve("A.class"), w.toByteArray());
    }
}
