// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.pack.LangClasses.Member;
import java.io.File;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import javax.tools.ToolProvider;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The class or interface that declares a member an instruction names on a subclass, as the JVM
 * looks it up, and what a method the compiler wrote itself stands for. The shapes are Java sources
 * laid out as kotlinc and groovyc write their classes; the e2e suite has the compilers' own.
 */
class LangMembersTest {

    private static final String SOURCE = String.join(
            "\n",
            "package p;",
            "interface Named { String TAG = \"t\"; default String label() { return \"\"; } static void of() {} }",
            "interface Titled extends Named { default String label() { return \"x\"; } }",
            "class Base<T> implements Named {",
            "  protected int raw; String name() { return null; } static void st() {} void put(T t) {}",
            "  Object made() { return null; } public String toString() { return \"\"; } private void own() {}",
            "}",
            "class Mid extends Base<String> implements Titled { void put(String s) {} String made() { return null; } }",
            "class Leaf extends Mid { String name() { return \"leaf\"; } }",
            "class Plain extends Base<String> {}",
            "class Shown extends Hidden {}",
            "class Hidden { public void seen() {} }",
            "class Both implements Named, Titled {}",
            "");

    @Test
    void aMemberIsItsNearestDeclarations(@TempDir Path dir) throws Exception {
        compile(dir, List.of(), "p/Named", SOURCE);
        try (LangClasses cls = new LangClasses(List.of(dir), List.of(dir), List.of())) {
            for (String[] c : new String[][] {
                {"Plain", "name()Ljava/lang/String;", "Base"},
                {"Leaf", "name()Ljava/lang/String;", "Leaf"}, // an override wins
                {"Mid", "name()Ljava/lang/String;", "Base"},
                {"Plain", "st()V", "Base"}, // a static member
                {"Plain", "label()Ljava/lang/String;", "Named"}, // an interface's default
                {"Leaf", "label()Ljava/lang/String;", "Titled"}, // the most specific one's
                {"Both", "label()Ljava/lang/String;", "Titled"},
                {"Plain", "put(Ljava/lang/Object;)V", "Base"},
                {"Plain", "toString()Ljava/lang/String;", "Base"},
                {"Plain", "nowhere()V", "Plain"},
            }) {
                assertThat(at(cls, c[0], c[1])).as(c[0] + "." + c[1]).isEqualTo("p/" + c[2] + "." + c[1]);
            }
            // A bridge is the method it stands for: of a generic parameter, of a narrower result.
            assertThat(at(cls, "Leaf", "put(Ljava/lang/Object;)V")).isEqualTo("p/Mid.put(Ljava/lang/String;)V");
            assertThat(at(cls, "Leaf", "made()Ljava/lang/Object;")).isEqualTo("p/Mid.made()Ljava/lang/String;");
            assertThat(at(cls, "Shown", "hashCode()I")).isEqualTo("java/lang/Object.hashCode()I");
            assertThat(cls.fieldOwner("p/Leaf", "raw")).isEqualTo("p/Base");
            assertThat(cls.fieldOwner("p/Leaf", "TAG")).isEqualTo("p/Named");
            assertThat(cls.fieldOwner("p/Leaf", "nowhere")).isEqualTo("p/Leaf");
        }
    }

    /** A superclass in a jar outside the workspace: the call is of the library's method, in its artifact. */
    @Test
    void aLibrarysMemberIsTheLibrarys(@TempDir Path dir) throws Exception {
        Path lib = dir.resolve("lib");
        compile(lib, List.of(), "q/Lib", "package q; public class Lib { public void go() {} }");
        Path jar = dir.resolve("com/example/lib/1.0/lib-1.0.jar");
        Files.createDirectories(jar.getParent());
        assertThat(ToolProvider.getSystemJavaCompiler()).isNotNull();
        assertThat(java.util.spi.ToolProvider.findFirst("jar")
                        .orElseThrow()
                        .run(System.out, System.err, "cf", jar.toString(), "-C", lib.toString(), "."))
                .isZero();
        Path own = dir.resolve("own");
        compile(own, List.of(jar), "p/Mine", "package p; class Mine extends q.Lib {}");
        try (LangClasses cls = new LangClasses(List.of(own), List.of(own, jar), List.of(jar))) {
            assertThat(at(cls, "Mine", "go()V")).isEqualTo("q/Lib.go()V");
            assertThat(cls.calledId("p/Mine", "go", "()V"))
                    .endsWith("q/Lib#go().")
                    .doesNotStartWith("java . . . ");
        }
    }

    /**
     * What kotlinc writes into a class for an interface's default functions, on the class's line,
     * and for {@code by}, with no line; and what a source wrote with the same body on its own.
     */
    @Test
    void aForwardingMethodIsWhatItForwardsTo(@TempDir Path dir) throws Exception {
        String metadata = "package kotlin; public @interface Metadata { int k(); }";
        compile(dir, List.of(), "kotlin/Metadata", metadata);
        compile(
                dir,
                List.of(dir),
                "p/Shape",
                String.join(
                        "\n",
                        "package p;",
                        "interface Shape { default String hi() { return \"\"; } default int size() { return 1; } }",
                        "interface Wide extends Shape {}",
                        "@kotlin.Metadata(k = 1) class Impl implements Wide { Impl() {} public String hi() { return Wide.super.hi(); }",
                        "  public int size() { return Wide.super.size(); } }",
                        ""));
        compile(
                dir,
                List.of(dir, dir),
                "p/Passes",
                "package p; @kotlin.Metadata(k = 1) class Passes implements Shape { private final Shape d; Passes(Shape d) { this.d = d; }"
                        + " public String hi() { return d.hi(); } public int size() { return d.size() + 1; } }",
                "-g:none");
        try (LangClasses cls = new LangClasses(List.of(dir), List.of(dir), List.of())) {
            assertThat(at(cls, "Impl", "hi()Ljava/lang/String;")).isEqualTo("p/Shape.hi()Ljava/lang/String;");
            assertThat(at(cls, "Impl", "size()I")).isEqualTo("p/Impl.size()I");
            assertThat(at(cls, "Passes", "hi()Ljava/lang/String;")).isEqualTo("p/Shape.hi()Ljava/lang/String;");
            assertThat(at(cls, "Passes", "size()I")).isEqualTo("p/Passes.size()I");
            assertThat(LangForwards.unheld(new Member("p/Shape$DefaultImpls", "hi", "(Lp/Shape;I)V")))
                    .isEqualTo(new Member("p/Shape", "hi", "(I)V"));
        }
    }

    private static String at(LangClasses cls, String owner, String method) {
        int p = method.indexOf('(');
        Member m = cls.declared("p/" + owner, method.substring(0, p), method.substring(p));
        return m.owner() + "." + m.name() + m.desc();
    }

    private static void compile(Path out, List<Path> classpath, String name, String source, String... options)
            throws Exception {
        Path src = out.resolveSibling(out.getFileName() + "-src").resolve(name + ".java");
        Files.createDirectories(src.getParent());
        Files.createDirectories(out);
        Files.writeString(src, source);
        List<String> args = new ArrayList<>(List.of(options));
        args.addAll(List.of("-proc:none", "-d", out.toString(), "-cp"));
        args.add(String.join(
                File.pathSeparator, classpath.stream().map(Path::toString).toList()));
        args.add(src.toString());
        assertThat(ToolProvider.getSystemJavaCompiler().run(null, null, null, args.toArray(String[]::new)))
                .isZero();
    }
}
