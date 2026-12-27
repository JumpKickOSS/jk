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

    /** A method, by the class an instruction or a class names it in. */
    record Member(String owner, String name, String desc) {}

    /**
     * A class's shape, as far as ids, overrides and constants need it; {@code forwards} are the
     * methods its compiler wrote to pass a call on ({@link LangForwards}).
     */
    record Shape(
            String name,
            int access,
            @Nullable String superName,
            List<String> interfaces,
            List<MethodNode> methods,
            List<FieldNode> fields,
            Map<String, Member> forwards,
            String[] origin) {

        boolean isInterface() {
            return (access & Opcodes.ACC_INTERFACE) != 0;
        }

        /** The method of this name and descriptor the class itself holds. */
        @Nullable
        MethodNode method(String name, String desc) {
            for (MethodNode m : methods) if (m.name.equals(name) && m.desc.equals(desc)) return m;
            return null;
        }
    }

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

    /** Whether {@code s} was compiled from a source of the workspace: neither a library's class nor the JDK's. */
    boolean compiled(Shape s) {
        return s.origin()[0].isEmpty();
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
        ClassReader cr = new ClassReader(in);
        cr.accept(cn, ClassReader.SKIP_CODE | ClassReader.SKIP_DEBUG | ClassReader.SKIP_FRAMES);
        learn(cn);
        Map<String, Member> forwards = Map.of();
        if ((cn.access & Opcodes.ACC_INTERFACE) == 0
                && (cn.interfaces.contains("groovy/lang/GroovyObject")
                        || !cn.interfaces.isEmpty() && LangFacts.kotlinKind(cn) == 1
                        || cn.superName != null && groovy(cn))) {
            ClassNode code = new ClassNode();
            cr.accept(code, ClassReader.SKIP_FRAMES);
            forwards = LangForwards.of(code);
        }
        return new Shape(cn.name, cn.access, cn.superName, cn.interfaces, cn.methods, cn.fields, forwards, origin);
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

    /** Whether Groovy compiled the class: it gives each a metaclass of its own. */
    private static boolean groovy(ClassNode cn) {
        for (MethodNode m : cn.methods) if (m.name.equals("$getStaticMetaClass")) return true;
        return false;
    }

    // ---- where a member is declared ------------------------------------------------------------

    /**
     * The method a call of {@code name} on class {@code owner} is of. A compiler names the
     * receiver's class, whichever class or interface declares the method, so this is the JVM's
     * lookup (JVMS 5.4.3.3): the class, its superclasses, then the most specific interface. What a
     * compiler wrote is followed to what the source has: a bridge to the method it stands for, a
     * forwarding method to its target. A method found nowhere stays {@code owner}'s.
     */
    Member declared(String owner, String name, String desc) {
        return declared.computeIfAbsent(new Member(owner, name, desc), this::follow);
    }

    private final Map<Member, Member> declared = new HashMap<>();

    private Member follow(Member called) {
        Member m = LangForwards.unheld(called);
        for (int hops = 0; hops < 10; hops++) {
            Member at = lookup(m);
            if (at == null) return m;
            Shape s = shape(at.owner());
            Member to = s == null ? null : s.forwards().get(at.name() + at.desc());
            if (to == null) return at;
            m = to;
        }
        return m;
    }

    private @Nullable Member lookup(Member m) {
        List<Shape> found = new ArrayList<>(); // the interfaces that declare it
        List<Shape> lineage = lineage(m.owner(), true);
        for (Shape s : lineage) {
            MethodNode mn = s.method(m.name(), m.desc());
            if (mn == null) continue;
            if ((mn.access & Opcodes.ACC_BRIDGE) != 0) {
                String real = bridged(s, mn);
                if (real != null) return new Member(s.name(), m.name(), real);
                continue; // it makes an inherited method visible, or stands for one of another name
            }
            if (!s.isInterface() || s.name().equals(m.owner())) return new Member(s.name(), m.name(), m.desc());
            if ((mn.access & (Opcodes.ACC_STATIC | Opcodes.ACC_PRIVATE)) == 0) found.add(s);
        }
        Shape best = null;
        for (Shape s : found) {
            if (best == null || supertypes(s.name()).contains(best)) best = s;
        }
        return best == null ? null : new Member(best.name(), m.name(), m.desc());
    }

    /** The descriptor of the method bridge {@code b} of {@code s} stands for; null when none of its name does. */
    private @Nullable String bridged(Shape s, MethodNode b) {
        Type[] wide = Type.getArgumentTypes(b.desc);
        for (MethodNode m : s.methods()) {
            if (!m.name.equals(b.name) || (m.access & Opcodes.ACC_SYNTHETIC) != 0) continue;
            Type[] own = Type.getArgumentTypes(m.desc);
            boolean fits = own.length == wide.length;
            for (int i = 0; i < own.length && fits; i++) fits = narrows(own[i], wide[i]);
            if (fits) return m.desc;
        }
        return null;
    }

    private boolean narrows(Type t, Type to) {
        if (t.equals(to)) return true;
        if (to.getSort() != Type.OBJECT || t.getSort() < Type.ARRAY) return false;
        if (to.getInternalName().equals("java/lang/Object")) return true;
        if (t.getSort() != Type.OBJECT) return false;
        for (Shape s : supertypes(t.getInternalName())) if (s.name().equals(to.getInternalName())) return true;
        return false;
    }

    /** The class or interface that declares the field an instruction names in {@code owner} (JVMS 5.4.3.2). */
    String fieldOwner(String owner, String name) {
        String at = fieldAt(owner, name);
        return at == null ? owner : at;
    }

    private @Nullable String fieldAt(String owner, String name) {
        for (String c = owner; c != null; ) {
            Shape s = shape(c);
            if (s == null) return null;
            for (FieldNode f : s.fields()) if (f.name.equals(name)) return c;
            for (String i : s.interfaces()) {
                String at = fieldAt(i, name);
                if (at != null) return at;
            }
            c = s.superName();
        }
        return null;
    }

    /** {@code name}, its superclasses ({@code Object} when {@code root}), then every interface of theirs. */
    List<Shape> lineage(String name, boolean root) {
        List<Shape> out = new ArrayList<>();
        for (String c = name; c != null && (root || !c.equals("java/lang/Object")); ) {
            Shape s = shape(c);
            if (s == null) break;
            out.add(s);
            c = s.superName();
        }
        for (Shape s : supertypes(name)) if (s.isInterface() && !out.contains(s)) out.add(s);
        return out;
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

    /** The graph id of the method a call of {@code name} on {@code owner} is of ({@link #declared}). */
    @Nullable
    String calledId(String owner, String name, String desc) {
        Member m = declared(owner, name, desc);
        return methodId(m.owner(), m.name(), m.desc());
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
