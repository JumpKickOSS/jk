// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.pack.LangClasses.Shape;
import cc.jumpkick.pack.LangSource.Tok;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.objectweb.asm.Handle;
import org.objectweb.asm.Opcodes;
import org.objectweb.asm.Type;
import org.objectweb.asm.tree.AbstractInsnNode;
import org.objectweb.asm.tree.ClassNode;
import org.objectweb.asm.tree.FieldInsnNode;
import org.objectweb.asm.tree.InvokeDynamicInsnNode;
import org.objectweb.asm.tree.LdcInsnNode;
import org.objectweb.asm.tree.LineNumberNode;
import org.objectweb.asm.tree.MethodInsnNode;
import org.objectweb.asm.tree.MethodNode;
import org.objectweb.asm.tree.TypeInsnNode;

/**
 * The references in a Kotlin or Groovy source's compiled code, for {@link LangFacts}: each call,
 * field access, type check and class literal an instruction makes, placed at the name's token on
 * the instruction's line; Groovy's dynamic calls graded, or left as name mentions for the linker.
 */
final class LangCodeRefs {

    /** Owners whose members only a compiler calls. */
    private static final List<String> COMPILER_OWNERS = List.of(
            "kotlin/jvm/internal/",
            "org/codehaus/groovy/runtime/",
            "org/codehaus/groovy/vmplugin/",
            "groovy/lang/GroovyObject",
            "groovy/lang/MetaClass",
            "org/codehaus/groovy/reflection/");

    private static final Pattern LAMBDA = Pattern.compile("^lambda\\$(.+?)\\$\\d+$|^(.+?)\\$lambda\\$\\d+$");

    private final LangSource src;
    private final LangClasses cls;

    LangCodeRefs(LangSource src, LangClasses cls) {
        this.src = src;
        this.cls = cls;
    }

    /** Every reference in a class's code; {@code holder} for a local class's code (else each method's own). */
    void code(ClassNode cn, @Nullable String holder) {
        for (MethodNode m : cn.methods) {
            if (m.instructions.size() == 0) continue;
            String from = holder != null ? holder : holderOf(cn, m);
            int line = -1;
            ArrayDeque<Type> classes = new ArrayDeque<>(); // class literals pushed, for Groovy's static receivers
            for (AbstractInsnNode in : m.instructions) {
                if (in instanceof LineNumberNode ln) {
                    line = ln.line;
                    continue;
                }
                if (line < 1 || line > src.lines()) continue; // an inlined body (SMAP lines past the file)
                try {
                    insn(cn, m, in, line, from, classes);
                } catch (RuntimeException skipped) {
                    // one instruction we cannot read gives no fact
                }
                if (in instanceof LdcInsnNode ldc && ldc.cst instanceof Type ty) classes.push(ty);
            }
        }
    }

    /** The declaration a method's code belongs to: itself, or for a lambda or default-arguments body its function. */
    private @Nullable String holderOf(ClassNode cn, MethodNode m) {
        if (m.name.equals("<clinit>")) {
            return LangFacts.kotlinKind(cn) == 2 ? null : cls.typeId(cn.name);
        }
        String name = m.name;
        if ((m.access & Opcodes.ACC_SYNTHETIC) != 0 || name.contains("$")) {
            Matcher l = LAMBDA.matcher(name);
            String base = null;
            if (l.matches()) base = l.group(1) != null ? l.group(1) : l.group(2);
            else if (name.endsWith("$default")) base = name.substring(0, name.length() - "$default".length());
            if (base != null) {
                for (MethodNode o : cn.methods) {
                    if (o.name.equals(base) && (o.access & Opcodes.ACC_SYNTHETIC) == 0)
                        return cls.methodId(cn.name, o.name, o.desc);
                }
            }
            return LangFacts.kotlinKind(cn) == 2 ? null : cls.typeId(cn.name);
        }
        return cls.methodId(cn.name, m.name, m.desc);
    }

    private void insn(
            ClassNode cn,
            MethodNode m,
            AbstractInsnNode in,
            int line,
            @Nullable String from,
            ArrayDeque<Type> classes) {
        if (in instanceof MethodInsnNode mi) {
            if (compilerOwner(mi.owner) || mi.owner.startsWith("[")) return;
            if (mi.name.equals("<init>")) {
                if (mi.owner.equals("java/lang/Object")) return;
                String simple = cls.simpleName(mi.owner);
                Tok t = take(line, simple);
                if (t == null) return;
                String to = cls.methodId(mi.owner, "<init>", mi.desc);
                String type = cls.typeId(mi.owner);
                String span = src.span(t.start(), t.end());
                boolean superCall = m.name.equals("<init>")
                        && mi.getOpcode() == Opcodes.INVOKESPECIAL
                        && (mi.owner.equals(cn.superName) || mi.owner.equals(cn.name));
                if (type != null && !superCall) src.ref(from, type, "type", span, null, null);
                if (to != null) src.ref(from, to, "call", span, null, null);
                return;
            }
            Tok t = take(line, spelled(mi.name));
            String prop = null;
            if (t == null) {
                prop = LangFacts.propertyOf(mi.name);
                if (prop != null) t = take(line, prop);
            }
            if (t == null) return;
            String to = cls.methodId(mi.owner, mi.name, mi.desc);
            if (to != null) src.ref(from, to, "call", src.span(t.start(), t.end()), null, null);
            if (prop != null) {
                // a property used by its name: also a use of the property (renamed with it)
                String f = propertySymbol(mi.owner, prop);
                if (f != null)
                    src.ref(
                            from,
                            f,
                            mi.name.startsWith("set") ? "write" : "read",
                            src.span(t.start(), t.end()),
                            null,
                            null);
            }
            return;
        }
        if (in instanceof FieldInsnNode fi) {
            if (compilerOwner(fi.owner)) return;
            if (fi.name.equals("INSTANCE") || fi.name.equals("Companion")) {
                String objName = fi.name.equals("INSTANCE") ? fi.owner : fi.owner;
                Tok t = take(line, cls.simpleName(objName));
                String to = cls.typeId(objName);
                if (t != null && to != null) src.ref(from, to, "type", src.span(t.start(), t.end()), null, null);
                return;
            }
            if (fi.name.contains("$")) return;
            Tok t = take(line, fi.name);
            if (t == null) return;
            String to = cls.fieldId(fi.owner, fi.name);
            boolean write = fi.getOpcode() == Opcodes.PUTFIELD || fi.getOpcode() == Opcodes.PUTSTATIC;
            if (to != null) src.ref(from, to, write ? "write" : "read", src.span(t.start(), t.end()), null, null);
            return;
        }
        if (in instanceof TypeInsnNode ti
                && (ti.getOpcode() == Opcodes.CHECKCAST || ti.getOpcode() == Opcodes.INSTANCEOF)) {
            String type = ti.desc.startsWith("[")
                    ? Type.getType(ti.desc).getElementType().getInternalName()
                    : ti.desc;
            if (type.equals("java/lang/Object") || compilerOwner(type)) return;
            Tok t = takeType(line, cls.simpleName(type));
            String to = cls.typeId(type);
            if (t != null && to != null) src.ref(from, to, "type", src.span(t.start(), t.end()), null, null);
            return;
        }
        if (in instanceof LdcInsnNode ldc && ldc.cst instanceof Type ty && ty.getSort() == Type.OBJECT) {
            Tok t = takeType(line, cls.simpleName(ty.getInternalName()));
            String to = cls.typeId(ty.getInternalName());
            if (t != null && to != null) src.ref(from, to, "type", src.span(t.start(), t.end()), null, null);
            return;
        }
        if (in instanceof InvokeDynamicInsnNode indy) indy(indy, line, from, classes);
    }

    private void indy(InvokeDynamicInsnNode indy, int line, @Nullable String from, ArrayDeque<Type> classes) {
        Handle bsm = indy.bsm;
        if (bsm.getOwner().equals("java/lang/invoke/LambdaMetafactory")
                && indy.bsmArgs.length >= 2
                && indy.bsmArgs[1] instanceof Handle impl) {
            // A method reference (::name); a lambda's own body is read where it is compiled.
            if (impl.getName().startsWith("lambda$")
                    || impl.getName().contains("$lambda")
                    || impl.getName().contains("$")) return;
            Tok t = take(line, impl.getName().equals("<init>") ? cls.simpleName(impl.getOwner()) : impl.getName());
            String to = cls.methodId(impl.getOwner(), impl.getName(), impl.getDesc());
            if (t != null && to != null) src.ref(from, to, "call", src.span(t.start(), t.end()), null, null);
            return;
        }
        if (!bsm.getOwner().startsWith("org/codehaus/groovy/vmplugin/")
                || indy.bsmArgs.length < 1
                || !(indy.bsmArgs[0] instanceof String name)) return;
        Type[] args = Type.getArgumentTypes(indy.desc);
        boolean classReceiver = args.length > 0
                && args[0].getSort() == Type.OBJECT
                && args[0].getInternalName().equals("java/lang/Class");
        // The class literal this call's receiver is (the latest one pushed and not yet taken).
        Type literal = classReceiver ? classes.poll() : null;
        if (!indy.name.equals("invoke") || name.isEmpty()) return;
        Tok t = take(line, name);
        if (t == null) return;
        String span = src.span(t.start(), t.end());
        String owner = null;
        boolean onClass = false;
        if (args.length > 0 && args[0].getSort() == Type.OBJECT) {
            String recv = args[0].getInternalName();
            if (literal != null && literal.getSort() == Type.OBJECT) {
                owner = literal.getInternalName();
                onClass = true;
            } else if (!recv.equals("java/lang/Object") && !recv.equals("java/lang/Class")) {
                owner = recv;
            }
        }
        int arity = Math.max(0, args.length - 1);
        List<String> found = new ArrayList<>();
        if (owner != null) {
            List<Shape> chain = new ArrayList<>();
            Shape os = cls.shape(owner);
            if (os != null) chain.add(os);
            chain.addAll(cls.supertypes(owner));
            Set<String> seen = new HashSet<>();
            for (Shape s : chain) {
                for (MethodNode mn : s.methods()) {
                    if (!mn.name.equals(name) || (mn.access & Opcodes.ACC_SYNTHETIC) != 0) continue;
                    if (onClass && (mn.access & Opcodes.ACC_STATIC) == 0) continue;
                    if (Type.getArgumentTypes(mn.desc).length != arity) continue;
                    if (!seen.add(mn.desc)) continue;
                    String id = cls.methodId(s.name(), mn.name, mn.desc);
                    if (id != null) found.add(id);
                }
            }
        }
        if (found.isEmpty()) {
            // No receiver the compiler knew: a name for the linker to grade.
            src.dynamicCall(from, name, span);
            return;
        }
        String grade = found.size() == 1 ? "inferred" : "ambiguous";
        for (String to : found) src.ref(from, to, "call", span, "dynamic", grade);
    }

    private static String spelled(String name) {
        int d = name.indexOf('$');
        return d > 0 ? name.substring(0, d) : name;
    }

    private @Nullable String propertySymbol(String owner, String prop) {
        // A property declared in this compile's sources (a Kotlin or Groovy class): its field id.
        return cls.fieldId(owner, prop);
    }

    private static boolean compilerOwner(String owner) {
        for (String c : COMPILER_OWNERS) if (owner.startsWith(c)) return true;
        return false;
    }

    /** The next token spelling {@code name} on {@code line} (or the line after or before). */
    private @Nullable Tok take(int line, String name) {
        for (int l : new int[] {line, line + 1, line + 2, line - 1}) {
            Tok t = takeOn(l, name);
            if (t != null) return t;
        }
        return null;
    }

    private @Nullable Tok takeOn(int line, String name) {
        List<Tok> on = src.byLine.get(line);
        if (on == null) return null;
        List<Tok> hits = new ArrayList<>();
        for (Tok t : on) {
            if (t.text().equals(name) && !src.claimed.contains(t)) hits.add(t);
        }
        if (hits.isEmpty()) return null;
        String key = line + "\0" + name;
        int i = src.cursor.getOrDefault(key, 0);
        src.cursor.put(key, i + 1);
        return hits.get(Math.min(i, hits.size() - 1));
    }

    /** A type's name on a line (a cast, a check, a class literal): not the cursor of calls. */
    private @Nullable Tok takeType(int line, String name) {
        for (int l : new int[] {line, line + 1, line - 1}) {
            List<Tok> on = src.byLine.get(l);
            if (on == null) continue;
            for (Tok t : on) if (t.text().equals(name) && !src.claimed.contains(t)) return t;
        }
        return null;
    }
}
