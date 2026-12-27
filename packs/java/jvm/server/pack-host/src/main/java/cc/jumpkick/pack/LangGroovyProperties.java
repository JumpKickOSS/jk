// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.pack.LangClasses.Shape;
import cc.jumpkick.pack.LangSource.Tok;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.objectweb.asm.Opcodes;
import org.objectweb.asm.Type;
import org.objectweb.asm.tree.AbstractInsnNode;
import org.objectweb.asm.tree.AnnotationNode;
import org.objectweb.asm.tree.ClassNode;
import org.objectweb.asm.tree.FieldNode;
import org.objectweb.asm.tree.InvokeDynamicInsnNode;
import org.objectweb.asm.tree.LdcInsnNode;
import org.objectweb.asm.tree.MethodInsnNode;
import org.objectweb.asm.tree.MethodNode;
import org.objectweb.asm.tree.VarInsnNode;

/**
 * The property reads and writes dynamic Groovy makes by name at run time, for {@link LangCodeRefs}:
 * {@code b.code} and Groovy 6's {@code b.code = x} ({@code invokedynamic}s named {@code getProperty}
 * and {@code setProperty}), an earlier Groovy's writes and the spread, super and {@code .@field}
 * forms (static calls of Groovy's {@code ScriptBytecodeAdapter}),
 * the named arguments of {@code new Part(code: 'x')}, and the maps made an object ({@code [code: 'x']
 * as Part}).
 *
 * <p>As with calls, a use is bound when the receiver's run-time class is known ({@link
 * GroovyTypes}), and a lead under the context {@code dynamic Groovy} otherwise: on the property of
 * the type the code shows, or, with no such type, on every property and accessor of the name, for
 * the linker to grade. A use is of the accessor that runs and of the property's field. One whose name
 * is made at run time ({@code b."$name"}) is a lead on every property it may be of.
 */
final class LangGroovyProperties {

    private static final String ADAPTER = "org/codehaus/groovy/runtime/ScriptBytecodeAdapter";

    private static final String MAP = "java/util/Map";

    private static final Pattern ACCESS =
            Pattern.compile("(get|set)(?:GroovyObject)?(Property|Field)(OnSuper)?(Safe|SpreadSafe)?");

    private static final String DYNAMIC = LangCodeRefs.DYNAMIC;

    private final LangSource src;
    private final LangClasses cls;
    private final GroovyTypes types;
    private final Map<String, Integer> cursor = new HashMap<>();

    LangGroovyProperties(LangSource src, LangClasses cls, GroovyTypes types) {
        this.src = src;
        this.cls = cls;
        this.types = types;
    }

    /** What the code shows of a receiver: its class, whether that is the run-time one, a class literal, {@code this}. */
    private record Receiver(@Nullable String type, boolean exact, boolean literal, boolean self) {}

    /** Reads {@code call} when it is a property or field access of Groovy's run time. */
    boolean adapter(ClassNode cn, MethodNode m, MethodInsnNode call, int line, @Nullable String from) {
        if (!call.owner.equals(ADAPTER)) return false;
        Matcher a = ACCESS.matcher(call.name);
        if (!a.matches()) return false;
        String name = types.constant(m, call);
        boolean write = a.group(1).equals("set");
        boolean field = a.group(2).equals("Field");
        Receiver r;
        if ("SpreadSafe".equals(a.group(4))) r = new Receiver(null, false, false, false); // of each element
        else if (a.group(3) != null) r = new Receiver(cn.superName, false, false, true);
        else r = receiver(cn, m, types.producer(m, call, 1), types.operand(cn, m, call, 1));
        if (name != null) access(cn, r, name, write, field, line, from);
        else computed(r, types.prefix(m, call), write, field, line, from);
        return true;
    }

    /** Reads {@code call} when it makes an object of a class of a value: {@code [code: 'x'] as Part}. */
    boolean coercion(ClassNode cn, MethodNode m, MethodInsnNode call, int line, @Nullable String from) {
        if (!call.owner.equals(ADAPTER) || !call.name.equals("asType") && !call.name.equals("castToType")) return false;
        if (!(types.producer(m, call, 0) instanceof LdcInsnNode ldc) || !(ldc.cst instanceof Type to)) return false;
        coercion(cn, m, call, 1, to, call.name.equals("asType"), line, from);
        return true;
    }

    /** The object of class {@code to} that {@code at} makes of the value {@code depth} below the top of its stack. */
    private void coercion(
            ClassNode cn,
            MethodNode m,
            AbstractInsnNode at,
            int depth,
            Type to,
            boolean as,
            int line,
            @Nullable String from) {
        GroovyTypes.Known known = types.operand(cn, m, at, depth);
        // "as" is written for a value of another class; a declared type's cast is at every assignment.
        if (known == null ? as : types.isSubtype(known.type(), MAP))
            coerced(to, types.keys(m, types.producer(m, at, depth)), line, from);
    }

    /** Reads {@code indy} when it is a property read or write, or a constructor call with named arguments. */
    boolean indy(
            ClassNode cn,
            MethodNode m,
            InvokeDynamicInsnNode indy,
            String name,
            @Nullable Type literal,
            int line,
            @Nullable String from) {
        Type[] args = Type.getArgumentTypes(indy.desc);
        if (indy.name.equals("init")) {
            if (literal == null || args.length != 2) return true;
            AbstractInsnNode given = types.producer(m, indy, 0);
            GroovyTypes.Known known = types.operand(cn, m, indy, 0);
            // A value of no shown class is a map where no constructor takes one argument.
            if (known == null ? takesOne(literal) : !types.isSubtype(known.type(), MAP)) return true;
            if (types.keys(m, given) != null) namedArguments(literal, line, from);
            else coerced(literal, null, line, from);
            return true;
        }
        if (indy.name.equals("cast")) {
            coercion(cn, m, indy, 0, Type.getReturnType(indy.desc), false, line, from);
            return true;
        }
        if (name.equals("asType")
                && args.length == 2
                && types.producer(m, indy, 0) instanceof LdcInsnNode ldc
                && ldc.cst instanceof Type to) {
            coercion(cn, m, indy, 1, to, true, line, from);
            return false; // a call as well, of a method of the workspace when it is written so
        }
        boolean write = indy.name.equals("setProperty");
        if (!write && !indy.name.equals("getProperty") || name.isEmpty()) return false;
        if (args.length != (write ? 2 : 1)) return false;
        Receiver r;
        if (literal != null) {
            r = new Receiver(literal.getInternalName(), true, true, false);
        } else {
            r = receiver(cn, m, types.producer(m, indy, args.length - 1), types.operand(cn, m, indy, args.length - 1));
            String shown = args[0].getSort() == Type.OBJECT ? args[0].getInternalName() : null;
            if (shown != null
                    && !shown.equals("java/lang/Object")
                    && (r.type == null || !r.exact && !types.isSubtype(r.type, shown)))
                r = new Receiver(shown, types.isFinal(shown), false, r.self);
        }
        access(cn, r, name, write, false, line, from);
        return true;
    }

    private Receiver receiver(
            ClassNode cn, MethodNode m, @Nullable AbstractInsnNode made, GroovyTypes.@Nullable Known known) {
        if (made instanceof LdcInsnNode ldc && ldc.cst instanceof Type t && t.getSort() == Type.OBJECT)
            return new Receiver(t.getInternalName(), true, true, false);
        boolean self = made instanceof VarInsnNode v && v.var == 0 && (m.access & Opcodes.ACC_STATIC) == 0
                || known != null && known.type().equals(cn.name) && !known.exact();
        if (known == null || known.type().length() == 1) return new Receiver(null, false, false, self);
        return new Receiver(known.type(), known.exact(), false, self);
    }

    private void access(
            ClassNode cn, Receiver r, String name, boolean write, boolean field, int line, @Nullable String from) {
        Tok t = take(line, name, !r.self);
        String span = t != null ? src.span(t.start(), t.end()) : src.lineSpan(line);
        if (span == null) return;
        String owner = r.type;
        // A closure's bare name is its own, else of what is around it, or of a delegate it is given.
        if (owner != null && r.self) {
            while (owner != null && uses(owner, name, write, field, r.literal).isEmpty() && closure(owner))
                owner = types.outer(owner);
        }
        Map<String, String> found = owner == null ? Map.of() : uses(owner, name, write, field, r.literal);
        if (!found.isEmpty()) {
            boolean bound = r.exact && t != null && !types.intercepts(owner) && !answersItself(owner);
            boolean one = !overloaded(owner, name, write) || field;
            found.forEach((to, rel) -> src.ref(
                    from,
                    to,
                    rel,
                    span,
                    bound && one ? null : DYNAMIC,
                    bound && one ? null : one ? "inferred" : "ambiguous"));
            return;
        }
        // A type the code shows, which has no such property: none, unless a subclass may.
        if (owner != null && !closure(cn.name) && settled(owner, r)) return;
        String accessor = capitalized(name);
        src.namedField(from, name, write, span, DYNAMIC);
        if (field) return;
        src.namedCall(from, (write ? "set" : "get") + accessor, span, DYNAMIC, true);
        if (!write) src.namedCall(from, "is" + accessor, span, DYNAMIC, true);
    }

    /**
     * A use of a property whose name is made at run time, starting with {@code prefix}: a lead on each
     * property the receiver's type shows, and a use of whatever is named so in the types below it,
     * or in any type when none is shown ({@code Part#`get*`}, {@code `*`/`get*`}: the graph's names
     * for declarations by the start of their name).
     */
    private void computed(Receiver r, String prefix, boolean write, boolean field, int line, @Nullable String from) {
        String span = src.lineSpan(line);
        if (span == null) return;
        String owner = r.type;
        while (owner != null && r.self && closure(owner)) owner = types.outer(owner);
        if (owner != null && (cls.shape(owner) == null || owner.equals("java/lang/Object"))) owner = null;
        if (owner != null) {
            Map<String, String> found = new LinkedHashMap<>();
            for (String name : properties(owner, prefix)) found.putAll(uses(owner, name, write, field, r.literal));
            found.forEach((to, rel) -> src.ref(from, to, rel, span, DYNAMIC, "inferred"));
            if (settled(owner, r)) return;
        }
        String head = owner == null ? "java . . . `*`/" : cls.typeId(owner);
        if (head == null) return;
        String start = prefix.length() < 2 ? "" : prefix;
        src.ref(from, head + "`" + start + "*`.", write ? "write" : "read", span, DYNAMIC, "ambiguous");
        if (field) return;
        String accessor = start.isEmpty() ? "" : capitalized(start);
        for (String kind : write ? List.of("set") : List.of("get", "is"))
            src.ref(from, head + "`" + kind + accessor + "*`.", "call", span, DYNAMIC, "ambiguous");
    }

    /** The names of the properties of {@code owner} that start with {@code prefix}. */
    private Set<String> properties(String owner, String prefix) {
        Set<String> out = new TreeSet<>();
        for (Shape s : cls.lineage(owner, false)) {
            if (!cls.compiled(s)) continue;
            for (FieldNode f : s.fields()) if (!f.name.contains("$")) out.add(f.name);
            for (MethodNode m : s.methods()) {
                String p = LangFacts.propertyOf(m.name);
                if (p != null) out.add(m.name.startsWith("is") ? LangCodeRefs.lowerFirst(m.name.substring(2)) : p);
            }
        }
        out.remove("metaClass"); // every Groovy object's, its compiler's
        out.removeIf(p -> !p.startsWith(prefix));
        return out;
    }

    /**
     * A map made an object of class {@code made}: Groovy makes one and sets each property the map
     * names ({@code keys}; null when the code does not say: any of them), unless a constructor takes the map.
     */
    private void coerced(Type made, @Nullable List<String> keys, int line, @Nullable String from) {
        if (made.getSort() != Type.OBJECT) return;
        String owner = made.getInternalName();
        Shape s = cls.shape(owner);
        if (s == null || s.isInterface() || types.isSubtype(owner, MAP) || takesMap(s)) return;
        for (String name : keys == null ? properties(owner, "") : keys) {
            Tok t = keys == null ? null : key(line, name);
            String span = t != null ? src.span(t.start(), t.end()) : src.lineSpan(line);
            if (span == null) continue;
            uses(owner, name, true, false, false)
                    .forEach((to, rel) -> src.ref(from, to, rel, span, DYNAMIC, "inferred"));
        }
    }

    /** The key {@code name} of the map literal written nearest after {@code line}'s start. */
    private @Nullable Tok key(int line, String name) {
        for (int l = line; l <= Math.min(src.lines(), line + 40); l++) {
            for (Tok t : src.byLine.getOrDefault(l, List.of()))
                if (t.text().equals(name) && src.after(t.end()) == ':') return t;
        }
        return null;
    }

    private boolean takesOne(Type made) {
        Shape s = cls.shape(made.getInternalName());
        return s == null
                || s.methods().stream()
                        .anyMatch(m -> m.name.equals("<init>") && Type.getArgumentTypes(m.desc).length == 1);
    }

    private boolean takesMap(Shape s) {
        for (MethodNode m : s.methods()) {
            Type[] ps = Type.getArgumentTypes(m.desc);
            if (m.name.equals("<init>")
                    && ps.length == 1
                    && ps[0].getSort() == Type.OBJECT
                    && types.isSubtype(ps[0].getInternalName(), MAP)) return true;
        }
        return false;
    }

    /** Whether no value of the receiver has a property its type does not show: a key of a map, or a type that is what runs. */
    private boolean settled(String owner, Receiver r) {
        return cls.shape(owner) != null && (r.exact || types.isFinal(owner) || types.isSubtype(owner, MAP));
    }

    /** What a use of property {@code name} on {@code owner} is of: the relation of each symbol, none when it has no such property. */
    private Map<String, String> uses(String owner, String name, boolean write, boolean field, boolean onClass) {
        Map<String, String> out = new LinkedHashMap<>();
        String held = null;
        for (Shape s : cls.lineage(owner, false)) {
            for (FieldNode f : s.fields()) {
                if (held != null || !f.name.equals(name) || (f.access & Opcodes.ACC_SYNTHETIC) != 0) continue;
                if (onClass && (f.access & Opcodes.ACC_STATIC) == 0) continue;
                // Another class's private field is no property of this one.
                if (!field
                        && !s.name().equals(owner)
                        && (f.access & Opcodes.ACC_PRIVATE) != 0
                        && accessors(s, name, write).isEmpty()) continue;
                held = s.name();
            }
        }
        if (!field) {
            List<String> seen = new ArrayList<>();
            for (Shape s : cls.lineage(owner, false)) {
                for (MethodNode m : accessors(s, name, write)) {
                    if (onClass && (m.access & Opcodes.ACC_STATIC) == 0 || seen.contains(m.name + m.desc)) continue;
                    seen.add(m.name + m.desc);
                    String id = cls.calledId(s.name(), m.name, m.desc);
                    if (id != null) out.put(id, "call");
                }
            }
        }
        String id = held == null ? null : cls.fieldId(held, name);
        if (id != null) out.put(id, write ? "write" : "read");
        return out;
    }

    /** Whether {@code owner} has several setters of the property, so that the value's class decides. */
    private boolean overloaded(String owner, String name, boolean write) {
        Set<String> takes = new HashSet<>();
        if (write)
            for (Shape s : cls.lineage(owner, false)) for (MethodNode m : accessors(s, name, true)) takes.add(m.desc);
        return takes.size() > 1;
    }

    /** The accessors of property {@code name} that {@code s} itself holds. */
    private static List<MethodNode> accessors(Shape s, String name, boolean write) {
        String accessor = capitalized(name);
        List<MethodNode> out = new ArrayList<>();
        for (MethodNode m : s.methods()) {
            if ((m.access & Opcodes.ACC_SYNTHETIC) != 0) continue;
            int takes = Type.getArgumentTypes(m.desc).length;
            Type gives = Type.getReturnType(m.desc);
            boolean one = write
                    ? takes == 1 && m.name.equals("set" + accessor)
                    : takes == 0
                            && (m.name.equals("get" + accessor) && gives.getSort() != Type.VOID
                                    || m.name.equals("is" + accessor) && gives.getSort() == Type.BOOLEAN);
            if (one) out.add(m);
        }
        return out;
    }

    /** Whether {@code owner} answers property reads or writes with code its author wrote. */
    private boolean answersItself(String owner) {
        for (Shape s : cls.lineage(owner, false)) {
            if (s.name().startsWith("groovy/lang/")) continue;
            for (MethodNode m : s.methods()) {
                if (!m.name.equals("getProperty") && !m.name.equals("setProperty")) continue;
                if (!m.desc.startsWith("(Ljava/lang/String;")) continue;
                boolean generated = false;
                for (AnnotationNode a : LangFacts.annotations(m.visibleAnnotations, m.invisibleAnnotations))
                    generated |= a.desc.startsWith("Lgroovy/transform/");
                if (!generated) return true;
            }
        }
        return false;
    }

    private boolean closure(String type) {
        Shape s = cls.shape(type);
        return s != null && "groovy/lang/Closure".equals(s.superName());
    }

    /** {@code new Part(code: 'x')}: Groovy makes the object, then sets each property named, unless a constructor takes the map. */
    private void namedArguments(Type made, int line, @Nullable String from) {
        String owner = made.getInternalName();
        Shape s = cls.shape(owner);
        if (s == null || takesMap(s)) return;
        String simple = cls.simpleName(owner);
        for (Tok t : src.byLine.getOrDefault(line, List.of())) {
            Tok p = src.prev(t);
            if (!t.text().equals(simple) || p == null || !p.text().equals("new") || src.after(t.end()) != '(') continue;
            for (Tok key : keys(t)) {
                Map<String, String> found = uses(owner, key.text(), true, false, false);
                boolean bound = !types.intercepts(owner) && !answersItself(owner);
                String span = src.span(key.start(), key.end());
                found.forEach(
                        (to, rel) -> src.ref(from, to, rel, span, bound ? null : DYNAMIC, bound ? null : "inferred"));
            }
        }
    }

    /** The names before a colon in the argument list after {@code callee}. */
    private List<Tok> keys(Tok callee) {
        List<Tok> out = new ArrayList<>();
        int depth = 0;
        int next = callee.index() + 1;
        for (int i = src.code.indexOf('(', callee.end()); i >= 0 && i < src.code.length(); i++) {
            char c = src.code.charAt(i);
            if (c == '(' || c == '[' || c == '{') depth++;
            else if ((c == ')' || c == ']' || c == '}') && --depth == 0) break;
            while (next < src.toks.size() && src.toks.get(next).start() < i) next++;
            if (next == src.toks.size()) break;
            Tok t = src.toks.get(next);
            char before = src.before(t.start());
            if (t.start() == i && depth == 1 && (before == '(' || before == ',') && src.after(t.end()) == ':')
                out.add(t);
        }
        return out;
    }

    /** Groovy's name of a property's accessor after its prefix: a second capital keeps the first letter ({@code aName}). */
    private static String capitalized(String name) {
        if (name.length() > 1 && Character.isUpperCase(name.charAt(1))) return name;
        return Character.toUpperCase(name.charAt(0)) + name.substring(1);
    }

    /** The next token spelling {@code name} at {@code line}: after a dot when the receiver is written, when there is one. */
    private @Nullable Tok take(int line, String name, boolean dotted) {
        for (int l : new int[] {line, line + 1, line + 2, line - 1}) {
            List<Tok> all = new ArrayList<>();
            List<Tok> hits = new ArrayList<>();
            for (Tok t : src.byLine.getOrDefault(l, List.of())) {
                if (!t.text().equals(name) || src.claimed.contains(t) || src.after(t.end()) == '(') continue;
                char before = src.before(t.start());
                all.add(t);
                if ((before == '.' || before == '@') == dotted) hits.add(t);
            }
            if (hits.isEmpty()) hits = all;
            if (hits.isEmpty()) continue;
            int i = cursor.merge(l + "\0" + dotted + "\0" + name, 1, Integer::sum) - 1;
            return hits.get(Math.min(i, hits.size() - 1));
        }
        return null;
    }
}
