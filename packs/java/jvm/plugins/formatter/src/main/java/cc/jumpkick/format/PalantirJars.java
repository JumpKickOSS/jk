// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.format;

import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.DeterministicZip;
import cc.jumpkick.host.HostTemp;
import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.IOException;
import java.io.InputStream;
import java.io.UncheckedIOException;
import java.lang.classfile.ClassFile;
import java.lang.classfile.ClassModel;
import java.lang.classfile.ClassTransform;
import java.lang.classfile.CodeBuilder;
import java.lang.classfile.CodeElement;
import java.lang.classfile.constantpool.MemberRefEntry;
import java.lang.classfile.constantpool.PoolEntry;
import java.lang.classfile.instruction.FieldInstruction;
import java.lang.classfile.instruction.InvokeInstruction;
import java.lang.constant.ConstantDescs;
import java.lang.constant.MethodTypeDesc;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashSet;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.jar.JarEntry;
import java.util.jar.JarInputStream;
import java.util.jar.JarOutputStream;
import org.jspecify.annotations.Nullable;

/**
 * palantir-java-format on a javac without an end position table. JDK 27 took the table out of its
 * compiler ({@code JCCompilationUnit.endPositions}): a tree now knows its own end. The newest
 * palantir-java-format (2.103.0) still asks the table, so on such a JDK every Java file failed with
 * a {@code NoSuchFieldError}. Here its calls are turned into the tree's own, in a copy of its jar;
 * a javac that has the table gets the jar as it is. Delete this once a release asks the tree.
 */
final class PalantirJars {

    private static final String UNIT = "com/sun/tools/javac/tree/JCTree$JCCompilationUnit";
    private static final String TABLE = "endPositions";
    private static final String END = "getEndPosition";
    private static final String END_BY_TABLE = "(Lcom/sun/tools/javac/tree/EndPosTable;)I";
    private static final MethodTypeDesc END_OF_ITSELF = MethodTypeDesc.of(ConstantDescs.CD_int);

    /** The copies this process made, by the jar they were made from: each pool thread asks. */
    private static final Map<File, File> COPIES = new ConcurrentHashMap<>();

    private PalantirJars() {}

    /** {@code jars} as this JVM's javac can run them; a copy is kept in {@code dir}, or a temp folder. */
    static Set<File> forThisJavac(Set<File> jars, @Nullable Path dir) {
        if (hasTable()) return jars;
        Set<File> out = new LinkedHashSet<>();
        for (File jar : jars) {
            boolean palantir = jar.getName().startsWith("palantir-java-format-");
            out.add(palantir ? COPIES.computeIfAbsent(jar, j -> copy(j, dir)) : jar);
        }
        return out;
    }

    private static boolean hasTable() {
        try {
            Class.forName(UNIT.replace('/', '.'), false, ClassLoader.getSystemClassLoader())
                    .getDeclaredField(TABLE);
            return true;
        } catch (NoSuchFieldException e) {
            return false;
        } catch (ClassNotFoundException e) {
            return true; // no javac at all: the formatter's own error says so
        }
    }

    private static File copy(File jar, @Nullable Path dir) {
        try {
            Path home = dir != null ? dir : HostTemp.directory("jk-palantir-");
            Path copy = home.resolve(jar.getName().replaceFirst("\\.jar$", "-own-ends.jar"));
            AtomicWrites.replaceIfChanged(copy, rewriteJar(jar));
            return copy.toFile();
        } catch (IOException e) {
            throw new UncheckedIOException("could not adapt " + jar + " to this JDK's compiler", e);
        }
    }

    private static byte[] rewriteJar(File jar) throws IOException {
        var bytes = new ByteArrayOutputStream();
        try (InputStream file = Files.newInputStream(jar.toPath());
                var in = new JarInputStream(file);
                var out = new JarOutputStream(bytes)) {
            for (JarEntry e = in.getNextJarEntry(); e != null; e = in.getNextJarEntry()) {
                byte[] body = in.readAllBytes();
                boolean code = e.getName().endsWith(".class");
                DeterministicZip.PINNED.writeEntry(out, e.getName(), code ? rewrite(body) : body);
            }
        }
        return bytes.toByteArray();
    }

    /** {@code body} with each end asked of the tree itself; the same bytes when it asks no table. */
    static byte[] rewrite(byte[] body) {
        ClassModel cm = ClassFile.of().parse(body);
        boolean asks = false;
        for (PoolEntry e : cm.constantPool()) {
            asks |= e instanceof MemberRefEntry m
                    && (isTable(m.owner().asInternalName(), m.name().stringValue())
                            || isEndByTable(m.name().stringValue(), m.type().stringValue()));
        }
        if (!asks) return body;
        return ClassFile.of().transformClass(cm, ClassTransform.transformingMethodBodies(PalantirJars::ownEnd));
    }

    private static void ownEnd(CodeBuilder code, CodeElement e) {
        switch (e) {
            // The table's place on the stack is held by a null, which the call below drops.
            case FieldInstruction f
            when isTable(f.owner().asInternalName(), f.name().stringValue()) ->
                code.pop().aconst_null();
            case InvokeInstruction i
            when isEndByTable(i.name().stringValue(), i.type().stringValue()) ->
                code.pop().invokevirtual(i.owner().asSymbol(), END, END_OF_ITSELF);
            default -> code.with(e);
        }
    }

    private static boolean isTable(String owner, String field) {
        return owner.equals(UNIT) && field.equals(TABLE);
    }

    private static boolean isEndByTable(String method, String descriptor) {
        return method.equals(END) && descriptor.equals(END_BY_TABLE);
    }
}
