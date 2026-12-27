// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.util.ArrayDeque;
import java.util.HashMap;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.objectweb.asm.Handle;
import org.objectweb.asm.Opcodes;
import org.objectweb.asm.Type;
import org.objectweb.asm.tree.AbstractInsnNode;
import org.objectweb.asm.tree.ClassNode;
import org.objectweb.asm.tree.InsnNode;
import org.objectweb.asm.tree.IntInsnNode;
import org.objectweb.asm.tree.InvokeDynamicInsnNode;
import org.objectweb.asm.tree.LdcInsnNode;
import org.objectweb.asm.tree.MethodInsnNode;
import org.objectweb.asm.tree.MethodNode;
import org.objectweb.asm.tree.VarInsnNode;

/**
 * Dynamic Groovy compiled without {@code invokedynamic} (Groovy 3's default, a later one's {@code
 * groovy.target.indy=false}): each call and property read goes through an entry of the class's array
 * of call sites, and a method of the class says each entry's name. Such code is rewritten in memory
 * to the {@code invokedynamic} the same source gives, which {@link LangCodeRefs} and {@link
 * GroovyTypes} read.
 */
final class LangCallSites {

    private static final String SITE = "org/codehaus/groovy/runtime/callsite/CallSite";

    private static final String NAMES = "$createCallSiteArray_";

    private static final Pattern READ = Pattern.compile("call(GroovyObject)?GetProperty(Safe)?");

    private static final Handle INDY = new Handle(
            Opcodes.H_INVOKESTATIC,
            "org/codehaus/groovy/vmplugin/v8/IndyInterface",
            "bootstrap",
            "(Ljava/lang/invoke/MethodHandles$Lookup;Ljava/lang/String;Ljava/lang/invoke/MethodType;"
                    + "Ljava/lang/String;I)Ljava/lang/invoke/CallSite;",
            false);

    private LangCallSites() {}

    static void rewrite(ClassNode cn, GroovyTypes types) {
        Map<Integer, String> names = new HashMap<>();
        for (MethodNode m : cn.methods) if (m.name.startsWith(NAMES)) names(m, names);
        if (names.isEmpty()) return;
        for (MethodNode m : cn.methods) if (!m.name.startsWith("$createCallSite")) rewrite(cn, m, names, types);
    }

    /** Reads {@code names[3] = "code"} for each entry. */
    private static void names(MethodNode m, Map<Integer, String> names) {
        Integer at = null;
        for (AbstractInsnNode in : m.instructions) {
            if (in instanceof LdcInsnNode ldc && ldc.cst instanceof String name) {
                if (at != null) names.put(at, name);
            } else if (in.getOpcode() >= 0) {
                at = integer(in);
            }
        }
    }

    private static void rewrite(ClassNode cn, MethodNode m, Map<Integer, String> names, GroovyTypes types) {
        int array = -1;
        ArrayDeque<Integer> open = new ArrayDeque<>(); // the entries on the stack, of the calls being prepared
        for (AbstractInsnNode in : m.instructions.toArray()) {
            if (in instanceof VarInsnNode v
                    && v.getOpcode() == Opcodes.ASTORE
                    && GroovyTypes.real(v) instanceof MethodInsnNode made
                    && made.name.equals("$getCallSiteArray")) {
                array = v.var;
            } else if (in.getOpcode() == Opcodes.AALOAD && array >= 0) {
                AbstractInsnNode index = GroovyTypes.real(in);
                Integer at = index == null ? null : integer(index);
                if (at == null || !(GroovyTypes.real(index) instanceof VarInsnNode from) || from.var != array) continue;
                open.push(at);
                m.instructions.remove(from);
                m.instructions.remove(index);
                m.instructions.remove(in);
            } else if (in instanceof MethodInsnNode call && call.owner.equals(SITE) && !open.isEmpty()) {
                String name = names.getOrDefault(open.pop(), "");
                InvokeDynamicInsnNode indy = indy(cn, m, call, name);
                m.instructions.set(call, indy);
                // A class literal is a Class at an invokedynamic, an Object here.
                Type[] args = Type.getArgumentTypes(indy.desc);
                if (types.producer(m, indy, args.length - 1) instanceof LdcInsnNode ldc && ldc.cst instanceof Type) {
                    args[0] = Type.getType(Class.class);
                    indy.desc = Type.getMethodDescriptor(Type.getReturnType(indy.desc), args);
                }
            }
        }
    }

    private static InvokeDynamicInsnNode indy(ClassNode cn, MethodNode m, MethodInsnNode call, String name) {
        Matcher read = READ.matcher(call.name);
        String kind = read.matches() ? "getProperty" : call.name.equals("callConstructor") ? "init" : "invoke";
        String desc = call.desc;
        // More arguments than a call site takes one by one come in an array.
        if (desc.endsWith("[Ljava/lang/Object;)Ljava/lang/Object;")
                && GroovyTypes.real(call) instanceof MethodInsnNode packed
                && packed.owner.equals("org/codehaus/groovy/runtime/ArrayUtil")
                && packed.name.equals("createArray")) {
            desc = desc.substring(0, desc.indexOf('[')) + packed.desc.substring(1, packed.desc.indexOf(')'))
                    + ")Ljava/lang/Object;";
            m.instructions.remove(packed);
        }
        if (call.name.startsWith("callCurrent"))
            desc = desc.replace("(Lgroovy/lang/GroovyObject;", "(L" + cn.name + ";");
        return new InvokeDynamicInsnNode(kind, desc, INDY, name, 0);
    }

    /** The integer {@code in} pushes; null when it pushes something else. */
    static @Nullable Integer integer(AbstractInsnNode in) {
        int op = in.getOpcode();
        if (in instanceof InsnNode && op >= Opcodes.ICONST_M1 && op <= Opcodes.ICONST_5) return op - Opcodes.ICONST_0;
        if (in instanceof IntInsnNode i && op != Opcodes.NEWARRAY) return i.operand;
        return in instanceof LdcInsnNode ldc && ldc.cst instanceof Integer i ? i : null;
    }
}
