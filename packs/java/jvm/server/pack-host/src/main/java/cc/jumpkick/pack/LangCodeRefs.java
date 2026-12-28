// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.pack.LangClasses.Member;
import cc.jumpkick.pack.LangClasses.Shape;
import cc.jumpkick.pack.LangSource.Tok;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.function.IntPredicate;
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
import org.objectweb.asm.tree.LocalVariableNode;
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

    /** The context of a call Groovy dispatches at run time and this reader did not bind: answers name it. */
    static final String DYNAMIC = "dynamic Groovy";

    /** The context of a call Kotlin writes by a convention, its function's name spelled nowhere. */
    static final String CONVENTION = "a Kotlin convention";

    /** The context of a call of an inline function, read off the marker its copied body leaves. */
    static final String INLINED = "a Kotlin inline function";

    private static final String DEFAULT = "$default";

    private static final String DEFAULT_IMPLS = "$DefaultImpls";

    private static final String CONSTRUCTOR_MARKER = "Lkotlin/jvm/internal/DefaultConstructorMarker;";

    /** The variable kotlinc puts beside an inline function's copied body: {@code $i$f$name}. */
    private static final String INLINE_MARKER = "$i$f$";

    /** The functions Kotlin calls by its conventions: operators, delegates, loops, destructuring. */
    private static final Pattern CONVENTIONS =
            Pattern.compile("plus|minus|times|div|rem|rangeTo|rangeUntil|(plus|minus|times|div|rem)Assign|unaryPlus"
                    + "|unaryMinus|not|inc|dec|get|set|contains|invoke|compareTo|equals|iterator|hasNext|next"
                    + "|getValue|setValue|provideDelegate|component\\d+");

    /** The declaration each line's code is in. */
    final Map<Integer, String> holders = new HashMap<>();

    private final LangSource src;
    private final LangClasses cls;
    private final GroovyTypes types;
    private final LangGroovyProperties properties;

    /** The names this compile's {@code @JvmName} functions are written by, by the name in the classes. */
    private final Map<String, String> renamed;

    LangCodeRefs(LangSource src, LangClasses cls, GroovyTypes types, Map<String, String> renamed) {
        this.renamed = renamed;
        this.src = src;
        this.cls = cls;
        this.types = types;
        this.properties = new LangGroovyProperties(src, cls, types);
    }

    /** Every reference in a class's code; {@code holder} for a local class's code (else each method's own). */
    void code(ClassNode cn, @Nullable String holder) {
        LangSmap map = src.kotlin ? LangSmap.of(cn.sourceDebug) : null;
        for (MethodNode m : cn.methods) {
            if (m.instructions.size() == 0) continue;
            String from = holder != null ? holder : holderOf(cn, m);
            int line = -1;
            ArrayDeque<Type> classes = new ArrayDeque<>(); // class literals pushed, for Groovy's static receivers
            for (AbstractInsnNode in : m.instructions) {
                if (in instanceof LineNumberNode ln) {
                    line = ln.line;
                    if (from != null) holders.putIfAbsent(line, from);
                    continue;
                }
                if (!own(line, map)) continue; // an inlined body
                try {
                    insn(cn, m, in, line, from, classes);
                } catch (RuntimeException skipped) {
                    // one instruction we cannot read gives no fact
                }
                if (in instanceof LdcInsnNode ldc && ldc.cst instanceof Type ty) classes.push(ty);
            }
            if (!src.kotlin) continue;
            TreeSet<Integer> lines = new TreeSet<>();
            for (AbstractInsnNode in : m.instructions) {
                if (in instanceof LineNumberNode ln && own(ln.line, map)) lines.add(ln.line);
            }
            inlined(m, from, lines);
        }
    }

    /** Whether {@code line} of a class of this source is the source's own, not one copied into it. */
    private boolean own(int line, @Nullable LangSmap map) {
        if (line < 1 || line > src.lines()) return false;
        LangSmap.At at = map == null ? null : map.at(line);
        return at == null || at.line() == line && src.holds(at);
    }

    /**
     * Every reference in a copy of an inline function's class ({@link LangCopies}) that its caller
     * wrote. The class's map says which lines are the caller's: the others are the inline
     * function's, whose own source has them, a library's or {@code body}'s. A use on a line the map
     * does not place is a lead at {@code at}, the caller's name ({@code from}).
     */
    void copy(ClassNode cn, @Nullable String from, @Nullable Tok at, IntPredicate body) {
        LangSmap map = LangSmap.of(cn.sourceDebug);
        Set<List<Object>> read = new HashSet<>();
        for (MethodNode m : cn.methods) {
            TreeSet<Integer> lines = new TreeSet<>();
            int raw = -1;
            List<AbstractInsnNode> run = new ArrayList<>();
            for (AbstractInsnNode in : m.instructions) {
                if (in instanceof LineNumberNode ln) {
                    copied(cn, m, run, raw, map, from, at, body, lines, read);
                    run.clear();
                    raw = ln.line;
                } else {
                    run.add(in);
                }
            }
            copied(cn, m, run, raw, map, from, at, body, lines, read);
            inlined(m, from, lines);
        }
    }

    /** The references of one line's instructions in a copy. */
    private void copied(
            ClassNode cn,
            MethodNode m,
            List<AbstractInsnNode> run,
            int raw,
            @Nullable LangSmap map,
            @Nullable String from,
            @Nullable Tok at,
            IntPredicate body,
            Set<Integer> lines,
            Set<List<Object>> read) {
        LangSmap.At where = map == null ? null : map.at(raw);
        if (where == null) {
            for (AbstractInsnNode in : run) unplaced(in, from, at);
            return;
        }
        int line = where.line();
        if (!src.holds(where) || line < 1 || line > src.lines() || body.test(line)) return;
        lines.add(line);
        // An inline function that calls its lambda twice (a comparator) holds its code twice: one use.
        List<Object> same = new ArrayList<>(List.of(raw));
        for (AbstractInsnNode in : run) {
            if (in instanceof MethodInsnNode mi) same.add(mi.owner + "." + mi.name + mi.desc);
            else if (in instanceof FieldInsnNode fi) same.add(fi.getOpcode() + fi.owner + "." + fi.name);
        }
        if (same.size() > 1 && !read.add(same)) return;
        ArrayDeque<Type> classes = new ArrayDeque<>();
        for (AbstractInsnNode in : run) {
            try {
                insn(cn, m, in, line, from, classes);
            } catch (RuntimeException skipped) {
                // one instruction we cannot read gives no fact
            }
        }
    }

    /** A use of a workspace's member that no line of the source is known for. */
    private void unplaced(AbstractInsnNode in, @Nullable String from, @Nullable Tok at) {
        String to = null;
        String rel = "call";
        if (in instanceof MethodInsnNode made) {
            MethodInsnNode mi = written(made);
            if (LangCopies.copied(mi.owner) || library(mi.owner)) return;
            to = cls.calledId(mi.owner, mi.name, mi.desc);
        } else if (in instanceof FieldInsnNode fi) {
            if (LangCopies.copied(fi.owner) || fi.name.contains("$") || library(fi.owner)) return;
            to = cls.fieldId(cls.fieldOwner(fi.owner, fi.name), fi.name);
            rel = fi.getOpcode() == Opcodes.PUTFIELD || fi.getOpcode() == Opcodes.PUTSTATIC ? "write" : "read";
        }
        if (to == null) return;
        String span = at != null ? src.span(at.start(), at.end()) : src.lineSpan(1);
        src.ref(from, to, rel, span != null ? span : "[1,1,1]", INLINED, "inferred");
    }

    private boolean library(String owner) {
        Shape s = compilerOwner(owner) || owner.startsWith("[") ? null : cls.shape(owner);
        return s == null || !s.origin()[0].isEmpty();
    }

    /**
     * The calls of inline functions in {@code m}: each name a marker variable keeps, wherever the
     * method's {@code lines} spell it. The marker names no owner, so the linker finds it by name.
     */
    private void inlined(MethodNode m, @Nullable String from, TreeSet<Integer> lines) {
        if (m.localVariables == null) return;
        Set<String> names = new TreeSet<>();
        for (LocalVariableNode v : m.localVariables) {
            if (!v.name.startsWith(INLINE_MARKER)) continue;
            names.add(spelled(v.name.substring(INLINE_MARKER.length())));
        }
        // The function's own body holds its own marker: no call.
        names.remove(spelled(m.name));
        if (names.isEmpty() || lines.isEmpty()) return;
        for (int line = Math.max(1, lines.first() - 1); line <= Math.min(src.lines(), lines.last() + 1); line++) {
            for (Tok t : src.byLine.getOrDefault(line, List.of())) {
                if (names.contains(t.text()) && !src.claimed.contains(t))
                    src.namedCall(from, t.text(), src.span(t.start(), t.end()), INLINED, false);
            }
        }
    }

    /**
     * The function a call was written to: a call that omits a default argument goes to {@code
     * name$default}, or to a constructor taking a marker, which the source does not declare: its
     * parameters are the function's (after the receiver of a member), a mask for each 32 of them
     * and a marker. The call itself when it is none of these.
     */
    private MethodInsnNode written(MethodInsnNode mi) {
        boolean ctor = mi.name.equals("<init>");
        Type[] ps = Type.getArgumentTypes(mi.desc);
        if (ctor
                ? ps.length == 0 || !ps[ps.length - 1].getDescriptor().equals(CONSTRUCTOR_MARKER)
                : !mi.name.endsWith(DEFAULT)) return mi;
        String name = ctor ? mi.name : mi.name.substring(0, mi.name.length() - DEFAULT.length());
        String owner = mi.owner.endsWith(DEFAULT_IMPLS)
                ? mi.owner.substring(0, mi.owner.length() - DEFAULT_IMPLS.length())
                : mi.owner;
        for (Shape s : cls.lineage(owner, false)) {
            for (MethodNode m : s.methods()) {
                if (!m.name.equals(name) || (m.access & Opcodes.ACC_SYNTHETIC) != 0) continue;
                Type[] own = Type.getArgumentTypes(m.desc);
                int receiver = ctor || (m.access & Opcodes.ACC_STATIC) != 0 ? 0 : 1;
                int masks = ps.length - 1 - receiver - own.length;
                if (masks != (own.length + 31) / 32 && !(ctor && masks == 0)) continue;
                boolean same = true;
                for (int i = 0; i < own.length && same; i++) same = own[i].equals(ps[receiver + i]);
                if (same) return new MethodInsnNode(mi.getOpcode(), s.name(), name, m.desc, mi.itf);
            }
            if (ctor) break; // no class inherits a constructor
        }
        return mi;
    }

    /** A call no token spells: a lead on its line when Kotlin writes the function by a convention and a source declares it. */
    private void convention(MethodInsnNode mi, int line, @Nullable String from) {
        String name = spelled(mi.name);
        if (!src.kotlin || !CONVENTIONS.matcher(name).matches()) return;
        Member at = cls.declared(mi.owner, mi.name, mi.desc);
        Shape owner = cls.shape(at.owner());
        if (owner == null || !owner.origin()[0].isEmpty()) return; // a library's
        String to = cls.methodId(at.owner(), at.name(), at.desc());
        String span = src.lineSpan(line);
        if (to != null && span != null) src.ref(from, to, "call", span, CONVENTION, "inferred");
    }

    /** The declaration a method's code belongs to: itself, or for a lambda or default-arguments body its function. */
    @Nullable
    String holderOf(ClassNode cn, MethodNode m) {
        if (m.name.equals("<clinit>")) {
            return LangFacts.kotlinKind(cn) == 2 ? null : cls.typeId(cn.name);
        }
        String name = m.name;
        if ((m.access & Opcodes.ACC_SYNTHETIC) != 0 || name.contains("$")) {
            Matcher l = LAMBDA.matcher(name);
            String base = null;
            if (l.matches()) base = l.group(1) != null ? l.group(1) : l.group(2);
            else if (name.endsWith(DEFAULT)) base = name.substring(0, name.length() - DEFAULT.length());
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

    static String lowerFirst(String name) {
        return name.isEmpty() ? name : Character.toLowerCase(name.charAt(0)) + name.substring(1);
    }

    private void insn(
            ClassNode cn,
            MethodNode m,
            AbstractInsnNode in,
            int line,
            @Nullable String from,
            ArrayDeque<Type> classes) {
        if (in instanceof MethodInsnNode made) {
            if (!src.kotlin && properties.adapter(cn, m, made, line, from)) {
                classes.removeFirstOccurrence(Type.getObjectType(cn.name)); // who asks, handed to the run time
                return;
            }
            if (!src.kotlin && properties.coercion(cn, m, made, line, from)) {
                classes.poll(); // the class made
                return;
            }
            MethodInsnNode mi = src.kotlin ? written(made) : made;
            if (compilerOwner(mi.owner) || mi.owner.startsWith("[")) return;
            if (mi.name.equals("<init>")) {
                if (mi.owner.equals("java/lang/Object")) return;
                String simple = cls.simpleName(mi.owner);
                boolean superCall = m.name.equals("<init>")
                        && mi.getOpcode() == Opcodes.INVOKESPECIAL
                        && (mi.owner.equals(cn.superName) || mi.owner.equals(cn.name));
                Tok t = superCall ? take(line, simple) : takeNew(line, simple);
                if (t == null) return;
                String to = cls.methodId(mi.owner, "<init>", mi.desc);
                String type = cls.typeId(mi.owner);
                String span = src.span(t.start(), t.end());
                if (type != null && !superCall) src.ref(from, type, "type", span, null, null);
                if (to != null) src.ref(from, to, "call", span, null, null);
                return;
            }
            Tok t = take(line, src.kotlin ? renamed.getOrDefault(mi.name, spelled(mi.name)) : spelled(mi.name));
            String prop = null;
            boolean delegate = src.kotlin
                    && (mi.name.equals("getValue") || mi.name.equals("setValue"))
                    && Type.getArgumentTypes(mi.desc).length > 1;
            if (t == null && !delegate) {
                prop = LangFacts.propertyOf(mi.name);
                if (prop != null) t = take(line, prop);
            }
            if (t == null) {
                convention(mi, line, from);
                return;
            }
            Member at = cls.declared(mi.owner, mi.name, mi.desc);
            String to = cls.methodId(at.owner(), at.name(), at.desc());
            if (to != null) src.ref(from, to, "call", src.span(t.start(), t.end()), null, null);
            if (prop != null) {
                // a property used by its name: also a use of the property (renamed with it)
                String f = cls.fieldId(at.owner(), prop); // declared where its accessor is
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
            String to = cls.fieldId(cls.fieldOwner(fi.owner, fi.name), fi.name);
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
        if (in instanceof InvokeDynamicInsnNode indy) indy(cn, m, indy, line, from, classes);
    }

    private void indy(
            ClassNode cn,
            MethodNode m,
            InvokeDynamicInsnNode indy,
            int line,
            @Nullable String from,
            ArrayDeque<Type> classes) {
        Handle bsm = indy.bsm;
        if (bsm.getOwner().equals("java/lang/invoke/LambdaMetafactory")
                && indy.bsmArgs.length >= 2
                && indy.bsmArgs[1] instanceof Handle impl) {
            // A method reference (::name); a lambda's own body is read where it is compiled.
            if (impl.getName().startsWith("lambda$")
                    || impl.getName().contains("$lambda")
                    || impl.getName().contains("$")) return;
            Tok t = take(line, impl.getName().equals("<init>") ? cls.simpleName(impl.getOwner()) : impl.getName());
            String to = cls.calledId(impl.getOwner(), impl.getName(), impl.getDesc());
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
        if (properties.indy(cn, m, indy, name, literal, line, from)) return;
        if (!indy.name.equals("invoke") || name.isEmpty()) return;
        Tok t = take(line, name);
        if (t == null) return;
        String span = src.span(t.start(), t.end());
        // The receiver: a class literal (a static call), its declared type, or what the code shows.
        String owner = null;
        boolean onClass = false;
        boolean exact = false;
        if (args.length > 0 && args[0].getSort() == Type.OBJECT) {
            String recv = args[0].getInternalName();
            if (literal != null && literal.getSort() == Type.OBJECT) {
                owner = literal.getInternalName();
                onClass = true;
                exact = true;
            } else if (!recv.equals("java/lang/Object") && !recv.equals("java/lang/Class")) {
                owner = recv;
                exact = types.isFinal(recv);
            }
            if (!onClass && !exact) {
                GroovyTypes.Known k = types.operand(cn, m, indy, args.length - 1);
                if (k != null
                        && !k.type().equals("java/lang/Class")
                        && k.type().length() > 1
                        && (owner == null || k.exact() || types.isSubtype(k.type(), owner))) {
                    owner = k.type();
                    exact = k.exact();
                }
            }
        }
        int arity = Math.max(0, args.length - 1);
        // The arguments' types: declared at the call site, else what the code shows.
        GroovyTypes.Known[] argTypes = new GroovyTypes.Known[arity];
        for (int i = 0; i < arity; i++) {
            Type a = args[i + 1];
            if (a.getSort() != Type.OBJECT && a.getSort() != Type.ARRAY) {
                argTypes[i] = new GroovyTypes.Known(a.getDescriptor(), true);
                continue;
            }
            if (a.getSort() == Type.OBJECT && !a.getInternalName().equals("java/lang/Object")) {
                argTypes[i] = new GroovyTypes.Known(a.getInternalName(), types.isFinal(a.getInternalName()));
                if (argTypes[i].exact()) continue;
            }
            GroovyTypes.Known k = types.operand(cn, m, indy, arity - 1 - i);
            if (k != null && (argTypes[i] == null || k.exact())) argTypes[i] = k;
        }
        List<String> found = new ArrayList<>();
        List<MethodNode> foundNodes = new ArrayList<>();
        boolean varargsElsewhere = false;
        if (owner != null) {
            Set<String> seen = new HashSet<>();
            for (Shape s : cls.lineage(owner, false)) {
                for (MethodNode mn : s.methods()) {
                    if (!mn.name.equals(name) || (mn.access & Opcodes.ACC_SYNTHETIC) != 0) continue;
                    boolean stat = (mn.access & Opcodes.ACC_STATIC) != 0;
                    if (onClass && !stat) continue;
                    if (stat && s.isInterface() && !s.name().equals(owner)) continue; // not inherited
                    if (Type.getArgumentTypes(mn.desc).length != arity) {
                        if ((mn.access & Opcodes.ACC_VARARGS) != 0) varargsElsewhere = true;
                        continue;
                    }
                    if (!seen.add(mn.desc)) continue;
                    String id = cls.calledId(s.name(), mn.name, mn.desc);
                    if (id != null) {
                        found.add(id);
                        foundNodes.add(mn);
                    }
                }
            }
        }
        if (found.isEmpty()) {
            // No receiver the compiler knew: a name for the linker to grade.
            src.namedCall(from, name, span, DYNAMIC, true);
            return;
        }
        // Decided: the only method of its name and arity, or the overload whose parameters are the
        // arguments' run-time classes exactly (Groovy's nearest, at distance nought).
        int decided = found.size() == 1 && !varargsElsewhere ? 0 : exactOverload(foundNodes, argTypes);
        if (decided >= 0 && exact && !types.intercepts(owner)) {
            src.ref(from, found.get(decided), "call", span, null, null);
            return;
        }
        if (decided >= 0) {
            src.ref(from, found.get(decided), "call", span, DYNAMIC, "inferred");
            return;
        }
        // Undecided: the overloads the arguments' known types allow, each a candidate.
        List<String> allowed = new ArrayList<>();
        for (int i = 0; i < found.size(); i++) if (applicable(foundNodes.get(i), argTypes)) allowed.add(found.get(i));
        if (allowed.isEmpty()) allowed = found;
        String grade = allowed.size() == 1 ? "inferred" : "ambiguous";
        for (String to : allowed) src.ref(from, to, "call", span, DYNAMIC, grade);
    }

    /** The index of the one overload whose parameters are exactly the arguments' run-time classes; -1 when none or not all are known. */
    private static int exactOverload(List<MethodNode> overloads, GroovyTypes.Known[] argTypes) {
        for (GroovyTypes.Known k : argTypes)
            if (k == null || !k.exact() || k.type().length() == 1) return -1;
        int hit = -1;
        for (int i = 0; i < overloads.size(); i++) {
            Type[] ps = Type.getArgumentTypes(overloads.get(i).desc);
            boolean all = true;
            for (int j = 0; j < ps.length && all; j++) {
                all = ps[j].getSort() == Type.OBJECT && ps[j].getInternalName().equals(argTypes[j].type());
            }
            if (all) {
                if (hit >= 0) return -1;
                hit = i;
            }
        }
        return hit;
    }

    /** Whether an overload may take arguments of the known types (an unknown one takes any reference). */
    private boolean applicable(MethodNode mn, GroovyTypes.Known[] argTypes) {
        Type[] ps = Type.getArgumentTypes(mn.desc);
        for (int j = 0; j < ps.length; j++) {
            GroovyTypes.Known k = argTypes[j];
            if (k == null) continue;
            Type p = ps[j];
            if (k.type().length() == 1) {
                // A primitive: Groovy boxes it, so its own type, its box or a supertype of the box.
                if (p.getSort() != Type.OBJECT && p.getSort() != Type.ARRAY) continue;
                if (p.getSort() == Type.OBJECT && types.isSubtype(box(k.type()), p.getInternalName())) continue;
                return false;
            }
            if (p.getSort() == Type.OBJECT && types.isSubtype(k.type(), p.getInternalName())) continue;
            if (p.getSort() == Type.OBJECT && !k.exact()) continue; // a subclass of the static type may fit
            return false;
        }
        return true;
    }

    private static String box(String prim) {
        return switch (prim) {
            case "I" -> "java/lang/Integer";
            case "J" -> "java/lang/Long";
            case "Z" -> "java/lang/Boolean";
            case "D" -> "java/lang/Double";
            case "F" -> "java/lang/Float";
            case "C" -> "java/lang/Character";
            case "S" -> "java/lang/Short";
            default -> "java/lang/Byte";
        };
    }

    /** The name a source writes for the compiled one: without what follows a {@code $}, or the hash of a function that takes a value class. */
    static String spelled(String name) {
        int d = name.indexOf('$');
        int hash = name.indexOf('-');
        if (hash > 0 && (d < 0 || hash < d)) d = hash;
        return d > 0 ? name.substring(0, d) : name;
    }

    /** Whether {@code m} holds the marker of inline function {@code name}'s copied body. */
    static boolean marks(MethodNode m, String name) {
        return m.localVariables != null && m.localVariables.stream().anyMatch(v -> v.name.equals(INLINE_MARKER + name));
    }

    private static boolean compilerOwner(String owner) {
        for (String c : COMPILER_OWNERS) if (owner.startsWith(c)) return true;
        return false;
    }

    /** The next token spelling {@code name} on {@code line} (or the line after or before). */
    /** The name of a constructor's call: the next one written as a call, before one that is a type or a cast. */
    private @Nullable Tok takeNew(int line, String name) {
        for (int l : new int[] {line, line + 1, line + 2, line - 1}) {
            List<Tok> made = new ArrayList<>(src.byLine.getOrDefault(l, List.of()));
            made.removeIf(t -> !t.text().equals(name) || src.claimed.contains(t) || !constructs(t));
            if (made.isEmpty()) continue;
            int i = src.cursor.merge(l + "\0new " + name, 1, Integer::sum) - 1;
            return made.get(Math.min(i, made.size() - 1));
        }
        return take(line, name);
    }

    private boolean constructs(Tok t) {
        if (src.kotlin) return src.after(t.end()) == '(';
        Tok p = src.prev(t);
        while (p != null && src.before(t.start()) == '.') {
            t = p;
            p = src.prev(t);
        }
        return p != null && p.text().equals("new");
    }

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
