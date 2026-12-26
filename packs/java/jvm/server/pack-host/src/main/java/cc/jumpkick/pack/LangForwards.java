// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.pack.LangClasses.Member;
import java.util.Arrays;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.objectweb.asm.Opcodes;
import org.objectweb.asm.Type;
import org.objectweb.asm.tree.AbstractInsnNode;
import org.objectweb.asm.tree.AnnotationNode;
import org.objectweb.asm.tree.ClassNode;
import org.objectweb.asm.tree.InvokeDynamicInsnNode;
import org.objectweb.asm.tree.LabelNode;
import org.objectweb.asm.tree.LineNumberNode;
import org.objectweb.asm.tree.MethodInsnNode;
import org.objectweb.asm.tree.MethodNode;

/**
 * The methods a class holds and its source does not write: kotlinc's of an interface's default
 * functions and of {@code class C : I by i}, groovyc's of a trait's methods and of a {@code
 * @Delegate} field. Each only passes its call on, so a call of it is a call of what it forwards to.
 */
final class LangForwards {

    private LangForwards() {}

    /** The classes that hold an interface's or a trait's bodies as static methods over the receiver. */
    private static final List<String> HOLDERS = List.of("$DefaultImpls", "$Trait$Helper");

    private static final String GENERATED = "Lgroovy/transform/Generated;";

    private static final String TRAIT_BRIDGE = "Lorg/codehaus/groovy/transform/trait/Traits$TraitBridge;";

    /** The forwarding methods of a class read with its code, by name and descriptor. */
    static Map<String, Member> of(ClassNode cn) {
        boolean kotlin = LangFacts.kotlinKind(cn) == 1;
        int head = -1; // the class's own line: its constructor's
        for (MethodNode m : cn.methods) if (kotlin && m.name.equals("<init>") && head < 0) head = line(m);
        Map<String, Member> out = new HashMap<>();
        for (MethodNode m : cn.methods) {
            if ((m.access & (Opcodes.ACC_STATIC | Opcodes.ACC_SYNTHETIC | Opcodes.ACC_ABSTRACT)) != 0) continue;
            if (m.name.startsWith("<")) continue;
            // Kotlin gives a delegating method no line, and a default's the class's: a function the
            // author wrote has its own, but for one written on the class's line whose body is just
            // the same call.
            int line = line(m);
            if (kotlin ? line >= 0 && line != head : !annotated(m, GENERATED) && !annotated(m, TRAIT_BRIDGE)) continue;
            Member to = target(m);
            if (to != null && !(to.owner().equals(cn.name) && to.desc().equals(m.desc))) out.put(m.name + m.desc, to);
        }
        return out;
    }

    /** The interface's or trait's member a static holder method has the body of; {@code m} itself when it is none. */
    static Member unheld(Member m) {
        for (String h : HOLDERS) {
            if (!m.owner().endsWith(h)) continue;
            Type[] ps = Type.getArgumentTypes(m.desc());
            String owner = m.owner().substring(0, m.owner().length() - h.length());
            if (ps.length == 0 || !ps[0].equals(Type.getObjectType(owner))) return m;
            Type[] rest = Arrays.copyOfRange(ps, 1, ps.length);
            return new Member(owner, m.name(), Type.getMethodDescriptor(Type.getReturnType(m.desc()), rest));
        }
        return m;
    }

    /** What {@code m} calls when all it does is pass its arguments on to a method of its own name. */
    private static @Nullable Member target(MethodNode m) {
        Member to = null;
        for (AbstractInsnNode in : m.instructions) {
            if (in instanceof LabelNode || in instanceof LineNumberNode) continue;
            if (in instanceof MethodInsnNode call) {
                if (to != null || !call.name.equals(m.name)) return null;
                to = unheld(new Member(call.owner, call.name, call.desc));
                continue;
            }
            if (in instanceof InvokeDynamicInsnNode indy) {
                if (indy.name.equals("cast")) continue;
                Type[] ps = Type.getArgumentTypes(indy.desc);
                if (to != null || ps.length == 0 || ps[0].getSort() != Type.OBJECT || indy.bsmArgs.length == 0)
                    return null;
                Object name = indy.bsmArgs[0];
                boolean same = indy.name.equals("invoke")
                        ? m.name.equals(name)
                        : (indy.name.equals("getProperty") || indy.name.equals("setProperty"))
                                && name.equals(LangFacts.propertyOf(m.name));
                if (!same) return null;
                to = new Member(ps[0].getInternalName(), m.name, m.desc);
                continue;
            }
            int op = in.getOpcode();
            boolean passes = op >= Opcodes.ILOAD && op <= Opcodes.ALOAD
                    || op >= Opcodes.IRETURN && op <= Opcodes.RETURN
                    || op == Opcodes.GETFIELD
                    || op == Opcodes.CHECKCAST
                    || op == Opcodes.ACONST_NULL
                    || op == Opcodes.POP;
            if (!passes) return null;
        }
        return to;
    }

    private static int line(MethodNode m) {
        for (AbstractInsnNode in : m.instructions) if (in instanceof LineNumberNode ln) return ln.line;
        return -1;
    }

    private static boolean annotated(MethodNode m, String desc) {
        for (List<AnnotationNode> as : Arrays.asList(m.visibleAnnotations, m.invisibleAnnotations)) {
            if (as != null) for (AnnotationNode a : as) if (a.desc.equals(desc)) return true;
        }
        return false;
    }
}
