// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import com.sun.source.tree.CompilationUnitTree;
import com.sun.source.util.JavacTask;
import com.sun.source.util.TreePath;
import java.io.ByteArrayOutputStream;
import java.io.PrintWriter;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.TreeMap;
import javax.lang.model.element.Element;
import javax.tools.JavaCompiler;
import javax.tools.StandardJavaFileManager;
import javax.tools.StandardLocation;
import javax.tools.ToolProvider;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class ReferencesTest {

    private static final String SHAPES = """
            package demo.shapes;

            import java.util.List;

            /** A shape; see {@link Area#of(Shape)} and {@link #name()}. */
            public interface Shape {
                String name();

                default double area() {
                    return Area.of(this);
                }
            }
            """;

    private static final String AREA = """
            package demo.shapes;

            import java.util.function.Function;

            public final class Area {
                public static final double UNIT = 1.0;

                private Area() {
                    this(0);
                }

                private Area(int ignored) {}

                public static double of(Shape s) {
                    Function<Shape, String> named = Shape::name;
                    double local = UNIT;
                    return named.apply(s).length() * Area.UNIT + local;
                }
            }
            """;

    private static final String SQUARE = """
            package demo.shapes.impl;

            import demo.shapes.Area;
            import demo.shapes.Shape;

            @Deprecated
            public record Square(double side) implements Shape {
                public enum Kind { SMALL, LARGE }

                public Square {
                    if (side < 0) throw new IllegalArgumentException();
                }

                @Override
                public String name() {
                    return "square " + side + " " + Kind.SMALL + " " + Area.of(this) + Shape.class;
                }

                static java.util.List<Shape> all() throws java.io.IOException {
                    return java.util.List.of(new Square(1));
                }
            }
            """;

    /** Each recorded span's text, by symbol: what a rename would replace. */
    private static Map<String, List<String>> compile(Path dir) throws Exception {
        return compile(
                dir,
                Map.of(
                        "demo/shapes/Shape.java", SHAPES,
                        "demo/shapes/Area.java", AREA,
                        "demo/shapes/impl/Square.java", SQUARE));
    }

    private static Map<String, List<String>> compile(Path dir, Map<String, String> sources) throws Exception {
        Path src = Files.createDirectories(dir.resolve("src/main/java"));
        List<Path> files = new ArrayList<>();
        for (Map.Entry<String, String> e : new TreeMap<>(sources).entrySet()) {
            files.add(write(src, e.getKey(), e.getValue()));
        }
        Path classes = Files.createDirectories(dir.resolve("target/classes"));
        JavaCompiler javac = ToolProvider.getSystemJavaCompiler();
        ByteArrayOutputStream err = new ByteArrayOutputStream();
        try (StandardJavaFileManager fm = javac.getStandardFileManager(null, null, StandardCharsets.UTF_8)) {
            JavacTask task = (JavacTask) javac.getTask(
                    new PrintWriter(err, true, StandardCharsets.UTF_8),
                    fm,
                    null,
                    List.of("-proc:none", "-d", classes.toString()),
                    null,
                    fm.getJavaFileObjects(files.toArray(Path[]::new)));
            References refs = new References(task);
            task.addTaskListener(refs);
            assertThat(task.call()).as(err.toString(StandardCharsets.UTF_8)).isTrue();
            refs.write(classes, dir);
        }
        Map<String, List<String>> out = new TreeMap<>();
        for (Path file : files) {
            String text = Files.readString(file);
            Path index = References.dirFor(classes).resolve(References.relative(dir, file) + ".refs");
            List<String> lines = Files.readAllLines(index);
            assertThat(lines.get(0)).isEqualTo(References.HEADER + References.sha256(Files.readAllBytes(file)));
            List<String> symbols = new ArrayList<>();
            int start = 0;
            for (String line : lines.subList(1, lines.size())) {
                if (line.startsWith("=")) {
                    symbols.add(line.substring(1));
                    continue;
                }
                String[] f = line.split("\t");
                String symbol = symbols.get(Integer.parseInt(f[0].substring(1)));
                start += Integer.parseInt(f[1]);
                String name = simpleName(symbol);
                String at = text.substring(start, start + name.length());
                assertThat(at)
                        .as("the source spells the symbol's name where it is recorded")
                        .isEqualTo(name);
                long lineNo =
                        text.substring(0, start).chars().filter(c -> c == '\n').count() + 1;
                out.computeIfAbsent(symbol, k -> new ArrayList<>()).add(f[0].charAt(0) + ":" + at + "@" + lineNo);
            }
        }
        return out;
    }

    /**
     * A source saved while it compiled gets no index: its spans describe the text javac read, and a
     * digest of the new text would let a rename apply them to offsets that moved.
     */
    @Test
    void a_source_saved_during_the_compile_is_not_indexed(@TempDir Path dir) throws Exception {
        Path src = Files.createDirectories(dir.resolve("src/main/java"));
        Path shapes = write(src, "demo/shapes/Shape.java", SHAPES);
        Path area = write(src, "demo/shapes/Area.java", AREA);
        Path classes = Files.createDirectories(dir.resolve("target/classes"));
        JavaCompiler javac = ToolProvider.getSystemJavaCompiler();
        try (StandardJavaFileManager fm = javac.getStandardFileManager(null, null, StandardCharsets.UTF_8)) {
            JavacTask task = (JavacTask) javac.getTask(
                    null,
                    fm,
                    null,
                    List.of("-proc:none", "-d", classes.toString()),
                    null,
                    fm.getJavaFileObjects(shapes, area));
            References refs = new References(task);
            task.addTaskListener(refs);
            assertThat(task.call()).isTrue();
            Files.writeString(area, "// a comment the editor saved first\n" + AREA);
            refs.write(classes, dir);
        }
        Path index = References.dirFor(classes);
        assertThat(index.resolve(References.relative(dir, shapes) + ".refs")).isRegularFile();
        assertThat(index.resolve(References.relative(dir, area) + ".refs")).doesNotExist();
    }

    /** The name a symbol is spelled with in source: what a reader takes as a span's length. */
    private static String simpleName(String symbol) {
        int hash = symbol.indexOf('#');
        if (hash >= 0) {
            int paren = symbol.indexOf('(', hash);
            return symbol.substring(hash + 1, paren < 0 ? symbol.length() : paren);
        }
        String binary = symbol.substring(2);
        String simple = binary.substring(binary.lastIndexOf('.') + 1);
        return simple.substring(simple.lastIndexOf('$') + 1);
    }

    private static Path write(Path root, String rel, String text) throws Exception {
        Path f = root.resolve(rel);
        Files.createDirectories(f.getParent());
        Files.writeString(f, text);
        return f;
    }

    private static final String COUNTER = """
            package demo.count;

            public class Counter {
                int count;
                int[] slots = new int[2];

                void step(Counter other) {
                    count = 1;
                    this.count += 2;
                    other.count++;
                    --count;
                    slots[count] = count;
                    int read = other.count + count;
                    slots = null;
                }
            }
            """;

    /**
     * A field's writes are told from its reads: the target of {@code =}, a compound assignment,
     * {@code ++} or {@code --} is {@code w}; an array element assigned through the field reads it.
     */
    @Test
    void a_fields_writes_are_recorded_apart_from_its_reads(@TempDir Path dir) throws Exception {
        Map<String, List<String>> refs = compile(dir, Map.of("demo/count/Counter.java", COUNTER));
        assertThat(refs.get("F demo.count.Counter#count"))
                .containsExactly(
                        "d:count@4",
                        "w:count@8",
                        "w:count@9",
                        "w:count@10",
                        "w:count@11",
                        "r:count@12",
                        "r:count@12",
                        "r:count@13",
                        "r:count@13");
        assertThat(refs.get("F demo.count.Counter#slots")).containsExactly("d:slots@5", "r:slots@12", "w:slots@14");
    }

    @Test
    void every_name_of_a_type_is_recorded_where_it_is_written(@TempDir Path dir) throws Exception {
        Map<String, List<String>> refs = compile(dir);
        assertThat(refs.get("T demo.shapes.Shape"))
                .contains(
                        "d:Shape@6", // the declaration
                        "r:Shape@4", // an import
                        "r:Shape@7", // implements Shape
                        "r:Shape@16", // Shape.class
                        "r:Shape@19"); // java.util.List<Shape>
        assertThat(refs.get("T demo.shapes.Area"))
                .as("declaration, both constructors' names, an import, a call's qualifier, a doc link's type")
                .contains("d:Area@5", "d:Area@8", "d:Area@12", "r:Area@3", "r:Area@16", "j:Area@5");
        assertThat(refs.get("T demo.shapes.impl.Square"))
                .as("the record, its compact constructor, and new Square(1)")
                .containsExactlyInAnyOrder("d:Square@7", "d:Square@10", "r:Square@20");
        assertThat(refs.get("T demo.shapes.impl.Square$Kind"))
                .as("not the enum constants' made-up `new Kind()`")
                .containsExactlyInAnyOrder("d:Kind@8", "r:Kind@16");
        assertThat(refs.get("T java.io.IOException")).containsExactly("r:IOException@19");
        assertThat(refs.keySet()).noneMatch(k -> k.endsWith("#class"));
    }

    @Test
    void methods_fields_and_constants_are_recorded_by_owner_and_descriptor(@TempDir Path dir) throws Exception {
        Map<String, List<String>> refs = compile(dir);
        assertThat(refs.get("M demo.shapes.Shape#name()Ljava/lang/String;"))
                .containsExactlyInAnyOrder("j:name@5", "d:name@7", "r:name@15");
        assertThat(refs.get("M demo.shapes.impl.Square#name()Ljava/lang/String;"))
                .as("an override is its own symbol; the hierarchy joins them")
                .containsExactly("d:name@15");
        assertThat(refs.get("M demo.shapes.Area#of(Ldemo/shapes/Shape;)D"))
                .containsExactlyInAnyOrder("j:of@5", "r:of@10", "d:of@14", "r:of@16");
        assertThat(refs.get("F demo.shapes.Area#UNIT")).containsExactlyInAnyOrder("d:UNIT@6", "r:UNIT@16", "r:UNIT@17");
        assertThat(refs.get("F demo.shapes.impl.Square$Kind#SMALL"))
                .containsExactlyInAnyOrder("d:SMALL@8", "r:SMALL@16");
        assertThat(refs.get("F demo.shapes.impl.Square#side"))
                .as("the compact constructor's `side` is its parameter, not the field")
                .containsExactlyInAnyOrder("d:side@7", "r:side@16");
    }

    @Test
    void the_words_this_and_super_and_local_names_are_not_recorded(@TempDir Path dir) throws Exception {
        Map<String, List<String>> refs = compile(dir);
        assertThat(refs.values().stream().flatMap(List::stream))
                .noneMatch(r -> r.startsWith("r:this@") || r.startsWith("r:super@"))
                .noneMatch(r -> r.contains(":local@") || r.contains(":named@") || r.contains(":ignored@"));
    }

    /**
     * A name that cannot be read (javac's trees throw what a stand-in of Lombok's makes them throw)
     * fails no compile: its source has no index, whatever an earlier compile left, its reader is
     * told, and the other sources have theirs.
     */
    @Test
    void a_source_whose_names_cannot_be_read_has_no_index(@TempDir Path dir) throws Exception {
        for (Throwable failure : List.of(
                new AbstractMethodError("DocCommentTable"), new IllegalStateException(), new StackOverflowError())) {
            Path module = Files.createDirectories(dir.resolve(failure.getClass().getSimpleName()));
            Path classes = Files.createDirectories(module.resolve("target/classes"));
            Path shape = Files.writeString(module.resolve("Shape.java"), "/** {@link Area} */ interface Shape {}");
            Path area = Files.writeString(module.resolve("Area.java"), "class Area {}");
            Path index = References.dirFor(classes);
            Files.createDirectories(index);
            Files.writeString(index.resolve("Shape.java.refs"), References.HEADER + "0\n");
            List<String> unread = new ArrayList<>();
            JavaCompiler javac = Objects.requireNonNull(ToolProvider.getSystemJavaCompiler());
            try (StandardJavaFileManager fm = javac.getStandardFileManager(null, null, StandardCharsets.UTF_8)) {
                fm.setLocationFromPaths(StandardLocation.CLASS_OUTPUT, List.of(classes));
                JavacTask task = (JavacTask)
                        javac.getTask(null, fm, null, List.of("-proc:none"), null, fm.getJavaFileObjects(shape, area));
                References refs = new References(task, new References.Names() {
                    @Override
                    public void name(
                            char kind, Element element, int start, int end, TreePath path, CompilationUnitTree cu) {
                        if (kind == 'j') ReferencesTest.<RuntimeException>raise(failure);
                    }

                    @Override
                    public void unread(CompilationUnitTree cu) {
                        unread.add(Path.of(cu.getSourceFile().toUri())
                                .getFileName()
                                .toString());
                    }
                });
                task.addTaskListener(refs);
                assertThat(task.call()).isTrue();
                refs.write(classes, module);
                assertThat(refs.unread()).contains("1 source files").contains("Shape.java");
            }
            assertThat(unread).containsExactly("Shape.java");
            assertThat(index.resolve("Shape.java.refs")).doesNotExist();
            assertThat(index.resolve("Area.java.refs")).isRegularFile();
        }
        assertThat(References.passedOver(new OutOfMemoryError())).isFalse();
    }

    @SuppressWarnings("unchecked")
    private static <T extends Throwable> void raise(Throwable failure) throws T {
        throw (T) failure;
    }
}
