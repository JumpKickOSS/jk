// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.PathUtil;
import java.io.IOException;
import java.io.InputStream;
import java.net.URI;
import java.nio.file.FileSystem;
import java.nio.file.FileSystems;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collection;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.jar.JarFile;
import java.util.zip.ZipEntry;
import org.jspecify.annotations.Nullable;
import org.objectweb.asm.ClassReader;
import org.objectweb.asm.Opcodes;
import org.objectweb.asm.Type;
import org.objectweb.asm.tree.ClassNode;
import org.objectweb.asm.tree.FieldNode;
import org.objectweb.asm.tree.InnerClassNode;
import org.objectweb.asm.tree.MethodNode;

/**
 * The classes of a Kotlin or Groovy compile and of its classpath, read on demand by internal name,
 * and the graph ids {@link LangFacts} names their types and members by (as javac names them).
 */
final class LangClasses implements AutoCloseable {

    /** A class's shape, as far as ids, overrides and constants need it. */
    record Shape(
            String name,
            int access,
            @Nullable String superName,
            List<String> interfaces,
            List<MethodNode> methods,
            List<FieldNode> fields,
            String[] origin) {}

    private final List<Path> dirs = new ArrayList<>();
    private final List<JarFile> jars = new ArrayList<>();
    private final Map<JarFile, Path> jarPaths = new HashMap<>();
    private final Set<Path> libraries = new HashSet<>();
    private final Map<String, @Nullable Shape> shapes = new HashMap<>(); // one compile, one thread
    private final Map<String, String[]> inner = new HashMap<>(); // name -> {outer or "", simple}
    private @Nullable FileSystem jrt;

    LangClasses(List<Path> own, List<Path> lookup, Collection<Path> libs) {
        for (Path p : libs) libraries.add(p.toAbsolutePath().normalize());
        List<Path> all = new ArrayList<>(own);
        all.addAll(lookup);
        for (Path p : all) {
            Path abs = p.toAbsolutePath().normalize();
            if (Files.isDirectory(abs)) {
                if (!dirs.contains(abs)) dirs.add(abs);
            } else if (Files.isRegularFile(abs) && abs.toString().endsWith(".jar")) {
                try {
                    JarFile jf = new JarFile(abs.toFile());
                    jars.add(jf);
                    jarPaths.put(jf, abs);
                } catch (IOException unreadable) {
                    // not a jar we can read
                }
            }
        }
    }

    /** Takes what a class says about nesting (its InnerClasses entries). */
    void learn(ClassNode cn) {
        for (InnerClassNode ic : cn.innerClasses) {
            inner.putIfAbsent(
                    ic.name,
                    new String[] {ic.outerName == null ? "" : ic.outerName, ic.innerName == null ? "" : ic.innerName});
        }
    }

    @Nullable
    Shape shape(String name) {
        if (shapes.containsKey(name)) return shapes.get(name);
        Shape s = null;
        try {
            s = read(name);
        } catch (IOException | RuntimeException unreadable) {
            s = null;
        }
        shapes.put(name, s);
        return s;
    }

    private @Nullable Shape read(String name) throws IOException {
        String file = name + ".class";
        for (Path d : dirs) {
            Path f = d.resolve(file);
            if (Files.isRegularFile(f)) {
                try (InputStream in = Files.newInputStream(f)) {
                    return shapeOf(in, new String[] {"", "", ""});
                }
            }
        }
        for (JarFile jf : jars) {
            ZipEntry e = jf.getEntry(file);
            if (e == null) continue;
            Path jar = jarPaths.get(jf);
            String[] origin =
                    jar != null && libraries.contains(jar) ? GraphFacts.Artifacts.of(jar) : new String[] {"", "", ""};
            try (InputStream in = jf.getInputStream(e)) {
                return shapeOf(in, origin);
            }
        }
        FileSystem fs = jrt();
        if (fs != null) {
            int slash = name.lastIndexOf('/');
            if (slash > 0) {
                Path pkg = fs.getPath("/packages", name.substring(0, slash).replace('/', '.'));
                if (Files.isDirectory(pkg)) {
                    List<String> modules = new ArrayList<>();
                    PathUtil.forEachChild(
                            pkg, (mod, attrs) -> modules.add(mod.getFileName().toString()));
                    for (String module : modules) {
                        Path f = fs.getPath("/modules", module, file);
                        if (Files.isRegularFile(f)) {
                            try (InputStream in = Files.newInputStream(f)) {
                                return shapeOf(in, new String[] {"jdk", module, ""});
                            }
                        }
                    }
                }
            }
        }
        return null;
    }

    private @Nullable FileSystem jrt() {
        if (jrt == null) {
            try {
                jrt = FileSystems.getFileSystem(URI.create("jrt:/"));
            } catch (RuntimeException e) {
                return null;
            }
        }
        return jrt;
    }

    private Shape shapeOf(InputStream in, String[] origin) throws IOException {
        ClassNode cn = new ClassNode();
        new ClassReader(in).accept(cn, ClassReader.SKIP_CODE | ClassReader.SKIP_DEBUG | ClassReader.SKIP_FRAMES);
        learn(cn);
        return new Shape(cn.name, cn.access, cn.superName, cn.interfaces, cn.methods, cn.fields, origin);
    }

    /** {outer, simple} when {@code name} is a nested class, {"" , ""} when local or anonymous, else null. */
    String @Nullable [] nesting(String name) {
        String[] n = inner.get(name);
        if (n == null && !shapes.containsKey(name) && name.indexOf('$') > 0) {
            shape(name);
            n = inner.get(name);
        }
        return n;
    }

    // ---- ids ---------------------------------------------------------------------------------

    private final Map<String, @Nullable String> typeIds = new HashMap<>();

    /** The graph id of class {@code name}; null for a local or anonymous class. */
    @Nullable
    String typeId(String name) {
        if (typeIds.containsKey(name)) return typeIds.get(name);
        String id = buildTypeId(name, 0);
        typeIds.put(name, id);
        return id;
    }

    private @Nullable String buildTypeId(String name, int depth) {
        if (depth > 20) return null;
        String[] n = nesting(name);
        if (n != null && !n[1].isEmpty() && !n[0].isEmpty()) {
            String outer = buildTypeId(n[0], depth + 1);
            return outer == null ? null : outer + GraphFacts.name(n[1]) + "#";
        }
        if (n != null) return null; // local or anonymous
        int slash = name.lastIndexOf('/');
        String pkg = slash < 0 ? "" : name.substring(0, slash).replace('/', '.');
        String simple = name.substring(slash + 1);
        Shape s = shape(name);
        String[] o = s == null ? new String[] {"", "", ""} : s.origin();
        return "java " + GraphFacts.field(o[0]) + " " + GraphFacts.field(o[1]) + " " + GraphFacts.field(o[2]) + " "
                + GraphFacts.namespaces(pkg) + GraphFacts.name(simple) + "#";
    }

    @Nullable
    String methodId(String owner, String name, String desc) {
        String head = typeId(owner);
        if (head == null) return null;
        String dis = disambiguator(owner, name, desc);
        return head + GraphFacts.name(name) + "(" + (dis.isEmpty() ? "" : GraphFacts.name(dis)) + ").";
    }

    @Nullable
    String fieldId(String owner, String name) {
        String head = typeId(owner);
        return head == null ? null : head + GraphFacts.name(name) + ".";
    }

    /** As {@link GraphFacts}: erased parameter types, simple unless an overload would read the same. */
    String disambiguator(String owner, String name, String desc) {
        String simple = params(desc, false);
        Shape s = shape(owner);
        if (s != null) {
            for (MethodNode m : s.methods()) {
                if (!m.name.equals(name) || m.desc.equals(desc)) continue;
                if ((m.access & (Opcodes.ACC_SYNTHETIC | Opcodes.ACC_BRIDGE)) != 0) continue;
                if (params(m.desc, false).equals(simple)) return params(desc, true);
            }
        }
        return simple;
    }

    String params(String desc, boolean qualified) {
        StringBuilder b = new StringBuilder();
        for (Type t : Type.getArgumentTypes(desc)) {
            if (b.length() > 0) b.append(',');
            b.append(typeName(t, qualified));
        }
        return b.toString();
    }

    private String typeName(Type t, boolean qualified) {
        if (t.getSort() == Type.ARRAY) {
            return typeName(t.getElementType(), qualified) + "[]".repeat(t.getDimensions());
        }
        if (t.getSort() != Type.OBJECT) return t.getClassName();
        String name = t.getInternalName();
        String simple = nestedName(name);
        if (!qualified) return simple;
        String top = topLevel(name);
        int slash = top.lastIndexOf('/');
        String pkg = slash < 0 ? "" : top.substring(0, slash).replace('/', '.') + ".";
        return pkg + simple;
    }

    /** "Outer.Inner" for a nested class, the simple name for a top-level one. */
    String nestedName(String name) {
        String[] n = nesting(name);
        if (n != null && !n[0].isEmpty() && !n[1].isEmpty()) return nestedName(n[0]) + "." + n[1];
        if (n != null && !n[1].isEmpty()) return n[1];
        return name.substring(name.lastIndexOf('/') + 1);
    }

    /** The simple name a source spells for class {@code name}. */
    String simpleName(String name) {
        String[] n = nesting(name);
        if (n != null && !n[1].isEmpty()) return n[1];
        String s = name.substring(name.lastIndexOf('/') + 1);
        int d = s.lastIndexOf('$');
        return d >= 0 && d + 1 < s.length() ? s.substring(d + 1) : s;
    }

    private String topLevel(String name) {
        String[] n = nesting(name);
        return n != null && !n[0].isEmpty() ? topLevel(n[0]) : name;
    }

    /** Every supertype of {@code name}, transitively, nearest first; not Object. */
    List<Shape> supertypes(String name) {
        List<Shape> out = new ArrayList<>();
        Set<String> seen = new HashSet<>();
        ArrayDeque<String> todo = new ArrayDeque<>();
        Shape s = shape(name);
        if (s == null) return out;
        if (s.superName() != null) todo.add(s.superName());
        todo.addAll(s.interfaces());
        while (!todo.isEmpty()) {
            String t = todo.poll();
            if (t.equals("java/lang/Object") || !seen.add(t)) continue;
            Shape st = shape(t);
            if (st == null) continue;
            out.add(st);
            if (st.superName() != null) todo.add(st.superName());
            todo.addAll(st.interfaces());
        }
        return out;
    }

    @Override
    public void close() {
        for (JarFile jf : jars) {
            try {
                jf.close();
            } catch (IOException ignored) {
                // closing
            }
        }
    }
}
