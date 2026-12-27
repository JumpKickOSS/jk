// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.pack.LangClasses.Shape;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.IdentityHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;
import org.objectweb.asm.Opcodes;
import org.objectweb.asm.Type;
import org.objectweb.asm.tree.AbstractInsnNode;
import org.objectweb.asm.tree.ClassNode;
import org.objectweb.asm.tree.FieldInsnNode;
import org.objectweb.asm.tree.FieldNode;
import org.objectweb.asm.tree.FrameNode;
import org.objectweb.asm.tree.IincInsnNode;
import org.objectweb.asm.tree.IntInsnNode;
import org.objectweb.asm.tree.InvokeDynamicInsnNode;
import org.objectweb.asm.tree.JumpInsnNode;
import org.objectweb.asm.tree.LabelNode;
import org.objectweb.asm.tree.LdcInsnNode;
import org.objectweb.asm.tree.LineNumberNode;
import org.objectweb.asm.tree.LookupSwitchInsnNode;
import org.objectweb.asm.tree.MethodInsnNode;
import org.objectweb.asm.tree.MethodNode;
import org.objectweb.asm.tree.MultiANewArrayInsnNode;
import org.objectweb.asm.tree.TableSwitchInsnNode;
import org.objectweb.asm.tree.TryCatchBlockNode;
import org.objectweb.asm.tree.TypeInsnNode;
import org.objectweb.asm.tree.VarInsnNode;

/**
 * What a dynamic Groovy call's receiver and arguments are, as far as the compiled code proves it,
 * for {@link LangCodeRefs}: Groovy compiles a call on an untyped receiver as an {@code
 * invokedynamic} that names the method and gives every operand its declared type, {@code Object}
 * for a {@code def}. A value is typed here only from what the code shows without guessing:
 *
 * <ul>
 *   <li>exactly: a string literal, a box's {@code valueOf}, a constructor call ({@code new T()},
 *       Groovy's {@code init} call site on {@code T}'s class literal), a local assigned once from
 *       one of those (flow-insensitive: one store to the local's slot in its method), and a
 *       {@code final} field written once from one of those (one write in the whole compile);
 *   <li>as a lead, not proven: a field that is not {@code final}, written once in the compile from
 *       one of those, with no setter call nor dynamic write of that property name anywhere in it;
 *   <li>statically: a cast, a typed field or local, a method's declared return type, {@code this}.
 * </ul>
 *
 * <p>Why only a {@code final} field is exact: any other field can be written from code this
 * compile never sees. A property's generated setter is public; dynamic Groovy writes a field or
 * property by name ({@code holder.pub = x}, {@code holder.@pub = x}, a map constructor), and
 * reaches a {@code private} field as readily as a public one; the writer needs only a reference to
 * the object at run time, so neither a compile dependency nor a member boundary limits who writes
 * it. A {@code final} field the JVM lets only its own class's initializers write, which are in
 * this compile, and Groovy's run time refuses a property or field write to it. Reflection and
 * metaclass changes ({@code Publisher.metaClass.send = …}) are outside what any compiled code
 * shows, for a local as for a field: a call on a proven run-time class is bound to that class's
 * method, as the Java facts are.
 *
 * <p>An exact type is the run-time class, so a call on it dispatches to that class's method;
 * a static type is a bound, whose subclasses may add overloads. The operand stack is followed
 * backwards within straight-line code only: a jump target, a branch or an instruction this reader
 * does not model ends the search, and the value stays unknown.
 */
final class GroovyTypes {

    /** A value's type: its internal name (a primitive's descriptor), and whether it is the run-time class. */
    record Known(String type, boolean exact) {}

    private static final String OBJECT = "java/lang/Object";
    private static final int MAX_STEPS = 400;
    private static final Set<String> BOXES = Set.of(
            "java/lang/Integer",
            "java/lang/Long",
            "java/lang/Short",
            "java/lang/Byte",
            "java/lang/Character",
            "java/lang/Boolean",
            "java/lang/Double",
            "java/lang/Float");

    private final LangClasses cls;
    private final Map<String, ClassNode> own = new HashMap<>();
    /** Writes of each field ("owner\0name") in the compile: the class, method and instruction. */
    private final Map<String, List<Object[]>> writes = new HashMap<>();
    /** Property names some code of the compile writes by name (a setter call, a dynamic property write). */
    private final Set<String> writtenByName = new HashSet<>();

    private final Map<MethodNode, Set<LabelNode>> targets = new IdentityHashMap<>();
    private final Map<MethodNode, Map<Integer, List<VarInsnNode>>> stores = new IdentityHashMap<>();

    private final List<ClassNode> compiled;
    private boolean indexed;

    GroovyTypes(LangClasses cls, List<ClassNode> compiled) {
        this.cls = cls;
        this.compiled = compiled;
        for (ClassNode cn : compiled) own.put(cn.name, cn);
    }

    /** The compile's field writes and by-name writes, read once, when a field's type is first asked (a Kotlin compile never asks). */
    private void index() {
        if (indexed) return;
        indexed = true;
        for (ClassNode cn : compiled) {
            for (MethodNode m : cn.methods) {
                for (AbstractInsnNode in : m.instructions) {
                    if (in instanceof FieldInsnNode fi
                            && (fi.getOpcode() == Opcodes.PUTFIELD || fi.getOpcode() == Opcodes.PUTSTATIC)) {
                        // A property's own setter writes it only when called, and a call names it.
                        if (fi.owner.equals(cn.name) && m.name.equals(setter(fi.name))) continue;
                        writes.computeIfAbsent(fi.owner + "\0" + fi.name, k -> new ArrayList<>())
                                .add(new Object[] {cn, m, fi});
                    } else if (in instanceof InvokeDynamicInsnNode indy
                            && indy.bsmArgs.length > 0
                            && indy.bsmArgs[0] instanceof String name) {
                        if (indy.name.equals("setProperty") || indy.name.equals("setField")) writtenByName.add(name);
                        else if (indy.name.equals("invoke")) setterProperty(name);
                    } else if (in instanceof MethodInsnNode mi) {
                        setterProperty(mi.name);
                    }
                }
            }
        }
    }

    private static String setter(String property) {
        return property.isEmpty() ? "set" : "set" + Character.toUpperCase(property.charAt(0)) + property.substring(1);
    }

    private void setterProperty(String method) {
        if (method.startsWith("set") && method.length() > 3) {
            String p = LangFacts.propertyOf(method);
            if (p != null) writtenByName.add(p);
            writtenByName.add(method.substring(3));
        }
    }

    /**
     * The type of the operand {@code depth} values below the top of the stack just before {@code
     * at} (0: the top) in method {@code m} of class {@code cn}; null when the code does not show it.
     */
    @Nullable
    Known operand(ClassNode cn, MethodNode m, AbstractInsnNode at, int depth) {
        AbstractInsnNode p = producer(m, at, depth);
        return p == null ? null : typeOf(cn, m, p, 0);
    }

    /** Whether a value of the internal name {@code type} can only be of that class (a final class or a primitive). */
    boolean isFinal(String type) {
        if (type.length() == 1 || type.equals("java/lang/String") || BOXES.contains(type)) return true;
        if (type.startsWith("[")) return false;
        Shape s = cls.shape(type);
        return s != null && (s.access() & Opcodes.ACC_FINAL) != 0;
    }

    /** {@code sub} is {@code sup} or a subtype of it (internal names; primitives only equal). */
    boolean isSubtype(String sub, String sup) {
        if (sub.equals(sup) || sup.equals(OBJECT) && sub.length() > 1) return true;
        if (sub.length() == 1 || sup.length() == 1) return false;
        for (Shape s : cls.supertypes(sub)) if (s.name().equals(sup)) return true;
        return false;
    }

    /** Whether the class {@code type} intercepts every call made on it (Groovy's {@code GroovyInterceptable}). */
    boolean intercepts(String type) {
        if (type.length() == 1) return false;
        for (Shape s : cls.supertypes(type)) if (s.name().equals("groovy/lang/GroovyInterceptable")) return true;
        return false;
    }

    // ---- the producer of a stack value ----------------------------------------------------

    /** The instruction that pushed the value {@code depth} below the top just before {@code at}, within straight-line code. */
    @Nullable
    AbstractInsnNode producer(MethodNode m, AbstractInsnNode at, int depth) {
        int d = depth;
        int steps = 0;
        for (AbstractInsnNode p = at.getPrevious(); p != null && steps++ < MAX_STEPS; p = p.getPrevious()) {
            if (p instanceof LineNumberNode || p instanceof FrameNode) continue;
            if (p instanceof LabelNode l) {
                if (targets(m).contains(l)) return null;
                continue;
            }
            int op = p.getOpcode();
            if (op == Opcodes.DUP) {
                d = d <= 1 ? 0 : d - 1;
                continue;
            }
            if (op == Opcodes.SWAP) {
                if (d <= 1) d = 1 - d;
                continue;
            }
            int[] e = effect(p);
            if (e == null) return null;
            if (d < e[1]) return e[1] == 1 ? p : null;
            d = d - e[1] + e[0];
        }
        return null;
    }

    /** Values an instruction pops and pushes (a long or double one value); null for one not modelled. */
    private static int @Nullable [] effect(AbstractInsnNode p) {
        int op = p.getOpcode();
        if (op == Opcodes.NOP || p instanceof IincInsnNode) return new int[] {0, 0};
        if (op >= Opcodes.ACONST_NULL && op <= Opcodes.DCONST_1) return new int[] {0, 1};
        if (p instanceof IntInsnNode && op != Opcodes.NEWARRAY) return new int[] {0, 1};
        if (p instanceof LdcInsnNode) return new int[] {0, 1};
        if (p instanceof VarInsnNode) return op <= Opcodes.ALOAD ? new int[] {0, 1} : new int[] {1, 0};
        if (op >= Opcodes.IALOAD && op <= Opcodes.SALOAD) return new int[] {2, 1};
        if (op >= Opcodes.IASTORE && op <= Opcodes.SASTORE) return new int[] {3, 0};
        if (op == Opcodes.POP) return new int[] {1, 0};
        if (op >= Opcodes.IADD && op <= Opcodes.DREM) return new int[] {2, 1};
        if (op >= Opcodes.INEG && op <= Opcodes.DNEG) return new int[] {1, 1};
        if (op >= Opcodes.ISHL && op <= Opcodes.LXOR) return new int[] {2, 1};
        if (op >= Opcodes.I2L && op <= Opcodes.I2S) return new int[] {1, 1};
        if (op >= Opcodes.LCMP && op <= Opcodes.DCMPG) return new int[] {2, 1};
        if (p instanceof FieldInsnNode) {
            return switch (op) {
                case Opcodes.GETSTATIC -> new int[] {0, 1};
                case Opcodes.PUTSTATIC -> new int[] {1, 0};
                case Opcodes.GETFIELD -> new int[] {1, 1};
                default -> new int[] {2, 0};
            };
        }
        if (p instanceof MethodInsnNode mi) {
            int args = Type.getArgumentTypes(mi.desc).length + (op == Opcodes.INVOKESTATIC ? 0 : 1);
            return new int[] {args, Type.getReturnType(mi.desc).getSort() == Type.VOID ? 0 : 1};
        }
        if (p instanceof InvokeDynamicInsnNode indy) {
            return new int[] {
                Type.getArgumentTypes(indy.desc).length,
                Type.getReturnType(indy.desc).getSort() == Type.VOID ? 0 : 1
            };
        }
        if (p instanceof TypeInsnNode) return op == Opcodes.NEW ? new int[] {0, 1} : new int[] {1, 1};
        if (op == Opcodes.NEWARRAY || op == Opcodes.ARRAYLENGTH) return new int[] {1, 1};
        if (p instanceof MultiANewArrayInsnNode ma) return new int[] {ma.dims, 1};
        return null;
    }

    private Set<LabelNode> targets(MethodNode m) {
        return targets.computeIfAbsent(m, k -> {
            Set<LabelNode> out = new HashSet<>();
            for (AbstractInsnNode in : k.instructions) {
                if (in instanceof JumpInsnNode j) out.add(j.label);
                else if (in instanceof TableSwitchInsnNode t) {
                    out.add(t.dflt);
                    out.addAll(t.labels);
                } else if (in instanceof LookupSwitchInsnNode l) {
                    out.add(l.dflt);
                    out.addAll(l.labels);
                }
            }
            if (k.tryCatchBlocks != null) for (TryCatchBlockNode tc : k.tryCatchBlocks) out.add(tc.handler);
            return out;
        });
    }

    private Map<Integer, List<VarInsnNode>> stores(MethodNode m) {
        return stores.computeIfAbsent(m, k -> {
            Map<Integer, List<VarInsnNode>> out = new HashMap<>();
            for (AbstractInsnNode in : k.instructions) {
                if (in instanceof VarInsnNode v && v.getOpcode() >= Opcodes.ISTORE && v.getOpcode() <= Opcodes.ASTORE) {
                    out.computeIfAbsent(v.var, x -> new ArrayList<>()).add(v);
                } else if (in instanceof IincInsnNode i) {
                    out.computeIfAbsent(i.var, x -> new ArrayList<>()).add(new VarInsnNode(Opcodes.ISTORE, i.var));
                }
            }
            return out;
        });
    }

    // ---- what a producer shows ----------------------------------------------------------------

    private @Nullable Known typeOf(ClassNode cn, MethodNode m, AbstractInsnNode p, int hops) {
        if (hops > 6) return null;
        if (p instanceof LdcInsnNode ldc) {
            if (ldc.cst instanceof String) return new Known("java/lang/String", true);
            if (ldc.cst instanceof Type t && t.getSort() == Type.OBJECT) return new Known("java/lang/Class", true);
            return null;
        }
        if (p instanceof TypeInsnNode ti) {
            if (ti.getOpcode() == Opcodes.NEW) return new Known(ti.desc, true);
            if (ti.getOpcode() == Opcodes.CHECKCAST && ti.desc.equals("groovy/lang/GroovyObject")) {
                // How the compiler hands any object of a Groovy class to its run time: says nothing more.
                AbstractInsnNode cast = producer(m, p, 0);
                return cast == null ? null : typeOf(cn, m, cast, hops + 1);
            }
            if (ti.getOpcode() == Opcodes.CHECKCAST && !ti.desc.startsWith("[")) {
                return new Known(ti.desc, isFinal(ti.desc));
            }
            return null;
        }
        if (p instanceof MethodInsnNode mi) {
            Type r = Type.getReturnType(mi.desc);
            if (mi.getOpcode() == Opcodes.INVOKESTATIC
                    && mi.name.equals("valueOf")
                    && BOXES.contains(mi.owner)
                    && r.getSort() == Type.OBJECT
                    && r.getInternalName().equals(mi.owner)) {
                return new Known(mi.owner, true);
            }
            return r.getSort() == Type.OBJECT && !r.getInternalName().equals(OBJECT)
                    ? new Known(r.getInternalName(), isFinal(r.getInternalName()))
                    : null;
        }
        if (p instanceof InvokeDynamicInsnNode indy
                && indy.bsm.getOwner().startsWith("org/codehaus/groovy/vmplugin/")) {
            Type[] args = Type.getArgumentTypes(indy.desc);
            if (indy.name.equals("init") && args.length > 0) {
                // Groovy's constructor call: its receiver is the class literal of the class built.
                AbstractInsnNode recv = producer(m, p, args.length - 1);
                if (recv instanceof LdcInsnNode ldc && ldc.cst instanceof Type t && t.getSort() == Type.OBJECT) {
                    return new Known(t.getInternalName(), true);
                }
                return null;
            }
            if (indy.name.equals("getProperty")
                    && args.length == 1
                    && indy.bsmArgs.length > 0
                    && indy.bsmArgs[0] instanceof String name) {
                AbstractInsnNode recv = producer(m, p, 0);
                if (recv instanceof VarInsnNode v
                        && v.getOpcode() == Opcodes.ALOAD
                        && v.var == 0
                        && (m.access & Opcodes.ACC_STATIC) == 0) {
                    // A property of this object, or of a closure's owner: the classes around it.
                    // A script's property read asks its binding first, which any code may set.
                    for (String c = cn.name; c != null; c = outer(c)) {
                        ClassNode o = own.get(c);
                        if (o != null && o.fields.stream().anyMatch(f -> f.name.equals(name)))
                            return script(c) ? null : field(c, name, hops);
                    }
                }
                return null;
            }
            Type r = Type.getReturnType(indy.desc);
            if (indy.name.equals("cast")
                    && r.getSort() == Type.OBJECT
                    && !r.getInternalName().equals(OBJECT)) {
                return new Known(r.getInternalName(), isFinal(r.getInternalName()));
            }
            return null;
        }
        if (p instanceof VarInsnNode v && v.getOpcode() == Opcodes.ALOAD) {
            boolean instance = (m.access & Opcodes.ACC_STATIC) == 0;
            if (instance && v.var == 0) return new Known(cn.name, false);
            int params = instance ? 1 : 0;
            for (Type t : Type.getArgumentTypes(m.desc)) {
                if (v.var == params) {
                    // A parameter: whatever the caller passed, of the type it declares.
                    return t.getSort() == Type.OBJECT && !t.getInternalName().equals(OBJECT)
                            ? new Known(t.getInternalName(), isFinal(t.getInternalName()))
                            : null;
                }
                params += t.getSize();
            }
            List<VarInsnNode> st = stores(m).get(v.var);
            if (st == null || st.size() != 1 || st.get(0).getOpcode() != Opcodes.ASTORE) return null;
            AbstractInsnNode from = producer(m, st.get(0), 0);
            return from == null ? null : typeOf(cn, m, from, hops + 1);
        }
        if (p instanceof FieldInsnNode fi
                && (fi.getOpcode() == Opcodes.GETFIELD || fi.getOpcode() == Opcodes.GETSTATIC)) {
            Type t = Type.getType(fi.desc);
            if (t.getSort() == Type.OBJECT && !t.getInternalName().equals(OBJECT)) {
                Known k = field(fi.owner, fi.name, hops);
                return k != null ? k : new Known(t.getInternalName(), isFinal(t.getInternalName()));
            }
            return t.getSort() == Type.OBJECT ? field(fi.owner, fi.name, hops) : null;
        }
        return null;
    }

    /**
     * A field of the compile written once, from a value of an exact type, and by nothing else in
     * the compile: that type, exact when the field is {@code final} (no code outside its class's
     * initializers can write it), else a lead ({@link Known#exact} false), since code outside this
     * compile may write it through its setter or by name.
     */
    private @Nullable Known field(String owner, String name, int hops) {
        index();
        ClassNode oc = own.get(owner);
        if (oc == null || writtenByName.contains(name)) return null;
        FieldNode f = null;
        for (FieldNode fn : oc.fields) if (fn.name.equals(name)) f = fn;
        if (f == null) return null;
        List<Object[]> w = writes.get(owner + "\0" + name);
        if (w == null || w.size() != 1) return null;
        ClassNode wc = (ClassNode) w.get(0)[0];
        MethodNode wm = (MethodNode) w.get(0)[1];
        AbstractInsnNode put = (AbstractInsnNode) w.get(0)[2];
        AbstractInsnNode from = producer(wm, put, 0);
        Known k = from == null ? null : typeOf(wc, wm, from, hops + 1);
        if (k == null || !k.exact()) return null;
        return (f.access & Opcodes.ACC_FINAL) != 0 ? k : new Known(k.type(), false);
    }

    /** Whether {@code type} is a Groovy script, whose property reads ask its binding before its fields. */
    private boolean script(String type) {
        for (Shape s : cls.supertypes(type)) if (s.name().equals("groovy/lang/Script")) return true;
        return false;
    }

    /** The string constant on top of the stack just before {@code at}; null when it is computed. */
    @Nullable
    String constant(MethodNode m, AbstractInsnNode at) {
        AbstractInsnNode p = producer(m, at, 0);
        if (p instanceof TypeInsnNode cast && cast.getOpcode() == Opcodes.CHECKCAST) p = producer(m, cast, 0);
        return p instanceof LdcInsnNode ldc && ldc.cst instanceof String s ? s : null;
    }

    /** What the name computed on top of the stack just before {@code at} always starts with: "" when the code does not say. */
    String prefix(MethodNode m, AbstractInsnNode at) {
        AbstractInsnNode p = at.getPrevious();
        while (p != null
                && (p.getOpcode() < 0
                        || p.getOpcode() == Opcodes.CHECKCAST
                        || p instanceof InvokeDynamicInsnNode indy && indy.name.equals("cast")
                        || p instanceof MethodInsnNode mi && mi.name.equals("castToString"))) p = p.getPrevious();
        if (!(p instanceof MethodInsnNode made)
                || !made.name.equals("<init>")
                || !made.owner.equals("org/codehaus/groovy/runtime/GStringImpl")) return "";
        // The text around the values: the last argument, its first element the text before the first.
        AbstractInsnNode texts = producer(m, made, 0);
        for (AbstractInsnNode in = texts; in != null && in != made; in = in.getNext())
            if (in instanceof LdcInsnNode ldc && ldc.cst instanceof String s) return s;
        return "";
    }

    /** The names a map literal gives, {@code at} its making; null when it is no literal, or one is computed. */
    @Nullable
    List<String> keys(MethodNode m, @Nullable AbstractInsnNode at) {
        if (!(at instanceof MethodInsnNode made) || !made.name.equals("createMap")) return null;
        List<String> out = new ArrayList<>();
        for (AbstractInsnNode put = real(made); put != null && put.getOpcode() == Opcodes.AASTORE; ) {
            AbstractInsnNode index = producer(m, put, 1);
            Integer i = index == null ? null : LangCallSites.integer(index);
            if (i == null) return null;
            if (i % 2 == 0) {
                if (!(producer(m, put, 0) instanceof LdcInsnNode ldc) || !(ldc.cst instanceof String key)) return null;
                out.add(0, key);
            }
            AbstractInsnNode dup = real(index);
            put = dup == null ? null : real(dup);
        }
        return out;
    }

    /** The instruction before {@code in}, labels and lines passed over. */
    static @Nullable AbstractInsnNode real(AbstractInsnNode in) {
        AbstractInsnNode p = in.getPrevious();
        while (p != null && p.getOpcode() < 0) p = p.getPrevious();
        return p;
    }

    /** The class around a closure's or a nested class; null for a top-level one. */
    @Nullable
    String outer(String name) {
        ClassNode cn = own.get(name);
        if (cn != null && cn.outerClass != null) return cn.outerClass;
        String[] n = cls.nesting(name);
        if (n != null && !n[0].isEmpty()) return n[0];
        int d = name.lastIndexOf('$');
        return d > 0 ? name.substring(0, d) : null;
    }
}
