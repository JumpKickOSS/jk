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

    private final LangSource src;
    private final LangClasses cls;
    private final LangNames names;

    LangConstants(LangSource src, LangClasses cls, LangNames names) {
        this.src = src;
        this.cls = cls;
        this.names = names;
    }

    /** Adds a lead for every constant the source names; {@code holders} are the declarations its lines' code is in. */
    void read(Map<Integer, String> holders) {
        Map<String, Set<String>> bare = new HashMap<>();
        for (Tok t : src.toks) {
            if (src.claimed.contains(t) || src.after(t.end()) == '(') continue;
            List<Tok> chain = names.qualifier(t);
            Set<String> to = new LinkedHashSet<>();
            if (chain.isEmpty()) {
                to = bare.computeIfAbsent(t.text(), this::inScope);
            } else {
                String owner = names.type(chain);
                if (owner != null) {
                    String field = constant(owner, t.text());
                    if (field != null) to.add(field);
                } else if (LangNames.typeLike(chain.getLast().text())) {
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

    /** The constants the bare name {@code name} may mean: imported, in a class imported whole, or inherited. */
    private Set<String> inScope(String name) {
        Set<String> out = new LinkedHashSet<>();
        String[] parts = names.imported.get(name);
        if (parts != null && parts.length > 1) {
            String owner = names.classNamed(parts, parts.length - 1);
            if (owner != null) add(out, constant(owner, parts[parts.length - 1]));
        }
        for (String[] star : names.stars) {
            String owner = names.classNamed(star, star.length);
            if (owner != null) add(out, constant(owner, name));
        }
        for (ClassNode cn : src.classes) add(out, constant(cn.name, name));
        return out;
    }

    private static void add(Set<String> to, @Nullable String field) {
        if (field != null) to.add(field);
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
