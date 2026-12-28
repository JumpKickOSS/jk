// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.pack.LangClasses.Shape;
import cc.jumpkick.pack.LangSource.Tok;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.objectweb.asm.tree.ClassNode;

/** The class a name in a Kotlin or Groovy source means, by its package and its imports, among the classes the compile saw. */
final class LangNames {

    private static final Pattern IMPORT = Pattern.compile(
            "(?m)^[ \\t]*import\\s+(?:static\\s+)?([\\w.]+?)(\\.\\*)?(?:\\s+as\\s+(\\w+))?[ \\t]*;?[ \\t]*$");

    /** The packages whose classes a source names without an import. */
    private static final List<String> DEFAULT_PACKAGES = List.of("java/lang/", "java/util/", "java/io/");

    private final LangSource src;
    private final LangClasses cls;

    /** What an import names, by the name the source writes it with. */
    final Map<String, String[]> imported = new HashMap<>();

    /** The packages and classes imported whole. */
    final List<String[]> stars = new ArrayList<>();

    private final Map<String, @Nullable String> types = new HashMap<>();

    LangNames(LangSource src, LangClasses cls) {
        this.src = src;
        this.cls = cls;
        Matcher m = IMPORT.matcher(src.code);
        while (m.find()) {
            String[] parts = m.group(1).split("\\.");
            if (m.group(2) != null) stars.add(parts);
            else imported.put(m.group(3) != null ? m.group(3) : parts[parts.length - 1], parts);
        }
    }

    /** The names before {@code t} joined to it by dots, outermost first; none when it stands alone. */
    List<Tok> qualifier(Tok t) {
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

    /** The class {@code chain} names, null when it names none the compile saw. */
    @Nullable
    String type(List<Tok> chain) {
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

    /** Whether the simple name {@code name} is more than one class here, each in its own class's body. */
    boolean several(String name) {
        Set<String> found = new HashSet<>();
        String own = known(src.pkg.isEmpty() ? name : src.pkg.replace('.', '/') + "/" + name);
        if (own != null) found.add(own);
        for (ClassNode cn : src.classes) {
            if (cls.simpleName(cn.name).equals(name)) found.add(cn.name);
            for (Shape s : cls.supertypes(cn.name)) {
                String nested = known(s.name() + "$" + name);
                if (nested != null) found.add(nested);
            }
        }
        return found.size() > 1;
    }

    /** The class whose dotted name is the first {@code n} of {@code parts}, nested names joined by {@code $}. */
    @Nullable
    String classNamed(String[] parts, int n) {
        for (int top = n; top >= 1; top--) {
            StringBuilder b = new StringBuilder(parts[0]);
            for (int i = 1; i < n; i++) b.append(i < top ? '/' : '$').append(parts[i]);
            String found = known(b.toString());
            if (found != null) return found;
        }
        return null;
    }

    static boolean typeLike(String name) {
        return Character.isUpperCase(name.charAt(0));
    }

    private @Nullable String known(String name) {
        return cls.shape(name) != null ? name : null;
    }
}
