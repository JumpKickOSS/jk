// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.jsonl.MiniJson;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import javax.tools.ToolProvider;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.objectweb.asm.ClassReader;
import org.objectweb.asm.ClassVisitor;
import org.objectweb.asm.ClassWriter;
import org.objectweb.asm.Opcodes;

/**
 * The uses in code whose class does not say which source line it is: a lambda kotlinc copied into
 * an inline function's class, and the properties Groovy's run time reads and writes by name. The
 * classes are written in Java, line for line, then given the source file and map kotlinc writes.
 */
class LangCopiesTest {

    private static final String NAMED = "package p; public class Named { public String getName() { return \"\"; }"
            + " public String getCode() { return \"\"; } public void setCode(String c) {} }";

    private static final String KOTLIN = String.join(
            "\n",
            "package p", // 1
            "class Sorted(val ps: List<Named>) {", // 2
            "  fun d() =", // 3
            "      ps.sortedBy { it.name }", // 4
            "  fun other(name: String) = name", // 5
            "  inline fun by(crossinline f: (Named) -> Int) = ps.sortedBy { it.code; f(it) }", // 6
            "}",
            "");

    /** As kotlinc writes the copy: a comparator, its lambda's code twice, on a line only the map places. */
    private static final String COPY = String.join(
            "\n",
            "package p;",
            "public class Sorted$d$$inlined$sortedBy$1 {",
            "  public int compare(Named a, Named b) {",
            "    a.getName();", // 4: the caller's, by the map
            "    a.getCode();", // 5: the library's own line, which this source has too
            "    b.getCode();", // 6: the body of an inline function of the source
            "    b.setCode(null);", // 7: on no line of the map
            "    return 0;",
            "  }",
            "}");

    private static final String MAP = String.join(
            "\n",
            "SMAP",
            "Comparisons.kt",
            "Kotlin",
            "*S Kotlin",
            "*F",
            "+ 1 Comparisons.kt",
            "kotlin/comparisons/ComparisonsKt",
            "+ 2 Sorted.kt",
            "p/Sorted",
            "*L",
            "1#1,3:1",
            "4#2:4",
            "5#1:5",
            "6#2:6",
            "8#1,20:8",
            "*E",
            "");

    @Test
    void aCopiedLambdasUsesAreItsCallers(@TempDir Path dir) throws Exception {
        List<String> uses = kotlin(dir, MAP);
        assertThat(uses)
                .contains("4 Sorted#d(). Named#getName(). call bound")
                // The library's line 5 is no line of this source, and line 6 is by's own.
                .noneMatch(u -> u.contains("getCode"))
                // What the map does not place is told, at the caller's name.
                .contains("3 Sorted#d(). Named#setCode(String). call inferred a Kotlin inline function");
    }

    @Test
    void aCopyWithoutAMapIsALead(@TempDir Path dir) throws Exception {
        assertThat(kotlin(dir, null))
                .contains(
                        "3 Sorted#d(). Named#getName(). call inferred a Kotlin inline function",
                        "3 Sorted#d(). Named#getCode(). call inferred a Kotlin inline function")
                .noneMatch(u -> u.endsWith("bound") && u.contains("Named#"));
    }

    @Test
    void groovyReadsAndWritesPropertiesByName(@TempDir Path dir) throws Exception {
        Path classes = dir.resolve("classes");
        compile(
                classes,
                "org/codehaus/groovy/runtime/ScriptBytecodeAdapter",
                String.join(
                        "\n",
                        "package org.codehaus.groovy.runtime;",
                        "public class ScriptBytecodeAdapter {",
                        "  public static void setProperty(Object v, Class<?> c, Object to, String name) {}",
                        "  public static Object getPropertySpreadSafe(Class<?> c, Object of, String name) { return null; }",
                        "}"));
        compile(classes, "p/Named", NAMED);
        compile(
                classes,
                "p/Writer",
                String.join(
                        "\n",
                        "package p; import org.codehaus.groovy.runtime.ScriptBytecodeAdapter; public class Writer {",
                        "  void w(Object q, Named n) {",
                        "    ScriptBytecodeAdapter.setProperty(\"a\", Writer.class, new Named(), (String) (Object) \"code\");",
                        "    ScriptBytecodeAdapter.setProperty(\"b\", Writer.class, n, (String) (Object) \"code\");",
                        "    ScriptBytecodeAdapter.setProperty(\"c\", Writer.class, q, (String) (Object) \"code\");",
                        "    ScriptBytecodeAdapter.getPropertySpreadSafe(Writer.class, q, (String) (Object) \"name\");",
                        "    ScriptBytecodeAdapter.setProperty(\"d\", Writer.class, new java.util.HashMap<String, String>(), (String) (Object) \"code\");",
                        "  }",
                        "}"));
        source(classes.resolve("p/Writer.class"), "Writer.groovy", null);
        String text = String.join(
                "\n",
                "package p; class Writer {",
                "  void w(q, Named n) {",
                "    new Named().code = 'a'",
                "    n.code = 'b'",
                "    q.code = 'c'",
                "    q*.name",
                "    [:].code = 'd'",
                "  }",
                "}",
                "");
        List<String> uses = facts(dir, classes, "src/p/Writer.groovy", text);
        assertThat(uses)
                .contains(
                        "3 Writer#w(`Object,Named`). Named#setCode(String). call bound",
                        "4 Writer#w(`Object,Named`). Named#setCode(String). call inferred dynamic Groovy",
                        "5 code write dynamic Groovy",
                        "5 setCode call dynamic Groovy",
                        "6 name read dynamic Groovy",
                        "6 getName call dynamic Groovy",
                        "6 isName call dynamic Groovy")
                .noneMatch(u -> u.startsWith("7 ") && u.contains("ode")); // a map's key
    }

    private static List<String> kotlin(Path dir, @Nullable String map) throws Exception {
        Path classes = dir.resolve("classes");
        compile(classes, "p/Named", NAMED);
        compile(
                classes,
                "p/Sorted",
                String.join(
                        "\n",
                        "package p; public class Sorted {",
                        "  public",
                        "  void",
                        "  d() {} ",
                        "  public String other(String name) { return name; }",
                        "  public void by() {} }"));
        source(classes.resolve("p/Sorted.class"), "Sorted.kt", null);
        compile(classes, "p/Sorted$d$$inlined$sortedBy$1", COPY);
        source(classes.resolve("p/Sorted$d$$inlined$sortedBy$1.class"), "Comparisons.kt", map);
        return facts(dir, classes, "src/p/Sorted.kt", KOTLIN);
    }

    /** The source's refs ("line from to rel grade ctx") and mentions ("line text rel ctx"). */
    private static List<String> facts(Path dir, Path classes, String rel, String text) throws Exception {
        Path src = dir.resolve(rel);
        Files.createDirectories(src.getParent());
        Files.writeString(src, text);
        List<Path> own = List.of(classes);
        Map<String, String> facts;
        try (LangClasses cls = new LangClasses(own, own, List.of())) {
            facts = LangFacts.facts(dir, List.of(src), own, cls);
        }
        Object frag = MiniJson.parse(facts.get(rel));
        List<?> symbols = MiniJson.list(frag, "symbols");
        List<String> out = new ArrayList<>();
        for (Object r : MiniJson.list(frag, "refs")) {
            if (MiniJson.get(r, "from") == null) continue;
            String grade = MiniJson.str(r, "grade");
            out.add(MiniJson.list(r, "span").get(0) + " " + name(symbols, r, "from") + " " + name(symbols, r, "to")
                    + " " + MiniJson.str(r, "rel") + " "
                    + (grade == null ? "bound" : grade + " " + MiniJson.str(r, "ctx")));
        }
        for (Object m : MiniJson.list(frag, "mentions")) {
            out.add(MiniJson.list(m, "span").get(0) + " " + MiniJson.str(m, "text") + " " + MiniJson.str(m, "rel") + " "
                    + MiniJson.str(m, "ctx"));
        }
        return out;
    }

    private static String name(List<?> symbols, Object of, String key) {
        String s = String.valueOf(symbols.get(((Number) MiniJson.get(of, key)).intValue()));
        return s.substring(s.lastIndexOf('/') + 1);
    }

    private static void compile(Path out, String name, String source) throws Exception {
        Path src = out.resolveSibling("java").resolve(name + ".java");
        Files.createDirectories(src.getParent());
        Files.createDirectories(out);
        Files.writeString(src, source);
        assertThat(ToolProvider.getSystemJavaCompiler()
                        .run(
                                null,
                                null,
                                null,
                                "-proc:none",
                                "-d",
                                out.toString(),
                                "-cp",
                                out.toString(),
                                src.toString()))
                .isZero();
    }

    /** Gives the class at {@code file} the source file and map its own compiler would have written. */
    private static void source(Path file, String name, @Nullable String map) throws Exception {
        ClassWriter cw = new ClassWriter(0);
        new ClassReader(Files.readAllBytes(file))
                .accept(
                        new ClassVisitor(Opcodes.ASM9, cw) {
                            @Override
                            public void visitSource(String source, String debug) {
                                super.visitSource(name, map);
                            }
                        },
                        0);
        Files.write(file, cw.toByteArray());
    }
}
