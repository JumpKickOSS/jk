// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.ByteArrayInputStream;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Optional;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import xsbti.PathBasedFile;
import xsbti.VirtualFile;
import xsbti.compile.IncToolOptions;
import xsbti.compile.SingleOutput;

/**
 * Every in-process compile goes through {@link ProvenanceJavac}, whether or not it has a processor
 * path, so that all of them compile through a file manager held across compiles. Three behaviours
 * could be lost by widening it that way, and each is pinned here: a module with no
 * {@code -processorpath} must still be able to run a processor from its own compile classpath, it
 * must not inherit the <em>previous</em> module's processor path from the held manager, and a source
 * this path cannot name as a file must fail loudly instead of being dropped.
 */
class ProvenanceJavacTest {

    /**
     * A compile with no {@code -processorpath} must still be able to run processors it finds on its
     * own compile classpath. Since JDK 23 javac does not look there unless asked with
     * {@code -proc:full}, so that — not the bare default — is the behaviour worth pinning.
     *
     * <p>The regression it guards is silent and severe: {@code setProcessors} with an <em>empty</em>
     * list turns annotation processing off outright, so a module relying on a classpath-registered
     * processor would compile green and lose everything the processor generates. Delete the
     * {@code loader != null} guard in {@link ProvenanceJavac} and this goes red.
     */
    @Test
    void a_module_with_no_processor_path_still_runs_a_processor_from_its_classpath(@TempDir Path dir) throws Exception {
        Path procDir = writeGeneratingProcessor(dir.resolve("proc"));
        Path src = dir.resolve("src/a/A.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, "package a; public class A {}");
        Path classes = dir.resolve("classes");

        ZincJavaCompiler.Result r = ZincJavaCompiler.compileJava(new JavaCompileJob(
                List.of(src),
                List.of(procDir),
                classes,
                dir.resolve("work"),
                dir.resolve("gen"),
                25,
                List.of("-proc:full"),
                List.of()));

        assertThat(r.success()).as("compile failed: %s", r.diagnostics()).isTrue();
        assertThat(classes.resolve("gen/Generated.class"))
                .as("the classpath-registered processor did not run")
                .exists();
    }

    /**
     * The manager is reused across compiles, and javac sets {@code ANNOTATION_PROCESSOR_PATH} on it
     * from {@code -processorpath}. A module that declares no processor path must not inherit the
     * previous module's: it would silently run that module's processors and generate code into a
     * build that never asked for any.
     */
    @Test
    void a_compile_does_not_inherit_the_previous_compiles_processor_path(@TempDir Path dir) throws Exception {
        Path procDir = writeGeneratingProcessor(dir.resolve("proc"));

        // First: a module whose processor path really does hold the generating processor.
        Path firstClasses = dir.resolve("first-classes");
        ZincJavaCompiler.Result first = ZincJavaCompiler.compileJava(new JavaCompileJob(
                List.of(writeSource(dir.resolve("first-src"), "a")),
                List.of(),
                firstClasses,
                dir.resolve("first-work"),
                dir.resolve("first-gen"),
                25,
                List.of(),
                List.of(procDir)));
        assertThat(first.success())
                .as("first compile failed: %s", first.diagnostics())
                .isTrue();
        assertThat(firstClasses.resolve("gen/Generated.class"))
                .as("fixture is vacuous unless the first compile really runs the processor")
                .exists();

        // Second, on this same thread and so the same manager: no processor path at all.
        Path secondClasses = dir.resolve("second-classes");
        ZincJavaCompiler.Result second = ZincJavaCompiler.compileJava(new JavaCompileJob(
                List.of(writeSource(dir.resolve("second-src"), "b")),
                List.of(),
                secondClasses,
                dir.resolve("second-work"),
                dir.resolve("second-gen"),
                25,
                List.of(),
                List.of()));

        assertThat(second.success())
                .as("second compile failed: %s", second.diagnostics())
                .isTrue();
        assertThat(secondClasses.resolve("gen/Generated.class"))
                .as("the second compile inherited the first compile's processor path")
                .doesNotExist();
    }

    /**
     * A processor gets javac's own processing environment, so one that reaches javac's trees, as
     * Helidon's API-stability check does through {@code Trees.instance}, runs instead of failing on a
     * wrapped environment; and what it writes is still recorded against the source it came from.
     */
    @Test
    void a_processor_that_needs_javacs_own_environment_runs_and_its_output_is_recorded(@TempDir Path dir)
            throws Exception {
        Path procDir = writeTreesProcessor(dir.resolve("proc"));
        Path src = writeSource(dir.resolve("src"), "a");
        Path gen = dir.resolve("gen");

        ZincJavaCompiler.Result r = ZincJavaCompiler.compileJava(new JavaCompileJob(
                List.of(src),
                List.of(),
                dir.resolve("classes"),
                dir.resolve("work"),
                gen,
                25,
                List.of(),
                List.of(procDir)));

        assertThat(r.success()).as("compile failed: %s", r.diagnostics()).isTrue();
        assertThat(r.diagnostics()).noneMatch(d -> d.message().contains("Trees"));
        assertThat(r.generated())
                .containsEntry(gen.resolve("gen/AMade.java").toAbsolutePath(), Set.of(src.toAbsolutePath()));
    }

    /**
     * A processor reading the module's {@code module-info.java} through the Filer finds it, as it
     * does under Maven's {@code -sourcepath}: Helidon's codegen learns the module name this way.
     */
    @Test
    void a_processor_reads_the_module_descriptor_from_the_source_path(@TempDir Path dir) throws Exception {
        Path procDir = writeSourcePathProcessor(dir.resolve("proc"));
        Path srcRoot = dir.resolve("src");
        Path type = writeSource(srcRoot, "a");
        Path info = srcRoot.resolve("module-info.java");
        Files.writeString(info, "module ex.found { exports a; }");
        Path classes = dir.resolve("classes");

        ZincJavaCompiler.Result r = ZincJavaCompiler.compileJava(new JavaCompileJob(
                List.of(info, type),
                List.of(),
                classes,
                dir.resolve("work"),
                dir.resolve("gen"),
                25,
                List.of(),
                List.of(procDir)));

        assertThat(r.success()).as("compile failed: %s", r.diagnostics()).isTrue();
        assertThat(classes.resolve("a/Found.class"))
                .as("the processor did not find module-info.java on the source path")
                .exists();
    }

    private static Path writeSource(Path srcDir, String pkg) throws Exception {
        Path src = srcDir.resolve(pkg + "/A.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, "package " + pkg + "; public class A {}");
        return src;
    }

    /**
     * This path compiles what it can name as a path. A source it cannot name is a defect in the
     * converter Zinc was set up with, and dropping it would ship a jar with a class missing and no
     * diagnostic naming it, so it is refused rather than skipped.
     */
    @Test
    void a_source_that_is_not_a_file_on_disk_is_refused_rather_than_dropped(@TempDir Path dir) throws Exception {
        Path classes = Files.createDirectories(dir.resolve("classes"));
        ProvenanceJavac javac =
                new ProvenanceJavac(List.of(), true, null, new ApProvenance(), StandardCharsets.UTF_8, null, null);
        VirtualFile notOnDisk = new InMemorySource();

        assertThatThrownBy(() -> javac.run(
                        new VirtualFile[] {notOnDisk},
                        new String[] {"-nowarn"},
                        (SingleOutput) classes::toFile,
                        IncToolOptions.of(Optional.empty(), false),
                        new CollectingReporter(),
                        ZincSetup.QuietLogger.INSTANCE))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("mem:///a/A.java");
    }

    /** A {@link VirtualFile} that is deliberately not a {@link PathBasedFile}. */
    private static final class InMemorySource implements VirtualFile {
        private static final byte[] CONTENT = "package a; public class A {}".getBytes(StandardCharsets.UTF_8);

        @Override
        public String id() {
            return "mem:///a/A.java";
        }

        @Override
        public String name() {
            return "A.java";
        }

        @Override
        public String[] names() {
            return new String[] {"a", "A.java"};
        }

        @Override
        public InputStream input() {
            return new ByteArrayInputStream(CONTENT);
        }

        @Override
        public long contentHash() {
            return 1L;
        }

        @Override
        public long sizeBytes() {
            return CONTENT.length;
        }

        @Override
        public String contentHashStr() {
            return "1";
        }
    }

    /**
     * A processor registered through {@code META-INF/services} in {@code procDir}, which generates
     * {@code gen.Generated} on its first round so that whether it ran is observable in the output.
     */
    private static Path writeGeneratingProcessor(Path procDir) throws Exception {
        Files.createDirectories(procDir);
        Path src = procDir.resolve("_src/disc/DiscProc.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, """
                package disc;
                import javax.annotation.processing.*;
                import javax.lang.model.SourceVersion;
                import javax.lang.model.element.TypeElement;
                import java.io.Writer;
                import java.util.Set;
                @SupportedAnnotationTypes("*")
                public class DiscProc extends AbstractProcessor {
                    private boolean done;
                    public SourceVersion getSupportedSourceVersion() { return SourceVersion.latestSupported(); }
                    public boolean process(Set<? extends TypeElement> a, RoundEnvironment r) {
                        if (done || r.processingOver()) return false;
                        done = true;
                        try (Writer w = processingEnv.getFiler().createSourceFile("gen.Generated").openWriter()) {
                            w.write("package gen; public class Generated {}");
                        } catch (Exception e) {
                            throw new RuntimeException(e);
                        }
                        return false;
                    }
                }
                """);
        FixtureJavac.compile(procDir, src);
        Path services = procDir.resolve("META-INF/services/javax.annotation.processing.Processor");
        Files.createDirectories(services.getParent());
        Files.writeString(services, "disc.DiscProc\n");
        return procDir;
    }

    /**
     * A processor that takes {@code Trees.instance} of its environment in {@code init}, which throws
     * unless that environment is javac's own, and writes {@code gen.<Name>Made} for each root class
     * with the class as its originating element.
     */
    private static Path writeTreesProcessor(Path procDir) throws Exception {
        Files.createDirectories(procDir);
        Path src = procDir.resolve("_src/trees/TreesProc.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, """
                package trees;
                import com.sun.source.util.Trees;
                import javax.annotation.processing.*;
                import javax.lang.model.SourceVersion;
                import javax.lang.model.element.*;
                import java.io.Writer;
                import java.util.Set;
                @SupportedAnnotationTypes("*")
                public class TreesProc extends AbstractProcessor {
                    public SourceVersion getSupportedSourceVersion() { return SourceVersion.latestSupported(); }
                    public synchronized void init(ProcessingEnvironment env) {
                        super.init(env);
                        Trees.instance(env);
                    }
                    public boolean process(Set<? extends TypeElement> a, RoundEnvironment r) {
                        for (Element e : r.getRootElements()) {
                            String name = e.getSimpleName().toString();
                            if (name.endsWith("Made")) continue;
                            try (Writer w = processingEnv.getFiler().createSourceFile("gen." + name + "Made", e).openWriter()) {
                                w.write("package gen; public class " + name + "Made {}");
                            } catch (Exception x) {
                                throw new RuntimeException(x);
                            }
                        }
                        return false;
                    }
                }
                """);
        FixtureJavac.compile(procDir, src);
        Path services = procDir.resolve("META-INF/services/javax.annotation.processing.Processor");
        Files.createDirectories(services.getParent());
        Files.writeString(services, "trees.TreesProc\n");
        return procDir;
    }

    /**
     * A processor that reads {@code module-info.java} through {@code Filer.getResource(SOURCE_PATH)}
     * and writes {@code a.Found} when it can, {@code a.Missing} when it cannot.
     */
    private static Path writeSourcePathProcessor(Path procDir) throws Exception {
        Files.createDirectories(procDir);
        Path src = procDir.resolve("_src/sp/SourcePathProc.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, """
                package sp;
                import javax.annotation.processing.*;
                import javax.lang.model.SourceVersion;
                import javax.lang.model.element.TypeElement;
                import javax.tools.StandardLocation;
                import java.io.Writer;
                import java.util.Set;
                @SupportedAnnotationTypes("*")
                public class SourcePathProc extends AbstractProcessor {
                    private boolean done;
                    public SourceVersion getSupportedSourceVersion() { return SourceVersion.latestSupported(); }
                    public boolean process(Set<? extends TypeElement> a, RoundEnvironment r) {
                        if (done || r.processingOver()) return false;
                        done = true;
                        String name;
                        try {
                            CharSequence text = processingEnv.getFiler()
                                    .getResource(StandardLocation.SOURCE_PATH, "", "module-info.java").getCharContent(true);
                            name = text.toString().contains("ex.found") ? "Found" : "Wrong";
                        } catch (Exception e) {
                            name = "Missing";
                        }
                        try (Writer w = processingEnv.getFiler().createSourceFile("a." + name).openWriter()) {
                            w.write("package a; public class " + name + " {}");
                        } catch (Exception e) {
                            throw new RuntimeException(e);
                        }
                        return false;
                    }
                }
                """);
        FixtureJavac.compile(procDir, src);
        Path services = procDir.resolve("META-INF/services/javax.annotation.processing.Processor");
        Files.createDirectories(services.getParent());
        Files.writeString(services, "sp.SourcePathProc\n");
        return procDir;
    }
}
