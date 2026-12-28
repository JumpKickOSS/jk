// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.pack.LangClasses.Shape;
import cc.jumpkick.pack.LangSource.Tok;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import java.util.function.Function;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.objectweb.asm.tree.ClassNode;
import org.objectweb.asm.tree.FieldNode;
import org.objectweb.asm.tree.LocalVariableNode;
import org.objectweb.asm.tree.MethodNode;

/**
 * The types of the workspace a Kotlin or Groovy source spells where no instruction names them, for
 * {@link LangFacts}: the type of a local, a type argument, a lambda's parameter, a cast the
 * compiler left out. The source compiled, so a type's name in it is the class its package and
 * imports give it ({@link LangNames}): these are facts. A name that may be a value's here (a
 * member, a variable or an argument of the same spelling, a type parameter), or more than one class
 * of the file, is left out.
 */
final class LangTypeNames {

    /** A type parameter in a generic signature: its name before its bound. */
    private static final Pattern TYPE_PARAMETER = Pattern.compile("(?:^<|;)(\\w+):");

    private final LangSource src;
    private final LangClasses cls;
    private final LangNames names;

    LangTypeNames(LangSource src, LangClasses cls, LangNames names) {
        this.src = src;
        this.cls = cls;
        this.names = names;
    }

    /** Adds a use for every type named where nothing is bound yet; {@code holder} is the declaration a name stands in. */
    void read(Function<Tok, @Nullable String> holder) {
        Set<String> values = values();
        for (Tok t : src.toks) {
            if (!LangNames.typeLike(t.text()) || src.claimed.contains(t) || values.contains(t.text())) continue;
            String span = src.span(t.start(), t.end());
            if (src.boundAt(span) || key(t)) continue;
            List<Tok> chain = new ArrayList<>(names.qualifier(t));
            if (chain.isEmpty() && (src.before(t.start()) == '.' || names.several(t.text()))) continue;
            chain.add(t);
            String type = names.type(chain);
            Shape shape = type == null ? null : cls.shape(type);
            if (shape == null || !shape.origin()[0].isEmpty()) continue; // a library's
            if (!cls.simpleName(type).equals(t.text())) continue; // an import's alias
            String to = cls.typeId(type);
            if (to != null) src.ref(holder.apply(t), to, "type", span, null, null);
        }
    }

    /** Whether {@code t} names an argument ({@code f(Name = 1)}), a map's key ({@code [Name: 1]}) or a case. */
    private boolean key(Tok t) {
        char before = src.before(t.start());
        char after = src.after(t.end());
        Tok p = src.prev(t);
        if (p != null && p.text().equals("case")) return true;
        if (before != '(' && before != ',' && before != '[') return false;
        if (src.kotlin) return after == '=';
        return after == ':' && src.code.charAt(src.code.indexOf(':', t.end()) + 1) != ':';
    }

    /** The names this source's code has for values and type parameters. */
    private Set<String> values() {
        Set<String> out = new HashSet<>();
        for (ClassNode cn : src.classes) {
            typeParameters(cn.signature, out);
            for (FieldNode f : cn.fields) out.add(f.name);
            for (MethodNode m : cn.methods) {
                out.add(m.name);
                typeParameters(m.signature, out);
                if (m.localVariables == null) continue;
                for (LocalVariableNode v : m.localVariables) out.add(v.name);
            }
        }
        return out;
    }

    private static void typeParameters(@Nullable String signature, Set<String> out) {
        if (signature == null || !signature.startsWith("<")) return;
        Matcher m = TYPE_PARAMETER.matcher(signature);
        while (m.find()) out.add(m.group(1));
    }
}
