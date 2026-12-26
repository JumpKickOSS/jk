// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.util.HashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.objectweb.asm.tree.ClassNode;
import org.objectweb.asm.tree.MethodNode;

/**
 * The classes kotlinc writes anew for each call of an inline function whose body holds a lambda or
 * an object ({@code xs.sortedBy { it.name }}): a copy of the function's class with the caller's
 * lambda in it, named for the caller ({@code Shop$sorted$$inlined$sortedBy$1}). Its source file is
 * the inline function's, often a library's, so it is placed by the class it is named for.
 */
final class LangCopies {

    private static final String COPIED = "$$inlined$";

    /** Where a copy was asked for: the class whose source holds the call, and the method when it is known. */
    record Caller(ClassNode in, @Nullable MethodNode method) {}

    private final Map<String, ClassNode> compiled = new HashMap<>();

    LangCopies(List<ClassNode> nodes) {
        for (ClassNode cn : nodes) compiled.put(cn.name, cn);
    }

    static boolean copied(String name) {
        return name.contains(COPIED);
    }

    /** The caller {@code copy} was written for; null when no class of the compile is it. */
    @Nullable
    Caller caller(ClassNode copy) {
        ClassNode at = copy;
        // A copy inside a copy (Flow.map's collector) is enclosed by it.
        for (int hops = 0; hops < 10 && at.outerClass != null; hops++) {
            ClassNode outer = compiled.get(at.outerClass);
            if (outer == null) break;
            if (!copied(outer.name)) return new Caller(outer, method(outer, at.outerMethod, at.outerMethodDesc));
            at = outer;
        }
        String name = copy.name.substring(0, copy.name.indexOf(COPIED));
        String rest = "";
        for (int d = name.length(); d > 0; d = name.lastIndexOf('$', d - 1)) {
            ClassNode in = compiled.get(name.substring(0, d));
            if (in != null) return new Caller(in, method(in, rest, null));
            int from = name.lastIndexOf('$', d - 1) + 1;
            rest = name.substring(from, d);
        }
        return null;
    }

    /** The method of this name and descriptor (null: any), when there is one alone. */
    private static @Nullable MethodNode method(ClassNode in, @Nullable String name, @Nullable String desc) {
        MethodNode found = null;
        for (MethodNode m : in.methods) {
            if (!m.name.equals(name) || desc != null && !m.desc.equals(desc)) continue;
            if (found != null) return null;
            found = m;
        }
        return found;
    }
}
