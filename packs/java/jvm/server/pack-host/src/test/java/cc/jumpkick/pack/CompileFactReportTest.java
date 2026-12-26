// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;
import org.objectweb.asm.ClassWriter;
import org.objectweb.asm.MethodVisitor;
import org.objectweb.asm.Opcodes;

/**
 * A mixed member's compile (javac's sources beside Groovy or Kotlin ones) publishes its graph
 * report once, whole. jkd may read the report while the worker is still at it, so there must be
 * no moment where the output holds javac's facts without the other language's.
 */
class CompileFactReportTest {

    /**
     * The Groovy source is a named pipe: the worker reads it for the Groovy facts after javac's are
     * written, and blocks there until the test writes the text. While it is held, the report's
     * output is not there (this run has published nothing); once it goes on, the report holds
     * both files.
     */
    @Test
    @DisabledOnOs(OS.WINDOWS) // no mkfifo
    void aMixedCompileNeverShowsJavacsFactsAlone(@TempDir Path dir) throws Exception {
        Path member = dir.resolve("m");
        Path java = member.resolve("src/p/A.java");
        Files.createDirectories(java.getParent());
        Files.writeString(java, "package p;\n\npublic class A {\n    int n() { return G.g(); }\n}\n");
        Path groovyClasses = dir.resolve("groovy-classes");
        Path g = groovyClasses.resolve("p/G.class");
        Files.createDirectories(g.getParent());
        Files.write(g, groovyClass());
        Path groovy = member.resolve("src/p/G.groovy");
        Process mkfifo =
                new ProcessBuilder("mkfifo", groovy.toString()).inheritIO().start();
        assertThat(mkfifo.waitFor()).isZero();

        Path out = dir.resolve("out");
        Path report = out.resolve("compile-graph.jsonl");
        Map<String, Object> params = J.obj(
                "exec", "e1",
                "cwd", member.toString(),
                "inputs",
                        J.list(
                                J.obj("role", "source", "path", java.toString()),
                                J.obj("role", Langs.ROLE_CLASSES, "path", groovyClasses.toString()),
                                J.obj("role", LangFacts.ROLE_SOURCE, "path", groovy.toString())),
                "outputs",
                        J.list(
                                J.obj(
                                        "name",
                                        "classes",
                                        "path",
                                        out.resolve("classes").toString(),
                                        "kind",
                                        "dir"),
                                GraphFacts.output(report.toString())));
        Rpc rpc = new Rpc(
                InputStream.nullInputStream(),
                new ByteArrayOutputStream(),
                new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8));
        PackWorkerMain worker = new PackWorkerMain(rpc, PackWorkerMain.POOL_JAVAC);
        PackWorkerMain.Exec x = new PackWorkerMain.Exec(rpc, "e1", params);
        GraphFacts.install();

        ExecutorService pool = Executors.newFixedThreadPool(2);
        try {
            Future<PackWorkerMain.Outcome> compile = pool.submit(() -> worker.compile(x, J.obj("op", "compile")));
            // Opening the pipe's write end returns when the worker has opened it to read: javac
            // is done and its facts written, the Groovy facts not yet.
            Future<OutputStream> held = pool.submit(() -> Files.newOutputStream(groovy));
            OutputStream w;
            try {
                w = held.get(120, TimeUnit.SECONDS);
            } catch (Exception e) {
                try (InputStream release = Files.newInputStream(groovy)) {
                    release.readAllBytes(); // let a writer stuck on the pipe go
                }
                throw new AssertionError("the compile never read the Groovy source: " + compile, e);
            }
            assertThat(report)
                    .as("the report while the Groovy facts are read: javac's facts alone must not be published")
                    .doesNotExist();
            try (w) {
                w.write("package p\n\nclass G {\n  static int g() { 1 }\n}\n".getBytes(StandardCharsets.UTF_8));
            }
            PackWorkerMain.Outcome o = compile.get(120, TimeUnit.SECONDS);
            assertThat(o.status()).isEqualTo("succeeded");
        } finally {
            pool.shutdownNow();
        }
        List<String> lines = Files.readAllLines(report, StandardCharsets.UTF_8);
        assertThat(lines).hasSize(2);
        assertThat(lines.get(0)).startsWith("{\"unit\":\"src/p/A.java\"");
        assertThat(lines.get(1)).startsWith("{\"unit\":\"src/p/G.groovy\"");
        assertThat(GraphFacts.part(report)).doesNotExist();
    }

    /** A [java.multi-release] entry's sources have their facts in the main compile's report, after its own. */
    @Test
    void aVersionedCompilesFactsJoinTheReport(@TempDir Path dir) throws Exception {
        Path member = dir.resolve("m");
        Path main = member.resolve("src/p/A.java");
        Path versioned = member.resolve("src11/p/A.java");
        for (Path p : List.of(main, versioned)) {
            Files.createDirectories(p.getParent());
            Files.writeString(p, "package p;\n\npublic class A {\n    int n() { return 1; }\n}\n");
        }
        Path out = dir.resolve("out");
        Path report = out.resolve("compile-graph.jsonl");
        Map<String, Object> params = J.obj(
                "exec", "e1",
                "cwd", member.toString(),
                "inputs",
                        J.list(
                                J.obj("role", "source", "path", main.toString()),
                                J.obj("role", MemberActions.versionsRole(11), "path", versioned.toString())),
                "outputs",
                        J.list(
                                J.obj(
                                        "name",
                                        "classes",
                                        "path",
                                        out.resolve("classes").toString(),
                                        "kind",
                                        "dir"),
                                GraphFacts.output(report.toString())));
        Rpc rpc = new Rpc(
                InputStream.nullInputStream(),
                new ByteArrayOutputStream(),
                new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8));
        PackWorkerMain worker = new PackWorkerMain(rpc, PackWorkerMain.POOL_JAVAC);
        GraphFacts.install();
        PackWorkerMain.Outcome o = worker.compile(
                new PackWorkerMain.Exec(rpc, "e1", params),
                J.obj("op", "compile", "versions", J.list(J.obj("release", 11, "compileRelease", 11))));
        assertThat(o.status()).isEqualTo("succeeded");
        assertThat(out.resolve("classes/META-INF/versions/11/p/A.class")).exists();
        List<String> lines = Files.readAllLines(report, StandardCharsets.UTF_8);
        assertThat(lines).hasSize(2);
        assertThat(lines.get(0)).startsWith("{\"unit\":\"src/p/A.java\"");
        assertThat(lines.get(1)).startsWith("{\"unit\":\"src11/p/A.java\"");
    }

    /** {@code p.G}, as groovyc writes it from G.groovy: {@code static int g()}. */
    private static byte[] groovyClass() {
        ClassWriter cw = new ClassWriter(ClassWriter.COMPUTE_FRAMES | ClassWriter.COMPUTE_MAXS);
        cw.visit(Opcodes.V17, Opcodes.ACC_PUBLIC, "p/G", null, "java/lang/Object", null);
        cw.visitSource("G.groovy", null);
        MethodVisitor init = cw.visitMethod(Opcodes.ACC_PUBLIC, "<init>", "()V", null, null);
        init.visitCode();
        init.visitVarInsn(Opcodes.ALOAD, 0);
        init.visitMethodInsn(Opcodes.INVOKESPECIAL, "java/lang/Object", "<init>", "()V", false);
        init.visitInsn(Opcodes.RETURN);
        init.visitMaxs(0, 0);
        init.visitEnd();
        MethodVisitor mv = cw.visitMethod(Opcodes.ACC_PUBLIC | Opcodes.ACC_STATIC, "g", "()I", null, null);
        mv.visitCode();
        mv.visitInsn(Opcodes.ICONST_1);
        mv.visitInsn(Opcodes.IRETURN);
        mv.visitMaxs(0, 0);
        mv.visitEnd();
        cw.visitEnd();
        return cw.toByteArray();
    }
}
