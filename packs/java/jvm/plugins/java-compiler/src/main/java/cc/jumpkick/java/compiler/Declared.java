// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import cc.jumpkick.host.Hashing;
import com.sun.source.tree.AnnotationTree;
import com.sun.source.tree.BlockTree;
import com.sun.source.tree.ClassTree;
import com.sun.source.tree.CompilationUnitTree;
import com.sun.source.tree.IdentifierTree;
import com.sun.source.tree.MemberSelectTree;
import com.sun.source.tree.Tree;
import com.sun.source.util.JavacTask;
import com.sun.source.util.SourcePositions;
import com.sun.source.util.TreeScanner;
import com.sun.source.util.Trees;
import java.io.IOException;
import java.io.Writer;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import javax.tools.Diagnostic;
import javax.tools.DiagnosticCollector;
import javax.tools.JavaCompiler;
import javax.tools.JavaFileObject;
import javax.tools.SimpleJavaFileObject;
import javax.tools.ToolProvider;
import org.jspecify.annotations.Nullable;

/**
 * What a source declares, as an annotation processor sees it: everything but the bodies of its methods
 * and initializers, which the model of a type has not. Read from the source's text by javac's parser
 * alone, so nothing is resolved: {@code names} are the simple names the declarations spell, and a
 * type is found through them by its simple name. Java cannot declare anything of a type without
 * spelling the type's name, or that of a type it inherits it from, so the names are never too few;
 * two types of one simple name make them too many.
 *
 * @param content the digest of the file
 * @param declarations the digest of its text without those bodies, comments included, since a
 *     processor reads the doc comments
 * @param annotations the simple names of the annotations it uses
 * @param types the simple names of its top-level types
 */
record Declared(String content, String declarations, Set<String> names, Set<String> annotations, Set<String> types) {

    private static final Pattern WORD = Pattern.compile("[\\p{L}_$][\\p{L}\\p{N}_$]*");

    private static final Pattern TYPE =
            Pattern.compile("\\b(?:class|interface|enum|record)\\s+([\\p{L}_$][\\p{L}\\p{N}_$]*)");

    Declared {
        names = Set.copyOf(names);
        annotations = Set.copyOf(annotations);
        types = Set.copyOf(types);
    }

    /** Every word of {@code text}: a source, or the constants of a class file. */
    static Set<String> words(String text) {
        Set<String> out = new TreeSet<>();
        Matcher m = WORD.matcher(text);
        while (m.find()) out.add(m.group());
        return out;
    }

    /** The names {@code text} may declare a type under, nested ones among them; words of a comment too. */
    static Set<String> typeNames(String text) {
        Set<String> out = new TreeSet<>();
        Matcher m = TYPE.matcher(text);
        while (m.find()) out.add(m.group(1));
        return out;
    }

    /**
     * What each of {@code sources} declares. A source that does not parse is said to declare all its
     * text; the compile says what is wrong with it.
     */
    static Map<Path, Declared> read(Collection<Path> sources, List<String> javacOptions) throws IOException {
        Map<Path, Declared> out = new LinkedHashMap<>();
        if (sources.isEmpty()) return out;
        List<Text> units = new ArrayList<>();
        for (Path source : sources) {
            byte[] bytes = Files.readAllBytes(source);
            units.add(new Text(
                    units.size(), source, new String(bytes, StandardCharsets.UTF_8), Hashing.sha256Hex(bytes)));
        }
        JavaCompiler javac = ToolProvider.getSystemJavaCompiler();
        // By URI: javac hands its own wrapper of a file object back.
        Map<URI, CompilationUnitTree> trees = new HashMap<>();
        SourcePositions positions = null;
        if (javac != null) {
            DiagnosticCollector<JavaFileObject> said = new DiagnosticCollector<>();
            List<String> options = new ArrayList<>(List.of("-proc:none"));
            if (javacOptions.contains("--enable-preview")) {
                options.addAll(List.of(
                        "--enable-preview",
                        "-source",
                        Integer.toString(Runtime.version().feature())));
            }
            JavacTask task = (JavacTask) javac.getTask(Writer.nullWriter(), null, said, options, null, units);
            for (CompilationUnitTree cu : task.parse()) {
                trees.put(cu.getSourceFile().toUri(), cu);
            }
            for (Diagnostic<? extends JavaFileObject> d : said.getDiagnostics()) {
                JavaFileObject in = d.getSource();
                if (d.getKind() == Diagnostic.Kind.ERROR && in != null) trees.remove(in.toUri());
            }
            positions = Trees.instance(task).getSourcePositions();
        }
        for (Text unit : units) {
            CompilationUnitTree cu = trees.get(unit.toUri());
            out.put(unit.path, cu == null || positions == null ? unparsed(unit) : of(unit, cu, positions));
        }
        return out;
    }

    /** The simple names of the types {@code source} declares, but for those local to a block. */
    static Set<String> membersOf(Path source) throws IOException {
        Set<String> out = new TreeSet<>();
        JavaCompiler javac = ToolProvider.getSystemJavaCompiler();
        if (javac == null) return out;
        byte[] bytes = Files.readAllBytes(source);
        Text unit = new Text(0, source, new String(bytes, StandardCharsets.UTF_8), "");
        JavacTask task = (JavacTask)
                javac.getTask(Writer.nullWriter(), null, d -> {}, List.of("-proc:none"), null, List.of(unit));
        for (CompilationUnitTree cu : task.parse()) {
            new TreeScanner<@Nullable Void, @Nullable Void>() {
                @Override
                public @Nullable Void visitBlock(BlockTree body, @Nullable Void p) {
                    return null;
                }

                @Override
                public @Nullable Void visitClass(ClassTree type, @Nullable Void p) {
                    out.add(type.getSimpleName().toString());
                    return super.visitClass(type, p);
                }
            }.scan(cu, null);
        }
        return out;
    }

    private static Declared unparsed(Text unit) {
        Set<String> words = words(unit.text);
        return new Declared(unit.digest, unit.digest, words, words, typeNames(unit.text));
    }

    private static Declared of(Text unit, CompilationUnitTree cu, SourcePositions positions) {
        Set<String> names = new TreeSet<>();
        Set<String> annotations = new TreeSet<>();
        Set<String> types = new TreeSet<>();
        for (Tree t : cu.getTypeDecls()) {
            if (t instanceof ClassTree c) types.add(c.getSimpleName().toString());
        }
        StringBuilder declarations = new StringBuilder();
        int[] at = {0};
        new TreeScanner<@Nullable Void, @Nullable Void>() {
            @Override
            public @Nullable Void visitBlock(BlockTree body, @Nullable Void p) {
                int start = (int) positions.getStartPosition(cu, body);
                int end = (int) positions.getEndPosition(cu, body);
                if (start >= at[0] && end > start) {
                    declarations.append(unit.text, at[0], start).append("{}");
                    at[0] = end;
                }
                return null;
            }

            @Override
            public @Nullable Void visitIdentifier(IdentifierTree name, @Nullable Void p) {
                names.add(name.getName().toString());
                return null;
            }

            @Override
            public @Nullable Void visitMemberSelect(MemberSelectTree select, @Nullable Void p) {
                names.add(select.getIdentifier().toString());
                return super.visitMemberSelect(select, p);
            }

            @Override
            public @Nullable Void visitAnnotation(AnnotationTree used, @Nullable Void p) {
                Tree type = used.getAnnotationType();
                if (type instanceof MemberSelectTree select)
                    annotations.add(select.getIdentifier().toString());
                else annotations.add(type.toString());
                return super.visitAnnotation(used, p);
            }
        }.scan(cu, null);
        declarations.append(unit.text, at[0], unit.text.length());
        return new Declared(unit.digest, Hashing.sha256Hex(declarations.toString()), names, annotations, types);
    }

    /** One source's text for the parser. */
    private static final class Text extends SimpleJavaFileObject {
        final Path path;
        final String text;
        final String digest;

        Text(int number, Path path, String text, String digest) {
            super(URI.create("text:///" + number + ".java"), Kind.SOURCE);
            this.path = path;
            this.text = text;
            this.digest = digest;
        }

        @Override
        public CharSequence getCharContent(boolean ignoreEncodingErrors) {
            return text;
        }
    }
}
