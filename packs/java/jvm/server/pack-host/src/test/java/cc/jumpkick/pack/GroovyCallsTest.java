// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.jsonl.MiniJson;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.objectweb.asm.ClassWriter;
import org.objectweb.asm.Handle;
import org.objectweb.asm.Label;
import org.objectweb.asm.MethodVisitor;
import org.objectweb.asm.Opcodes;
import org.objectweb.asm.Type;

/**
 * Dynamic Groovy calls in the shapes the scoreboard's projects compile to (written here with ASM
 * as Groovy 4 writes them): assertj's {@code def actual = '''…'''; assertThat(actual)} on a static
 * import of a method of many overloads, and spock-example's {@code def pub = new Publisher()}
 * field called as {@code pub.send("event")}. A string local assigned once is decided by what the
 * code shows and bound; so is a {@code final} field written once from a constructor call. A field
 * that is not {@code final} is a lead only, graded inferred under the context answers name ({@code
 * dynamic Groovy}): another member's compile may write it through its setter or by name, and this
 * compile never sees that. A call on a parameter stays a dynamic name.
 */
class GroovyCallsTest {

    private static final Handle INDY = new Handle(
            Opcodes.H_INVOKESTATIC,
            "org/codehaus/groovy/vmplugin/v8/IndyInterface",
            "bootstrap",
            "(Ljava/lang/invoke/MethodHandles$Lookup;Ljava/lang/String;Ljava/lang/invoke/MethodType;Ljava/lang/String;I)Ljava/lang/invoke/CallSite;",
            false);

    private static final String SOURCE = String.join(
            "\n",
            "package p",
            "class Spec {",
            "  def pub = new Publisher()",
            "  void t() {",
            "    def actual = 'x'",
            "    check(actual)",
            "    pub.send(\"e\")",
            "    check(actual, 3)",
            "    fixed.send(\"f\")",
            "  }",
            "  def u(v) { v.send(\"z\") }",
            "  final fixed = new Publisher()",
            "}",
            "");

    /** What a second member's code does to a {@code Spec} it was handed: its setter, then a write by name. */
    private static final String WRITER = String.join(
            "\n",
            "package q",
            "class Writer {",
            "  void w(p.Spec s) {",
            "    s.setPub(new p.Other())",
            "    s.pub = new p.Other()",
            "  }",
            "}",
            "");

    @Test
    void callsTheCodeTypesAreBoundTheRestNamedDynamic(@TempDir Path dir) throws Exception {
        Path classes = dir.resolve("classes");
        write(classes, "p/Checks", checks());
        write(classes, "p/Publisher", publisher("p/Publisher", "java/lang/Object"));
        write(classes, "p/Spec", spec());
        List<String> calls = calls(dir, "src/p/Spec.groovy", SOURCE, classes, List.of());
        assertThat(calls)
                .contains("6 java . . . p/Checks#check(String). bound")
                .noneMatch(c -> c.startsWith("6 ") && !c.endsWith("bound"))
                // check(actual, 3): two overloads take two arguments, the int boxed fits only one.
                .contains("8 java . . . p/Checks#check(`String,Integer`). inferred dynamic Groovy")
                .noneMatch(c -> c.startsWith("8 ") && c.contains("List"))
                // A final field written once from new Publisher(): nothing outside its class writes it.
                .contains("9 java . . . p/Publisher#send(Object). bound")
                // A property written once here: a lead, since its setter is public and dynamic
                // Groovy writes it by name from any compile.
                .contains("7 java . . . p/Publisher#send(Object). inferred dynamic Groovy")
                .noneMatch(c -> c.startsWith("7 ") && c.endsWith("bound"));
        assertThat(mentions).contains("send 11 dynamic Groovy");
    }

    /**
     * A second member, compiled apart with the first on its classpath, writes {@code pub} through
     * the generated setter and by a dynamic property write, assigning a {@code Publisher} subclass
     * whose {@code send} overrides. The first member's compile cannot see either write, so its
     * facts may not call {@code pub.send} bound to {@code Publisher#send}: at run time it reaches
     * {@code Other#send}. The final field's call stays bound: no compile can write it.
     */
    @Test
    void aFieldAnotherMembersCompileWritesIsNeverBound(@TempDir Path dir) throws Exception {
        Path a = dir.resolve("a/classes");
        write(a, "p/Checks", checks());
        write(a, "p/Publisher", publisher("p/Publisher", "java/lang/Object"));
        write(a, "p/Other", publisher("p/Other", "p/Publisher"));
        write(a, "p/Spec", spec());
        Path b = dir.resolve("b/classes");
        write(b, "q/Writer", writer());
        List<String> first = calls(dir.resolve("a"), "src/p/Spec.groovy", SOURCE, a, List.of());
        assertThat(first)
                .contains("7 java . . . p/Publisher#send(Object). inferred dynamic Groovy")
                .noneMatch(c -> c.startsWith("7 ") && c.endsWith("bound"))
                .contains("9 java . . . p/Publisher#send(Object). bound");
        // The second member's compile: its writes are a setter call and a dynamic property write.
        List<String> second = calls(dir.resolve("b"), "src/q/Writer.groovy", WRITER, b, List.of(a));
        assertThat(second)
                .contains(
                        "4 java . . . p/Spec#setPub(Object). inferred dynamic Groovy",
                        "5 java . . . p/Spec#setPub(Object). inferred dynamic Groovy");
        // Were the writes in the first member's own compile, the field is not even a lead.
        Path both = dir.resolve("both/classes");
        for (String n : List.of("p/Checks", "p/Publisher", "p/Other", "p/Spec")) {
            write(both, n, Files.readAllBytes(a.resolve(n + ".class")));
        }
        write(both, "q/Writer", writer());
        List<String> together = calls(dir.resolve("both"), "src/p/Spec.groovy", SOURCE, both, List.of());
        assertThat(together).noneMatch(c -> c.startsWith("7 "));
        assertThat(mentions).contains("send 7 dynamic Groovy");
    }

    /** The name mentions of the last {@link #calls}: text, line, context. */
    private List<String> mentions = List.of();

    /** The call refs of {@code rel}'s facts: line, target, grade and context ("bound" when none). */
    private List<String> calls(Path member, String rel, String source, Path classes, List<Path> lookup)
            throws Exception {
        Path src = member.resolve(rel);
        Files.createDirectories(src.getParent());
        Files.writeString(src, source);
        List<Path> look = new ArrayList<>(List.of(classes));
        look.addAll(lookup);
        Map<String, String> facts;
        try (LangClasses cls = new LangClasses(List.of(classes), look, List.of())) {
            facts = LangFacts.facts(member, List.of(src), List.of(classes), cls);
        }
        Object frag = MiniJson.parse(facts.get(rel));
        List<?> symbols = MiniJson.list(frag, "symbols");
        List<String> calls = new ArrayList<>();
        for (Object r : MiniJson.list(frag, "refs")) {
            if (!"call".equals(MiniJson.str(r, "rel"))) continue;
            int line = ((Number) MiniJson.list(r, "span").get(0)).intValue();
            String grade = MiniJson.str(r, "grade");
            calls.add(line + " " + symbols.get(((Number) MiniJson.get(r, "to")).intValue()) + " "
                    + (grade == null ? "bound" : grade + " " + MiniJson.str(r, "ctx")));
        }
        List<String> dynamic = new ArrayList<>();
        for (Object m : MiniJson.list(frag, "mentions")) {
            dynamic.add(MiniJson.str(m, "text") + " " + MiniJson.list(m, "span").get(0) + " " + MiniJson.str(m, "ctx"));
        }
        mentions = dynamic;
        return calls;
    }

    private static void write(Path dir, String name, byte[] bytes) throws Exception {
        Path f = dir.resolve(name + ".class");
        Files.createDirectories(f.getParent());
        Files.write(f, bytes);
    }

    /** {@code Checks}: static check overloads of one and two parameters, as assertThat's. */
    private static byte[] checks() {
        ClassWriter cw = new ClassWriter(ClassWriter.COMPUTE_FRAMES | ClassWriter.COMPUTE_MAXS);
        cw.visit(Opcodes.V17, Opcodes.ACC_PUBLIC, "p/Checks", null, "java/lang/Object", null);
        cw.visitSource("Checks.java", null);
        for (String d : List.of(
                "(Ljava/lang/String;)Ljava/lang/Object;",
                "(Ljava/lang/Object;)Ljava/lang/Object;",
                "(Ljava/lang/CharSequence;)Ljava/lang/Object;",
                "(Ljava/lang/Integer;)Ljava/lang/Object;",
                "(Ljava/lang/String;Ljava/lang/Integer;)Ljava/lang/Object;",
                "(Ljava/util/List;Ljava/lang/Class;)Ljava/lang/Object;")) {
            MethodVisitor mv = cw.visitMethod(Opcodes.ACC_PUBLIC | Opcodes.ACC_STATIC, "check", d, null, null);
            mv.visitCode();
            mv.visitInsn(Opcodes.ACONST_NULL);
            mv.visitInsn(Opcodes.ARETURN);
            mv.visitMaxs(0, 0);
            mv.visitEnd();
        }
        cw.visitEnd();
        return cw.toByteArray();
    }

    /** {@code name} extending {@code sup}, with its own {@code send(Object)}. */
    private static byte[] publisher(String name, String sup) {
        ClassWriter cw = new ClassWriter(ClassWriter.COMPUTE_FRAMES | ClassWriter.COMPUTE_MAXS);
        cw.visit(Opcodes.V17, Opcodes.ACC_PUBLIC, name, null, sup, null);
        cw.visitSource(name.substring(name.lastIndexOf('/') + 1) + ".java", null);
        ctor(cw, sup);
        MethodVisitor mv =
                cw.visitMethod(Opcodes.ACC_PUBLIC, "send", "(Ljava/lang/Object;)Ljava/lang/Object;", null, null);
        mv.visitCode();
        mv.visitInsn(Opcodes.ACONST_NULL);
        mv.visitInsn(Opcodes.ARETURN);
        mv.visitMaxs(0, 0);
        mv.visitEnd();
        cw.visitEnd();
        return cw.toByteArray();
    }

    /** {@code q.Writer}, as Groovy 6 compiles {@link #WRITER}: a setter call and a dynamic property write. */
    private static byte[] writer() {
        ClassWriter cw = new ClassWriter(ClassWriter.COMPUTE_FRAMES | ClassWriter.COMPUTE_MAXS);
        cw.visit(Opcodes.V17, Opcodes.ACC_PUBLIC, "q/Writer", null, "java/lang/Object", null);
        cw.visitSource("Writer.groovy", null);
        ctor(cw, "java/lang/Object");
        MethodVisitor mv = cw.visitMethod(Opcodes.ACC_PUBLIC, "w", "(Lp/Spec;)V", null, null);
        mv.visitCode();
        line(mv, 4);
        mv.visitVarInsn(Opcodes.ALOAD, 1);
        mv.visitLdcInsn(Type.getObjectType("p/Other"));
        mv.visitInvokeDynamicInsn("init", "(Ljava/lang/Class;)Ljava/lang/Object;", INDY, "<init>", 0);
        mv.visitInvokeDynamicInsn("invoke", "(Lp/Spec;Ljava/lang/Object;)Ljava/lang/Object;", INDY, "setPub", 0);
        mv.visitInsn(Opcodes.POP);
        line(mv, 5);
        mv.visitLdcInsn(Type.getObjectType("p/Other"));
        mv.visitInvokeDynamicInsn("init", "(Ljava/lang/Class;)Ljava/lang/Object;", INDY, "<init>", 0);
        mv.visitVarInsn(Opcodes.ALOAD, 1);
        mv.visitInsn(Opcodes.SWAP);
        mv.visitInvokeDynamicInsn("setProperty", "(Lp/Spec;Ljava/lang/Object;)V", INDY, "pub", 0);
        mv.visitInsn(Opcodes.RETURN);
        mv.visitMaxs(0, 0);
        mv.visitEnd();
        cw.visitEnd();
        return cw.toByteArray();
    }

    private static void ctor(ClassWriter cw, String sup) {
        MethodVisitor mv = cw.visitMethod(Opcodes.ACC_PUBLIC, "<init>", "()V", null, null);
        mv.visitCode();
        mv.visitVarInsn(Opcodes.ALOAD, 0);
        mv.visitMethodInsn(Opcodes.INVOKESPECIAL, sup, "<init>", "()V", false);
        mv.visitInsn(Opcodes.RETURN);
        mv.visitMaxs(0, 0);
        mv.visitEnd();
    }

    private static void line(MethodVisitor mv, int n) {
        Label l = new Label();
        mv.visitLabel(l);
        mv.visitLineNumber(n, l);
    }

    /** {@code Spec}, as Groovy 4 compiles {@link #SOURCE} (indy call sites, a property's setter). */
    private static byte[] spec() {
        ClassWriter cw = new ClassWriter(ClassWriter.COMPUTE_FRAMES | ClassWriter.COMPUTE_MAXS);
        cw.visit(Opcodes.V17, Opcodes.ACC_PUBLIC, "p/Spec", null, "java/lang/Object", null);
        cw.visitSource("Spec.groovy", null);
        cw.visitField(Opcodes.ACC_PRIVATE, "pub", "Ljava/lang/Object;", null, null)
                .visitEnd();
        cw.visitField(Opcodes.ACC_PRIVATE | Opcodes.ACC_FINAL, "fixed", "Ljava/lang/Object;", null, null)
                .visitEnd();
        // <init>: pub = new Publisher(), through a local and a swap, as Groovy writes it.
        MethodVisitor mv = cw.visitMethod(Opcodes.ACC_PUBLIC, "<init>", "()V", null, null);
        mv.visitCode();
        line(mv, 3);
        mv.visitVarInsn(Opcodes.ALOAD, 0);
        mv.visitMethodInsn(Opcodes.INVOKESPECIAL, "java/lang/Object", "<init>", "()V", false);
        mv.visitLdcInsn(Type.getObjectType("p/Publisher"));
        mv.visitInvokeDynamicInsn("init", "(Ljava/lang/Class;)Ljava/lang/Object;", INDY, "<init>", 0);
        mv.visitVarInsn(Opcodes.ASTORE, 1);
        mv.visitVarInsn(Opcodes.ALOAD, 1);
        mv.visitVarInsn(Opcodes.ALOAD, 0);
        mv.visitInsn(Opcodes.SWAP);
        mv.visitFieldInsn(Opcodes.PUTFIELD, "p/Spec", "pub", "Ljava/lang/Object;");
        line(mv, 12);
        mv.visitLdcInsn(Type.getObjectType("p/Publisher"));
        mv.visitInvokeDynamicInsn("init", "(Ljava/lang/Class;)Ljava/lang/Object;", INDY, "<init>", 0);
        mv.visitVarInsn(Opcodes.ASTORE, 2);
        mv.visitVarInsn(Opcodes.ALOAD, 2);
        mv.visitVarInsn(Opcodes.ALOAD, 0);
        mv.visitInsn(Opcodes.SWAP);
        mv.visitFieldInsn(Opcodes.PUTFIELD, "p/Spec", "fixed", "Ljava/lang/Object;");
        mv.visitInsn(Opcodes.RETURN);
        mv.visitMaxs(0, 0);
        mv.visitEnd();
        // The property's setter: it writes the field only when something calls it.
        mv = cw.visitMethod(Opcodes.ACC_PUBLIC, "setPub", "(Ljava/lang/Object;)V", null, null);
        mv.visitCode();
        mv.visitVarInsn(Opcodes.ALOAD, 0);
        mv.visitVarInsn(Opcodes.ALOAD, 1);
        mv.visitFieldInsn(Opcodes.PUTFIELD, "p/Spec", "pub", "Ljava/lang/Object;");
        mv.visitInsn(Opcodes.RETURN);
        mv.visitMaxs(0, 0);
        mv.visitEnd();
        mv = cw.visitMethod(Opcodes.ACC_PUBLIC, "t", "()V", null, null);
        mv.visitCode();
        line(mv, 5);
        mv.visitLdcInsn("x");
        mv.visitVarInsn(Opcodes.ASTORE, 1);
        line(mv, 6);
        mv.visitLdcInsn(Type.getObjectType("p/Checks"));
        mv.visitVarInsn(Opcodes.ALOAD, 1);
        mv.visitInvokeDynamicInsn(
                "invoke", "(Ljava/lang/Class;Ljava/lang/Object;)Ljava/lang/Object;", INDY, "check", 0);
        mv.visitInsn(Opcodes.POP);
        line(mv, 7);
        mv.visitVarInsn(Opcodes.ALOAD, 0);
        mv.visitFieldInsn(Opcodes.GETFIELD, "p/Spec", "pub", "Ljava/lang/Object;");
        mv.visitLdcInsn("e");
        mv.visitInvokeDynamicInsn(
                "invoke", "(Ljava/lang/Object;Ljava/lang/String;)Ljava/lang/Object;", INDY, "send", 0);
        mv.visitInsn(Opcodes.POP);
        line(mv, 8);
        mv.visitLdcInsn(Type.getObjectType("p/Checks"));
        mv.visitVarInsn(Opcodes.ALOAD, 1);
        mv.visitInsn(Opcodes.ICONST_3);
        mv.visitInvokeDynamicInsn(
                "invoke", "(Ljava/lang/Class;Ljava/lang/Object;I)Ljava/lang/Object;", INDY, "check", 0);
        mv.visitInsn(Opcodes.POP);
        line(mv, 9);
        mv.visitVarInsn(Opcodes.ALOAD, 0);
        mv.visitFieldInsn(Opcodes.GETFIELD, "p/Spec", "fixed", "Ljava/lang/Object;");
        mv.visitLdcInsn("f");
        mv.visitInvokeDynamicInsn(
                "invoke", "(Ljava/lang/Object;Ljava/lang/String;)Ljava/lang/Object;", INDY, "send", 0);
        mv.visitInsn(Opcodes.POP);
        mv.visitInsn(Opcodes.RETURN);
        mv.visitMaxs(0, 0);
        mv.visitEnd();
        // u(v): a call on a parameter, whatever the caller passed: dynamic.
        mv = cw.visitMethod(Opcodes.ACC_PUBLIC, "u", "(Ljava/lang/Object;)Ljava/lang/Object;", null, null);
        mv.visitCode();
        line(mv, 11);
        mv.visitVarInsn(Opcodes.ALOAD, 1);
        mv.visitLdcInsn("z");
        mv.visitInvokeDynamicInsn(
                "invoke", "(Ljava/lang/Object;Ljava/lang/String;)Ljava/lang/Object;", INDY, "send", 0);
        mv.visitInsn(Opcodes.ARETURN);
        mv.visitMaxs(0, 0);
        mv.visitEnd();
        cw.visitEnd();
        return cw.toByteArray();
    }
}
