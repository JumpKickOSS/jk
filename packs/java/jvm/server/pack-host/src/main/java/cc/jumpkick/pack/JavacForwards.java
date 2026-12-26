// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.pack.LangClasses.Member;
import java.io.IOException;
import java.io.InputStream;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import javax.lang.model.element.Element;
import javax.lang.model.element.ElementKind;
import javax.lang.model.element.ExecutableElement;
import javax.lang.model.element.TypeElement;
import javax.lang.model.element.VariableElement;
import javax.lang.model.type.ArrayType;
import javax.lang.model.type.DeclaredType;
import javax.lang.model.type.TypeKind;
import javax.lang.model.type.TypeMirror;
import javax.lang.model.util.Elements;
import javax.lang.model.util.Types;
import javax.tools.FileObject;
import org.jspecify.annotations.Nullable;
import org.objectweb.asm.ClassReader;
import org.objectweb.asm.tree.ClassNode;

/**
 * The methods javac binds a Java call to in a Kotlin or Groovy class whose compiler wrote them only
 * to pass the call on ({@link LangForwards}): no source declares them, so the call is of what they
 * forward to, as it is when Kotlin or Groovy makes it.
 */
final class JavacForwards {

    private final Elements elements;
    private final Types types;
    private final Map<TypeElement, Map<String, Member>> read = new HashMap<>(); // one compile, one thread

    JavacForwards(Elements elements, Types types) {
        this.elements = elements;
        this.types = types;
    }

    /** The method a source has for {@code called}: itself, but for a forwarding one its target. */
    ExecutableElement written(ExecutableElement called) {
        ExecutableElement m = called;
        for (int hops = 0; hops < 10; hops++) {
            if (m.getKind() != ElementKind.METHOD || !(m.getEnclosingElement() instanceof TypeElement t)) return m;
            Map<String, Member> forwards = read.get(t);
            if (forwards == null) read.put(t, forwards = forwards(t));
            if (forwards.isEmpty()) return m;
            Member to = forwards.get(m.getSimpleName() + descriptor(m));
            ExecutableElement next = to == null ? null : find(to);
            if (next == null || next.equals(m)) return m;
            m = next;
        }
        return called;
    }

    private @Nullable ExecutableElement find(Member to) {
        TypeElement t = elements.getTypeElement(to.owner().replace('/', '.').replace('$', '.'));
        if (t == null) return null;
        for (Element e : elements.getAllMembers(t)) {
            if (e.getKind() == ElementKind.METHOD
                    && e.getSimpleName().contentEquals(to.name())
                    && descriptor((ExecutableElement) e).equals(to.desc())) return (ExecutableElement) e;
        }
        return null;
    }

    private Map<String, Member> forwards(TypeElement t) {
        if (!t.getKind().isClass() || !kotlinOrGroovy(t)) return Map.of();
        FileObject file = JavacGraphNames.classfile(t);
        if (file == null
                || !file.getName().endsWith(".class")
                        && !file.toUri().toString().endsWith(".class")) return Map.of();
        try (InputStream in = file.openInputStream()) {
            ClassNode cn = new ClassNode();
            new ClassReader(in).accept(cn, ClassReader.SKIP_FRAMES);
            return LangForwards.of(cn);
        } catch (IOException | RuntimeException unreadable) {
            return Map.of();
        }
    }

    private boolean kotlinOrGroovy(TypeElement t) {
        for (var a : t.getAnnotationMirrors()) if (named(a.getAnnotationType(), "kotlin.Metadata")) return true;
        for (TypeElement c = t; c != null; ) {
            for (TypeMirror i : c.getInterfaces()) if (named(i, "groovy.lang.GroovyObject")) return true;
            c = c.getSuperclass() instanceof DeclaredType up && up.asElement() instanceof TypeElement s ? s : null;
        }
        return false;
    }

    private static boolean named(TypeMirror t, String name) {
        return t instanceof DeclaredType d
                && d.asElement() instanceof TypeElement e
                && e.getQualifiedName().contentEquals(name);
    }

    private String descriptor(ExecutableElement m) {
        StringBuilder b = new StringBuilder("(");
        List<? extends VariableElement> ps = m.getParameters();
        for (VariableElement p : ps) type(b, types.erasure(p.asType()));
        type(b.append(')'), types.erasure(m.getReturnType()));
        return b.toString();
    }

    private void type(StringBuilder b, TypeMirror t) {
        if (t.getKind() == TypeKind.ARRAY) {
            type(b.append('['), ((ArrayType) t).getComponentType());
        } else if (t instanceof DeclaredType d && d.asElement() instanceof TypeElement e) {
            b.append('L')
                    .append(elements.getBinaryName(e).toString().replace('.', '/'))
                    .append(';');
        } else {
            b.append(
                    switch (t.getKind()) {
                        case BOOLEAN -> 'Z';
                        case BYTE -> 'B';
                        case CHAR -> 'C';
                        case SHORT -> 'S';
                        case INT -> 'I';
                        case LONG -> 'J';
                        case FLOAT -> 'F';
                        case DOUBLE -> 'D';
                        case VOID -> 'V';
                        default -> '?';
                    });
        }
    }
}
