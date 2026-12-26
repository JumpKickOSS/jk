// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.pack.LangClasses.Shape;
import cc.jumpkick.pack.LangSource.Tok;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.objectweb.asm.Opcodes;
import org.objectweb.asm.tree.ClassNode;
import org.objectweb.asm.tree.FieldNode;

/**
 * The reads of constants a compiler copied into a Kotlin or Groovy class, for {@link LangFacts}. A
 * {@code static final} field with a constant value leaves nothing in its reader's code but the
 * value, so each read is found by the source's names: after a class ({@code
 * Limits.MAX}), imported by name, through a star import of its class, or inherited. The class is the
 * one the name means by the source's package and imports, read from the classes the compile saw.
 * These are leads, not what a compiler bound: inferred, so an answer that lists one, or a constant
 * one may read, is not called complete.
 */
final class LangConstants {

    /** The context of a read the compiler copied: answers name it. */
    static final String COPIED = "a constant copied by the compiler";

    private static final Pattern IMPORT = Pattern.compile(
            "(?m)^[ \\t]*import\\s+(?:static\\s+)?([\\w.]+?)(\\.\\*)?(?:\\s+as\\s+(\\w+))?[ \\t]*;?[ \\t]*$");

    /** The packages whose classes a source names without an import. */
    private static final List<String> DEFAULT_PACKAGES = List.of("java/lang/", "java/util/", "java/io/");

    private final LangSource src;
    private final LangClasses cls;

    /** What an import names, by the name the source writes it with. */
    private final Map<String, String[]> imported = new HashMap<>();

    /** The packages and classes imported whole. */
    private final List<String[]> stars = new ArrayList<>();

    private final Map<String, @Nullable String> types = new HashMap<>();

    LangConstants(LangSource src, LangClasses cls) {
        this.src = src;
        this.cls = cls;
        Matcher m = IMPORT.matcher(src.code);
        while (m.find()) {
            String[] parts = m.group(1).split("\\.");
            if (m.group(2) != null) stars.add(parts);
            else imported.put(m.group(3) != null ? m.group(3) : parts[parts.length - 1], parts);
        }
    }

    /** Adds a lead for every constant the source names; {@code holders} are the declarations its lines' code is in. */
    void read(Map<Integer, String> holders) {
        Map<String, Set<String>> bare = new HashMap<>();
        for (Tok t : src.toks) {
            if (src.claimed.contains(t) || src.after(t.end()) == '(') continue;
            List<Tok> chain = qualifier(t);
            Set<String> to = new LinkedHashSet<>();
            if (chain.isEmpty()) {
                to = bare.computeIfAbsent(t.text(), this::inScope);
            } else {
                String owner = type(chain);
                if (owner != null) {
                    String field = constant(owner, t.text());
                    if (field != null) to.add(field);
                } else if (typeLike(chain.getLast().text())) {
                    unresolved(t, holders);
                }
            }
            String span = src.span(t.start(), t.end());
            for (String field : to) {
                if (src.bound(field, span)) continue; // the code reads it: nothing was copied
                src.ref(holders.get(t.line()), field, "read", span, COPIED, "inferred");
            }
        }
    }

    /** A name after one like a type's that is no class the compile saw (a type alias): any constant of that name. */
    private void unresolved(Tok t, Map<Integer, String> holders) {
        src.namedConstant(holders.get(t.line()), t.text(), src.span(t.start(), t.end()), COPIED);
    }

    /** The names before {@code t} joined to it by dots, outermost first; none when it stands alone. */
    private List<Tok> qualifier(Tok t) {
        List<Tok> out = new ArrayList<>();
        Tok at = t;
        for (Tok p = src.prev(at);
                p != null && src.code.substring(p.end(), at.start()).strip().equals(".");
                p = src.prev(at)) {
            out.addFirst(p);
            at = p;
        }
        // A dot with no name before it follows a value (a call, an index): no class.
        return out.isEmpty() || src.before(at.start()) != '.' ? out : List.of();
    }

    /** The constants the bare name {@code name} may mean: imported, in a class imported whole, or inherited. */
    private Set<String> inScope(String name) {
        Set<String> out = new LinkedHashSet<>();
        String[] parts = imported.get(name);
        if (parts != null && parts.length > 1) {
            String owner = classNamed(parts, parts.length - 1);
            if (owner != null) add(out, constant(owner, parts[parts.length - 1]));
        }
        for (String[] star : stars) {
            String owner = classNamed(star, star.length);
            if (owner != null) add(out, constant(owner, name));
        }
        for (ClassNode cn : src.classes) add(out, constant(cn.name, name));
        return out;
    }

    private static void add(Set<String> to, @Nullable String field) {
        if (field != null) to.add(field);
    }

    /** The class {@code chain} names, null when it names none the compile saw. */
    private @Nullable String type(List<Tok> chain) {
        StringBuilder key = new StringBuilder();
        for (Tok t : chain) key.append(key.isEmpty() ? "" : ".").append(t.text());
        return types.computeIfAbsent(key.toString(), k -> resolve(k.split("\\.")));
    }

    private @Nullable String resolve(String[] names) {
        String head = head(names[0]);
        for (int i = 1; head != null && i < names.length; i++) head = known(head + "$" + names[i]);
        if (head != null || !typeLike(names[names.length - 1])) return head;
        return classNamed(names, names.length);
    }

    /** The class the simple name {@code name} means in this source, by Kotlin's and Groovy's order. */
    private @Nullable String head(String name) {
        String[] parts = imported.get(name);
        if (parts != null) return classNamed(parts, parts.length);
        for (ClassNode cn : src.classes) if (cls.simpleName(cn.name).equals(name)) return cn.name;
        String own = known(src.pkg.isEmpty() ? name : src.pkg.replace('.', '/') + "/" + name);
        // A value's name far more often than a class's: not looked for in every jar.
        if (own != null || !typeLike(name)) return own;
        for (ClassNode cn : src.classes) {
            String nested = known(cn.name + "$" + name);
            if (nested != null) return nested;
            for (Shape s : cls.supertypes(cn.name)) {
                nested = known(s.name() + "$" + name);
                if (nested != null) return nested;
            }
        }
        for (String[] star : stars) {
            String in = known(String.join("/", star) + "/" + name);
            String owner = in != null ? null : classNamed(star, star.length);
            if (owner != null) in = known(owner + "$" + name);
            if (in != null) return in;
        }
        for (String pkg : DEFAULT_PACKAGES) {
            String in = known(pkg + name);
            if (in != null) return in;
        }
        return null;
    }

    /** The class whose dotted name is the first {@code n} of {@code parts}, nested names joined by {@code $}. */
    private @Nullable String classNamed(String[] parts, int n) {
        for (int top = n; top >= 1; top--) {
            StringBuilder b = new StringBuilder(parts[0]);
            for (int i = 1; i < n; i++) b.append(i < top ? '/' : '$').append(parts[i]);
            String found = known(b.toString());
            if (found != null) return found;
        }
        return null;
    }

    private static boolean typeLike(String name) {
        return Character.isUpperCase(name.charAt(0));
    }

    private @Nullable String known(String name) {
        return cls.shape(name) != null ? name : null;
    }

    /** The id of the constant {@code name} on class {@code owner} or what it inherits from; null when there is none. */
    private @Nullable String constant(String owner, String name) {
        Shape own = cls.shape(owner);
        if (own == null) return null;
        List<Shape> all = new ArrayList<>(List.of(own));
        all.addAll(cls.supertypes(owner));
        for (Shape s : all) {
            for (FieldNode f : s.fields()) {
                if (!f.name.equals(name)) continue;
                boolean copied = f.value != null && (f.access & Opcodes.ACC_STATIC) != 0;
                return copied ? cls.fieldId(s.name(), name) : null;
            }
        }
        return null;
    }
}
