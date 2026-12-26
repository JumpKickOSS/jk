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
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;
import org.objectweb.asm.ClassWriter;
import org.objectweb.asm.Opcodes;

/**
 * Every way a Kotlin source names a Java constant whose value kotlinc copies is a lead on the
 * constant; a field with no constant value, which its reader's code refers to, is none.
 */
class LangConstantsTest {

    @ParameterizedTest
    @CsvSource(
            delimiter = '|',
            value = {
                "import q.Limits      | Limits.MAX         | Limits#MAX.",
                "import q.Limits as L | L.MAX              | Limits#MAX.",
                "import q.Limits.MAX  | MAX                | Limits#MAX.",
                "import q.Limits.MAX as M | M              | Limits#MAX.",
                "import q.Limits.*    | MAX                | Limits#MAX.",
                "import q.*           | Limits.MAX         | Limits#MAX.",
                "import q.*           | Limits.Inner.DEEP  | Limits#Inner#DEEP.",
                "''                   | q.Limits.MAX       | Limits#MAX.",
                "''                   | Base.MAX_BASE      | Base#`MAX_BASE`.",
                "import q.Limits      | Limits.MAX_BASE    | Base#`MAX_BASE`.",
                "''                   | MAX_BASE           | Base#`MAX_BASE`.",
                "import q.Limits      | \"${Limits.MAX}\"  | Limits#MAX.",
                "''                   | \"to $MAX_BASE\"   | Base#`MAX_BASE`.",
                "import q.Limits      | \"Limits.MAX\"     | ''",
                "import q.Limits      | Limits.LOG         | ''",
                "import q.Limits      | other().MAX        | ''",
                "import q.Limits      | Limits.MAX()       | ''",
            })
    void aCopiedConstantsReadIsALead(String imports, String read, String want, @TempDir Path dir) throws Exception {
        Object frag = facts(dir, imports, read);
        List<?> symbols = MiniJson.list(frag, "symbols");
        List<String> reads = new ArrayList<>();
        for (Object r : MiniJson.list(frag, "refs")) {
            if (!"read".equals(MiniJson.str(r, "rel"))
                    || !Integer.valueOf(4)
                            .equals(((Number) MiniJson.list(r, "span").get(0)).intValue())) continue;
            assertThat(MiniJson.str(r, "grade")).isEqualTo("inferred");
            assertThat(MiniJson.str(r, "ctx")).isEqualTo(LangConstants.COPIED);
            String to = String.valueOf(symbols.get(((Number) MiniJson.get(r, "to")).intValue()));
            reads.add(to.substring(to.lastIndexOf('/') + 1).replace("`", ""));
        }
        assertThat(String.join(" ", reads)).isEqualTo(want.replace("`", ""));
        assertThat(MiniJson.list(frag, "mentions")).isEmpty();
    }

    /** A type alias is no class the compile saw: any constant of the name may be meant. */
    @Test
    void aReadThroughATypeAliasIsAName(@TempDir Path dir) throws Exception {
        List<?> mentions = MiniJson.list(facts(dir, "typealias Bounds = q.Limits", "Bounds.MAX"), "mentions");
        assertThat(mentions).hasSize(1);
        assertThat(MiniJson.str(mentions.get(0), "text")).isEqualTo("MAX");
        assertThat(MiniJson.list(mentions.get(0), "kinds")).hasToString("[constant]");
    }

    /** The facts of a Kotlin class extending {@code p.Base} whose line 4 reads {@code read}. */
    private static Object facts(Path dir, String imports, String read) throws Exception {
        Path src = dir.resolve("src/p/Use.kt");
        Files.createDirectories(src.getParent());
        Files.writeString(src, "package p\n" + imports + "\nclass Use : Base() {\n  fun use() = " + read + "\n}\n");
        Path own = dir.resolve("classes");
        type(own, "p/Base", "java/lang/Object", "MAX_BASE", 7);
        type(own, "p/Use", "p/Base", null, null);
        type(own, "q/Limits", "p/Base", "MAX", 3);
        type(own, "q/Limits$Inner", "java/lang/Object", "DEEP", 4);
        List<Path> dirs = List.of(own);
        try (LangClasses cls = new LangClasses(dirs, dirs, List.of())) {
            return MiniJson.parse(LangFacts.facts(dir, List.of(src), dirs, cls).get("src/p/Use.kt"));
        }
    }

    private static void type(Path classes, String name, String base, String constant, Integer value) throws Exception {
        ClassWriter cw = new ClassWriter(0);
        cw.visit(Opcodes.V17, Opcodes.ACC_PUBLIC, name, null, base, null);
        if (name.endsWith("Use")) cw.visitSource("Use.kt", null);
        for (String outer : List.of("q/Limits")) {
            cw.visitInnerClass(outer + "$Inner", outer, "Inner", Opcodes.ACC_PUBLIC | Opcodes.ACC_STATIC);
        }
        int access = Opcodes.ACC_PUBLIC | Opcodes.ACC_STATIC | Opcodes.ACC_FINAL;
        if (constant != null) cw.visitField(access, constant, "I", null, value).visitEnd();
        cw.visitField(access, "LOG", "Ljava/lang/Object;", null, null).visitEnd();
        cw.visitEnd();
        Path f = classes.resolve(name + ".class");
        Files.createDirectories(f.getParent());
        Files.write(f, cw.toByteArray());
    }
}
