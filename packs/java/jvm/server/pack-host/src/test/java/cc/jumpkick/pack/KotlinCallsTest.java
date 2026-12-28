// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.jsonl.MiniJson;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.objectweb.asm.ClassWriter;
import org.objectweb.asm.Label;
import org.objectweb.asm.MethodVisitor;
import org.objectweb.asm.Opcodes;

/**
 * What {@link LangFacts} says of Kotlin's shapes kotlinc hides (written here with ASM as kotlinc
 * writes them): an inline function's call and a constant's read leave no reference, so their
 * declarations are partial and the call is a name for the linker; an operator and a delegate are
 * leads on their line; a call that omits a default argument, and an extension's, are calls of the
 * declared function.
 */
class KotlinCallsTest {

    private static final String SOURCE = String.join(
            "\n",
            "package p",
            "const val LIMIT = 3",
            "inline fun twice(f: () -> Unit) { f(); f() }",
            "class Grid(val side: Int = 1) {",
            "  operator fun get(i: Int): Int = i",
            "}",
            "fun pad(s: String, n: Int = 2): String = s",
            "fun String.shout(): String = this",
            "fun use(g: Grid): Int {",
            "  twice { g.hashCode() }",
            "  pad(\"a\")",
            "  \"b\".shout()",
            "  Grid()",
            "  return g[1]",
            "}",
            "");

    /** A class's own {@code toString} overrides {@code Object}'s, which a string template calls. */
    @Test
    void aMethodOfObjectIsOverridden(@TempDir Path dir) throws Exception {
        ClassWriter cw = new ClassWriter(ClassWriter.COMPUTE_MAXS);
        cw.visit(Opcodes.V17, Opcodes.ACC_PUBLIC | Opcodes.ACC_FINAL, "p/Tag", null, "java/lang/Object", null);
        cw.visitSource("Tag.kt", null);
        MethodVisitor m = cw.visitMethod(Opcodes.ACC_PUBLIC, "toString", "()Ljava/lang/String;", null, null);
        m.visitCode();
        Label at = new Label();
        m.visitLabel(at);
        m.visitLineNumber(3, at);
        m.visitLdcInsn("t");
        m.visitInsn(Opcodes.ARETURN);
        m.visitMaxs(0, 0);
        m.visitEnd();
        cw.visitEnd();
        Path classes = dir.resolve("classes/p");
        Files.createDirectories(classes);
        Files.write(classes.resolve("Tag.class"), cw.toByteArray());
        Path src = dir.resolve("src/p/Tag.kt");
        Files.createDirectories(src.getParent());
        Files.writeString(src, "package p\nclass Tag {\n  override fun toString() = \"t\"\n}\n");
        List<Path> own = List.of(dir.resolve("classes"));
        try (LangClasses cls = new LangClasses(own, own, List.of())) {
            assertThat(LangFacts.facts(dir, List.of(src), own, cls).get("src/p/Tag.kt"))
                    .contains("java/lang/Object#toString().")
                    .contains("\"rel\":\"overrides\"");
        }
    }

    @Test
    void whatKotlincHidesIsSaid(@TempDir Path dir) throws Exception {
        Path classes = dir.resolve("classes/p");
        Files.createDirectories(classes);
        Files.write(classes.resolve("Grid.class"), grid());
        Files.write(classes.resolve("ShapesKt.class"), facade());
        Path src = dir.resolve("src/p/Shapes.kt");
        Files.createDirectories(src.getParent());
        Files.writeString(src, SOURCE);
        Object frag;
        List<Path> own = List.of(dir.resolve("classes"));
        try (LangClasses cls = new LangClasses(own, own, List.of())) {
            frag = MiniJson.parse(LangFacts.facts(dir, List.of(src), own, cls).get("src/p/Shapes.kt"));
        }
        List<String> partial = new ArrayList<>();
        List<String> whole = new ArrayList<>();
        for (Object d : MiniJson.list(frag, "decls")) {
            (Boolean.TRUE.equals(MiniJson.get(d, "partial")) ? partial : whole).add(MiniJson.str(d, "name"));
        }
        assertThat(partial).containsExactlyInAnyOrder("LIMIT", "twice");
        assertThat(whole).contains("Grid", "get", "pad", "shout", "use");

        List<?> symbols = MiniJson.list(frag, "symbols");
        List<String> calls = new ArrayList<>();
        for (Object r : MiniJson.list(frag, "refs")) {
            if (!"call".equals(MiniJson.str(r, "rel"))) continue;
            String to = String.valueOf(symbols.get(((Number) MiniJson.get(r, "to")).intValue()));
            String grade = MiniJson.str(r, "grade");
            calls.add(MiniJson.list(r, "span").get(0) + " " + to.substring(to.indexOf('/') + 1) + " "
                    + (grade == null ? "bound" : grade + " " + MiniJson.str(r, "ctx")));
        }
        assertThat(calls)
                .contains(
                        "11 ShapesKt#pad(`String,int`). bound",
                        "12 ShapesKt#shout(String). bound",
                        "13 Grid#`<init>`(int). bound",
                        "14 Grid#get(int). inferred a Kotlin convention");
        List<String> mentions = new ArrayList<>();
        for (Object m : MiniJson.list(frag, "mentions")) {
            mentions.add(
                    MiniJson.list(m, "span").get(0) + " " + MiniJson.str(m, "text") + " " + MiniJson.str(m, "ctx"));
        }
        assertThat(mentions).containsExactly("10 twice a Kotlin inline function");
    }

    private static byte[] grid() {
        ClassWriter cw = new ClassWriter(ClassWriter.COMPUTE_FRAMES | ClassWriter.COMPUTE_MAXS);
        cw.visit(Opcodes.V17, Opcodes.ACC_PUBLIC | Opcodes.ACC_FINAL, "p/Grid", null, "java/lang/Object", null);
        cw.visitSource("Shapes.kt", null);
        metadata(cw, 1);
        MethodVisitor mv = cw.visitMethod(Opcodes.ACC_PUBLIC, "get", "(I)I", null, null);
        mv.visitCode();
        line(mv, 5);
        mv.visitVarInsn(Opcodes.ILOAD, 1);
        mv.visitInsn(Opcodes.IRETURN);
        end(mv);
        for (String d : List.of("(I)V", MARKED)) {
            mv = cw.visitMethod(d.equals(MARKED) ? Opcodes.ACC_SYNTHETIC : Opcodes.ACC_PUBLIC, "<init>", d, null, null);
            mv.visitCode();
            line(mv, 4);
            mv.visitVarInsn(Opcodes.ALOAD, 0);
            mv.visitMethodInsn(Opcodes.INVOKESPECIAL, "java/lang/Object", "<init>", "()V", false);
            mv.visitInsn(Opcodes.RETURN);
            end(mv);
        }
        cw.visitEnd();
        return cw.toByteArray();
    }

    /** What a call of {@code Grid()} goes to: its parameter, a mask and a marker. */
    private static final String MARKED = "(IILkotlin/jvm/internal/DefaultConstructorMarker;)V";

    /** The file's facade, its functions and constant, as kotlinc compiles {@link #SOURCE}. */
    private static byte[] facade() {
        ClassWriter cw = new ClassWriter(ClassWriter.COMPUTE_FRAMES | ClassWriter.COMPUTE_MAXS);
        cw.visit(Opcodes.V17, Opcodes.ACC_PUBLIC | Opcodes.ACC_FINAL, "p/ShapesKt", null, "java/lang/Object", null);
        cw.visitSource("Shapes.kt", null);
        metadata(cw, 2);
        int fn = Opcodes.ACC_PUBLIC | Opcodes.ACC_STATIC | Opcodes.ACC_FINAL;
        cw.visitField(fn, "LIMIT", "I", null, 3).visitEnd();
        MethodVisitor mv = cw.visitMethod(fn, "twice", "(Lkotlin/jvm/functions/Function0;)V", null, null);
        mv.visitCode();
        line(mv, 3);
        marker(mv, 1);
        mv.visitInsn(Opcodes.RETURN);
        end(mv);
        String string = "Ljava/lang/String;";
        mv = cw.visitMethod(fn, "pad", "(" + string + "I)" + string, null, null);
        identity(mv, 7);
        mv = cw.visitMethod(
                Opcodes.ACC_PUBLIC | Opcodes.ACC_STATIC | Opcodes.ACC_SYNTHETIC,
                "pad$default",
                "(" + string + "IILjava/lang/Object;)" + string,
                null,
                null);
        identity(mv, 7);
        mv = cw.visitMethod(fn, "shout", "(" + string + ")" + string, null, null);
        identity(mv, 8);
        mv = cw.visitMethod(fn, "use", "(Lp/Grid;)I", null, null);
        mv.visitCode();
        line(mv, 10);
        marker(mv, 1);
        line(mv, 11);
        mv.visitLdcInsn("a");
        mv.visitInsn(Opcodes.ICONST_0);
        mv.visitInsn(Opcodes.ICONST_2);
        mv.visitInsn(Opcodes.ACONST_NULL);
        mv.visitMethodInsn(
                Opcodes.INVOKESTATIC,
                "p/ShapesKt",
                "pad$default",
                "(" + string + "IILjava/lang/Object;)" + string,
                false);
        mv.visitInsn(Opcodes.POP);
        line(mv, 12);
        mv.visitLdcInsn("b");
        mv.visitMethodInsn(Opcodes.INVOKESTATIC, "p/ShapesKt", "shout", "(" + string + ")" + string, false);
        mv.visitInsn(Opcodes.POP);
        line(mv, 13);
        mv.visitTypeInsn(Opcodes.NEW, "p/Grid");
        mv.visitInsn(Opcodes.DUP);
        mv.visitInsn(Opcodes.ICONST_0);
        mv.visitInsn(Opcodes.ICONST_1);
        mv.visitInsn(Opcodes.ACONST_NULL);
        mv.visitMethodInsn(Opcodes.INVOKESPECIAL, "p/Grid", "<init>", MARKED, false);
        mv.visitInsn(Opcodes.POP);
        line(mv, 14);
        mv.visitVarInsn(Opcodes.ALOAD, 0);
        mv.visitInsn(Opcodes.ICONST_1);
        mv.visitMethodInsn(Opcodes.INVOKEVIRTUAL, "p/Grid", "get", "(I)I", false);
        mv.visitInsn(Opcodes.IRETURN);
        end(mv);
        cw.visitEnd();
        return cw.toByteArray();
    }

    private static void identity(MethodVisitor mv, int line) {
        mv.visitCode();
        line(mv, line);
        mv.visitVarInsn(Opcodes.ALOAD, 0);
        mv.visitInsn(Opcodes.ARETURN);
        end(mv);
    }

    /** The variable kotlinc keeps beside {@code twice}'s body, there and where it is copied. */
    private static void marker(MethodVisitor mv, int slot) {
        Label start = new Label();
        Label stop = new Label();
        mv.visitInsn(Opcodes.ICONST_0);
        mv.visitVarInsn(Opcodes.ISTORE, slot);
        mv.visitLabel(start);
        mv.visitInsn(Opcodes.NOP);
        mv.visitLabel(stop);
        mv.visitLocalVariable("$i$f$twice", "I", null, start, stop, slot);
    }

    private static void metadata(ClassWriter cw, int kind) {
        var av = cw.visitAnnotation("Lkotlin/Metadata;", true);
        av.visit("k", kind);
        av.visitEnd();
    }

    private static void line(MethodVisitor mv, int n) {
        Label l = new Label();
        mv.visitLabel(l);
        mv.visitLineNumber(n, l);
    }

    private static void end(MethodVisitor mv) {
        mv.visitMaxs(0, 0);
        mv.visitEnd();
    }
}
