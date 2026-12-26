// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import static java.util.Map.entry;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HexFormat;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.EnumSource;
import org.objectweb.asm.AnnotationVisitor;
import org.objectweb.asm.ClassWriter;
import org.objectweb.asm.MethodVisitor;
import org.objectweb.asm.Opcodes;

/**
 * Which edits to a sibling's compiled classes move the token its dependents are keyed on: each case
 * is a tree before and after one edit. A body a dependent's compiler copies or runs moves it; any
 * other body does not, or every edit would compile every dependent.
 */
class CopiedCodeTest {

    @TempDir
    Path dir;

    /**
     * The {@code d1} of {@code @kotlin.Metadata} as kotlinc 2.4.10 wrote it, a byte to a char, for
     * {@code class Plain { fun a() = 1; val p: Int get() = 2 }}, {@code class WithInline { inline fun
     * x(f: () -> Unit) { f() } }}, {@code class InlineGetter { val q: Int inline get() = 3 }}.
     */
    private static final String PLAIN = "00140a0218020a0210000a0208030a0210080a0208031800320230014207a20604080210034a"
            + "0610041a023005521110061a0230053846a206061a0408071008";

    private static final String INLINE_FUN =
            "00160a0218020a0210000a0208030a0210020a000a0218021800320230014207a206040802"
                    + "10034a1a10041a023005320c10061a081204120230053007488608f801008202070a050899323001";
    private static final String INLINE_GETTER = "00140a0218020a0210000a0208030a0210080a0208021800320230014207a206040802"
            + "1003521210041a02300538c602a206061a0408061007";

    /**
     * And for files: {@code inline fun twice(f: () -> Int)} beside a plain function; a property with an
     * inline setter; and suspend, private, operator and tailrec functions with a computed property,
     * none of them inline.
     */
    private static final String FILE_INLINE_FUN = "000e0a000a0210080a000a0218020a001a1a10001a023001320c10021a0812041202"
            + "30013003488608f801001a0610041a0230018202070a050899323001";

    private static final String FILE_INLINE_SETTER =
            "000a0a000a0210080a0208081a0610001a023001221110021a0230013846a20606"
                    + "1a0408031004222510061a023001320610051a023001384640c60258860ea2060c1a0408071004220408081009";
    private static final String FILE_PLAIN = "00120a000a0210080a0208040a02100e0a0208061a0e10001a023001488640a206021002"
            + "1a1210031a0230013208080210041a02300148021a1510051a0230062a023006320610071a0230014880021a1110081a02300132"
            + "0610091a0230014886102211100a1a0230013846a206061a04080b100c";

    private static final int CLASS = 1;
    private static final int FILE = 2;
    private static final int SYNTHETIC = 3;

    enum Edit {
        JAVA_BODY(false, tree("k/C.class", java(1)), tree("k/C.class", java(2))),
        KOTLIN_BODY(false, tree("k/C.class", kotlin(CLASS, PLAIN, 1)), tree("k/C.class", kotlin(CLASS, PLAIN, 2))),
        KOTLIN_FILE_BODY(
                false,
                tree("k/CKt.class", kotlin(FILE, FILE_PLAIN, 1)),
                tree("k/CKt.class", kotlin(FILE, FILE_PLAIN, 2))),
        KOTLIN_LAMBDA_BODY(
                false,
                tree("k/C.class", kotlin(CLASS, PLAIN, 1), "k/C$a$1.class", kotlin(SYNTHETIC, "", 1)),
                tree("k/C.class", kotlin(CLASS, PLAIN, 1), "k/C$a$1.class", kotlin(SYNTHETIC, "", 2))),
        INLINE_FUNCTION_BODY(
                true, tree("k/C.class", kotlin(CLASS, INLINE_FUN, 1)), tree("k/C.class", kotlin(CLASS, INLINE_FUN, 2))),
        INLINE_GETTER_BODY(
                true,
                tree("k/C.class", kotlin(CLASS, INLINE_GETTER, 1)),
                tree("k/C.class", kotlin(CLASS, INLINE_GETTER, 2))),
        FILE_INLINE_FUNCTION_BODY(
                true,
                tree("k/CKt.class", kotlin(FILE, FILE_INLINE_FUN, 1)),
                tree("k/CKt.class", kotlin(FILE, FILE_INLINE_FUN, 2))),
        FILE_INLINE_SETTER_BODY(
                true,
                tree("k/CKt.class", kotlin(FILE, FILE_INLINE_SETTER, 1)),
                tree("k/CKt.class", kotlin(FILE, FILE_INLINE_SETTER, 2))),
        LAMBDA_OF_AN_INLINE_FUNCTION_BODY(
                true,
                tree("k/C.class", kotlin(CLASS, INLINE_FUN, 1), "k/C$x$1.class", kotlin(SYNTHETIC, "", 1)),
                tree("k/C.class", kotlin(CLASS, INLINE_FUN, 1), "k/C$x$1.class", kotlin(SYNTHETIC, "", 2))),
        /** What only kotlinc's callers see: nullability, a default argument, that a function became inline. */
        KOTLIN_DECLARATIONS(
                true, tree("k/C.class", kotlin(CLASS, PLAIN, 1)), tree("k/C.class", kotlin(CLASS, INLINE_GETTER, 1))),
        /** Read as code that may be inlined, never as code that is not. */
        UNREADABLE_METADATA_BODY(
                true, tree("k/C.class", kotlin(CLASS, "00ff", 1)), tree("k/C.class", kotlin(CLASS, "00ff", 2))),
        SCALA_INLINE_BODY(
                true,
                tree("k/C.class", java(1), "k/C.tasty", bytes("inline def a = 1")),
                tree("k/C.class", java(1), "k/C.tasty", bytes("inline def a = 2"))),
        SCALA_MACRO_BODY(
                true,
                tree("k/C.class", cls(1, "(Lscala/quoted/Quotes;)I", null, 0, "")),
                tree("k/C.class", cls(2, "(Lscala/quoted/Quotes;)I", null, 0, ""))),
        GROOVY_TRANSFORM_BODY(
                true,
                tree("k/C.class", cls(1, "()I", "Lorg/codehaus/groovy/transform/GroovyASTTransformation;", 0, "")),
                tree("k/C.class", cls(2, "()I", "Lorg/codehaus/groovy/transform/GroovyASTTransformation;", 0, ""))),
        PROCESSOR_BODY(
                true,
                tree("k/C.class", java(1), "META-INF/services/javax.annotation.processing.Processor", bytes("k.C")),
                tree("k/C.class", java(2), "META-INF/services/javax.annotation.processing.Processor", bytes("k.C"))),
        OTHER_SERVICE_BODY(
                false,
                tree("k/C.class", java(1), "META-INF/services/java.sql.Driver", bytes("k.C")),
                tree("k/C.class", java(2), "META-INF/services/java.sql.Driver", bytes("k.C")));

        final boolean moves;
        final Map<String, byte[]> before;
        final Map<String, byte[]> after;

        Edit(boolean moves, Map<String, byte[]> before, Map<String, byte[]> after) {
            this.moves = moves;
            this.before = before;
            this.after = after;
        }

        /** Whether the edited code runs in the compile that finds it on its classpath. */
        boolean runs() {
            return this == SCALA_MACRO_BODY || this == GROOVY_TRANSFORM_BODY || this == PROCESSOR_BODY;
        }
    }

    @ParameterizedTest
    @EnumSource
    void an_edit_moves_the_token_when_a_dependent_takes_what_it_edits(Edit edit) throws Exception {
        Path before = written("before", edit.before);
        Path after = written("after", edit.after);
        SessionContext.where(Session.defaults().withCacheDir(dir.resolve("cache")), () -> {
            String was = ClasspathAbi.token(before);
            String is = ClasspathAbi.token(after);
            if (edit.moves) assertThat(is).isNotEqualTo(was);
            else assertThat(is).isEqualTo(was);
            assertThat(ClasspathAbi.runsInCompiles(after)).isEqualTo(edit.runs());
            return null;
        });
        // Asked first, before any token was taken of the tree, and answered from the memo after.
        SessionContext.where(Session.defaults().withCacheDir(dir.resolve("cache2")), () -> {
            assertThat(ClasspathAbi.runsInCompiles(before)).isEqualTo(edit.runs());
            assertThat(ClasspathAbi.runsInCompiles(before)).isEqualTo(edit.runs());
            return null;
        });
    }

    private Path written(String name, Map<String, byte[]> files) throws Exception {
        Path tree = dir.resolve(name);
        for (Map.Entry<String, byte[]> f : files.entrySet()) {
            Path file = tree.resolve(f.getKey());
            Files.createDirectories(file.getParent());
            Files.write(file, f.getValue());
        }
        return tree;
    }

    private static Map<String, byte[]> tree(String name, byte[] content) {
        return Map.of(name, content);
    }

    private static Map<String, byte[]> tree(String a, byte[] contentA, String b, byte[] contentB) {
        return Map.ofEntries(entry(a, contentA), entry(b, contentB));
    }

    private static byte[] bytes(String s) {
        return s.getBytes(StandardCharsets.UTF_8);
    }

    private static byte[] java(int body) {
        return cls(body, "()I", null, 0, "");
    }

    private static byte[] kotlin(int kind, String d1, int body) {
        return cls(body, "()I", ClassAbi.KOTLIN_METADATA, kind, d1);
    }

    /** A class whose one public method answers {@code body}, with {@code annotation} on it. */
    private static byte[] cls(int body, String method, @Nullable String annotation, int kind, String d1) {
        ClassWriter w = new ClassWriter(ClassWriter.COMPUTE_MAXS);
        w.visit(Opcodes.V17, Opcodes.ACC_PUBLIC, "k/C", null, "java/lang/Object", null);
        if (annotation != null) {
            AnnotationVisitor a = w.visitAnnotation(annotation, true);
            if (kind != 0) a.visit("k", kind);
            if (!d1.isEmpty()) {
                AnnotationVisitor values = a.visitArray("d1");
                values.visit(null, new String(HexFormat.of().parseHex(d1), StandardCharsets.ISO_8859_1));
                values.visitEnd();
            }
            a.visitEnd();
        }
        MethodVisitor m = w.visitMethod(Opcodes.ACC_PUBLIC | Opcodes.ACC_STATIC, "a", method, null, null);
        m.visitCode();
        m.visitInsn(body == 1 ? Opcodes.ICONST_1 : Opcodes.ICONST_2);
        m.visitInsn(Opcodes.IRETURN);
        m.visitMaxs(0, 0);
        m.visitEnd();
        w.visitEnd();
        return w.toByteArray();
    }
}
