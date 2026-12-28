// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.jsonl.MiniJson;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.TreeSet;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import java.util.stream.Stream;
import javax.tools.ToolProvider;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Every place a Kotlin or Groovy source spells a type of its own is a use of it, several on one
 * line too: a rename that knew only some of them would not compile. The classes are written in
 * Java, line for line.
 */
class LangTypeNamesTest {

    @TempDir
    Path dir;

    @Test
    void everyNameOfATypeInGroovy() throws Exception {
        everyNameIsAUse("Impl.groovy", """
                package p
                class Impl {
                  Impl next
                  static Impl fresh() { new Impl() }
                  static Impl two(Impl of) { Impl a = new Impl(); Impl b = new p.Impl(); b }
                  static void late(Object o) {
                    Impl a = of(o,
                        new Impl())
                    List<Impl> all = [a, (Impl) o]
                    all.each { Impl i -> i.next }
                  }
                  static Impl of(Object x, Impl i) { i }
                }
                """, """
                package p;
                public class Impl {
                  Impl next;
                  static Impl fresh() { return new Impl(); }
                  static Impl two(Impl of) { Impl a = new Impl(); Impl b = new p.Impl(); return b; }
                  static void late(Object o) {
                    Impl a = of(o,
                        new Impl());
                    java.util.List<Impl> all = null;

                  }
                  static Impl of(Object x, Impl i) { return i; }
                }
                """);
    }

    @Test
    void everyNameOfATypeInKotlin() throws Exception {
        everyNameIsAUse("Impl.kt", """
                package p
                class Impl {
                  fun fresh(): Impl = Impl()
                  fun two(of: Impl): Impl { val a: Impl = Impl(); val b: Impl = p.Impl(); return b }
                  fun late(o: Any) {
                    val all: List<Impl>? = null; all?.forEach { i: Impl -> i.late(o as Impl) }
                  }
                }
                """, """
                package p;
                public class Impl {
                  public Impl fresh() { return new Impl(); }
                  public Impl two(Impl of) { Impl a = new Impl(); Impl b = new Impl(); return b; }
                  public void late(Object o) {
                    java.util.List<Impl> all = null;
                  }
                }
                """);
    }

    @Test
    void aNameThatMayBeAnotherThingIsNoUse() throws Exception {
        String java = """
                package p;
                public class Impl {
                  static class One { static class Kind {} }
                  static class Two { static class Kind {} }
                  static class Of<Kind> {}
                }
                """;
        String kotlin = """
                package p
                import p.Impl as Other
                fun f(k: Kind) { g(Impl = 1); val o: Other? = null; h.Impl; val i: Impl? = null }
                """;
        assertThat(uses("Impl.kt", kotlin, java, "Impl#")).containsExactly("[3, 68, 72]");
        assertThat(uses("Impl.kt", kotlin, java, "Kind#")).isEmpty();
        assertThat(uses("Impl.groovy", "package p\nprintln([Impl: 1])\n", java, "Impl#"))
                .isEmpty();
    }

    private void everyNameIsAUse(String name, String text, String java) throws Exception {
        List<String> written = new ArrayList<>();
        String[] lines = text.split("\n");
        for (int l = 2; l < lines.length; l++) { // below the class's own name
            Matcher m = Pattern.compile("\\bImpl\\b").matcher(lines[l]);
            while (m.find())
                written.add(List.of(l + 1, m.start() + 1, m.end() + 1).toString());
        }
        assertThat(uses(name, text, java, "Impl#")).containsExactlyInAnyOrderElementsOf(written);
    }

    /** Where source {@code text}, compiled to {@code java}'s classes, uses a type whose id ends in {@code type}. */
    private TreeSet<String> uses(String name, String text, String java, String type) throws Exception {
        Path classes = Files.createDirectories(dir.resolve("classes"));
        Path as = Files.createDirectories(dir.resolve("java")).resolve("Impl.java");
        Files.writeString(as, java);
        assertThat(ToolProvider.getSystemJavaCompiler()
                        .run(null, null, null, "-g", "-proc:none", "-d", classes.toString(), as.toString()))
                .isZero();
        try (Stream<Path> made = Files.list(classes.resolve("p"))) {
            for (Path c : made.toList()) LangCopiesTest.source(c, name, null);
        }
        Path src = Files.createDirectories(dir.resolve("src/p")).resolve(name);
        Files.writeString(src, text);
        Object said;
        List<Path> own = List.of(classes);
        try (LangClasses cls = new LangClasses(own, own, List.of())) {
            said = MiniJson.parse(LangFacts.facts(dir, List.of(src), own, cls).get("src/p/" + name));
        }
        List<?> symbols = MiniJson.list(said, "symbols");
        TreeSet<String> used = new TreeSet<>();
        for (Object r : MiniJson.list(said, "refs")) {
            if (MiniJson.get(r, "from") == null && "import".equals(MiniJson.str(r, "rel"))) continue;
            int to = ((Number) MiniJson.get(r, "to")).intValue();
            if (String.valueOf(symbols.get(to)).endsWith(type)) {
                used.add(MiniJson.list(r, "span").toString());
            }
        }
        return used;
    }
}
