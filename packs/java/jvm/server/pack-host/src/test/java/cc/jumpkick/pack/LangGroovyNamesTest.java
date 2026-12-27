// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.objectweb.asm.ClassReader;
import org.objectweb.asm.ClassWriter;
import org.objectweb.asm.Handle;
import org.objectweb.asm.Opcodes;
import org.objectweb.asm.tree.AbstractInsnNode;
import org.objectweb.asm.tree.ClassNode;
import org.objectweb.asm.tree.InvokeDynamicInsnNode;
import org.objectweb.asm.tree.MethodInsnNode;
import org.objectweb.asm.tree.MethodNode;

/**
 * Properties dynamic Groovy uses without a name in the instruction that does it: a name made at
 * run time, a map made an object, and a call site's name kept in the class's array. The classes are
 * written in Java, line for line, in the instructions Groovy 3 to 6 write.
 */
class LangGroovyNamesTest {

    private static final String IMPORTS = "package p; import org.codehaus.groovy.runtime.*;"
            + " import org.codehaus.groovy.runtime.callsite.CallSite;"
            + " import org.codehaus.groovy.runtime.typehandling.ShortTypeHandling; ";

    @TempDir
    Path dir;

    private Path classes;

    @BeforeEach
    void runtime() throws Exception {
        classes = dir.resolve("classes");
        compile(
                "org/codehaus/groovy/runtime/ScriptBytecodeAdapter",
                "package org.codehaus.groovy.runtime; import java.util.*;",
                "public class ScriptBytecodeAdapter {",
                "  public static void setProperty(Object v, Class<?> c, Object to, String name) {}",
                "  public static Object getProperty(Class<?> c, Object of, String name) { return null; }",
                "  public static Object getField(Class<?> c, Object of, String name) { return null; }",
                "  public static Object asType(Object v, Class<?> to) { return null; }",
                "  public static Object castToType(Object v, Class<?> to) { return null; }",
                "  public static Map<?, ?> createMap(Object[] kv) { return null; }",
                "}");
        compile(
                "org/codehaus/groovy/runtime/GStringImpl",
                "package org.codehaus.groovy.runtime;",
                "public class GStringImpl { public GStringImpl(Object[] values, String[] texts) {} }");
        compile(
                "org/codehaus/groovy/runtime/ArrayUtil",
                "package org.codehaus.groovy.runtime;",
                "public class ArrayUtil {",
                "  public static Object[] createArray(Object a, Object b, Object c, Object d) { return null; }",
                "}");
        compile(
                "org/codehaus/groovy/runtime/typehandling/ShortTypeHandling",
                "package org.codehaus.groovy.runtime.typehandling;",
                "public class ShortTypeHandling { public static String castToString(Object o) { return null; } }");
        compile(
                "org/codehaus/groovy/runtime/callsite/CallSite",
                "package org.codehaus.groovy.runtime.callsite;",
                "public interface CallSite {",
                "  Object call(Object on, Object a);",
                "  Object call(Object on, Object[] all);",
                "  Object callGetProperty(Object on);",
                "  Object callConstructor(Object type);",
                "}");
        compile(
                "p/Part",
                "package p; public class Part {",
                "  private String code; public int size;",
                "  public String getCode() { return code; }",
                "  public void setCode(String c) { code = c; }",
                "  public void add(Object a) {}",
                "  public void put(Object a, Object b, Object c, Object d) {} }");
        compile(
                "p/Indy",
                "package p; public class Indy {",
                "  static Object invoke$asType(Object v, Class<?> to) { return null; }",
                "  static Object init$(Class<?> of, java.util.Map<?, ?> v) { return null; }",
                "  static Object init$(Class<?> of, Object v) { return null; }",
                "  static Part cast$(java.util.Map<?, ?> v) { return null; }",
                "  static Part cast$(Object v) { return null; } }");
        compile("p/Word", "package p; public class Word { public String text; public Word(Object o) {} }");
        compile("p/Bolt", "package p; public final class Bolt extends Part {}");
    }

    @Test
    void aNameMadeAtRunTimeMayBeAnyPropertyOfTheReceiver() throws Exception {
        List<String> uses = uses(
                "  void w(Object q, Part t, String n) {",
                "    ScriptBytecodeAdapter.getProperty(Use.class, t, " + gstring("") + ");",
                "    ScriptBytecodeAdapter.setProperty(\"x\", Use.class, q, " + gstring("") + ");",
                "    ScriptBytecodeAdapter.getProperty(Use.class, new Bolt(), " + gstring("co") + ");",
                "    ScriptBytecodeAdapter.getField(Use.class, t, (String) (Object) n);",
                "    ScriptBytecodeAdapter.getProperty(Use.class, new java.util.HashMap<String, String>(), "
                        + gstring("") + ");",
                "  }");
        // On a type the code shows: its own properties, and any of the types below it.
        assertThat(at(uses, 3))
                .containsExactlyInAnyOrder(
                        "Part#code. read inferred",
                        "Part#getCode(). call inferred",
                        "Part#size. read inferred",
                        "Part#`*`. read ambiguous",
                        "Part#`get*`. call ambiguous",
                        "Part#`is*`. call ambiguous");
        // On a value of any type.
        assertThat(at(uses, 4)).containsExactlyInAnyOrder("`*`. write ambiguous", "`set*`. call ambiguous");
        // On a final class, of the properties the name's text can start.
        assertThat(at(uses, 5)).containsExactlyInAnyOrder("Part#code. read inferred", "Part#getCode(). call inferred");
        // A field, whatever its accessor.
        assertThat(at(uses, 6))
                .containsExactlyInAnyOrder(
                        "Part#code. read inferred", "Part#size. read inferred", "Part#`*`. read ambiguous");
        assertThat(at(uses, 7)).isEmpty(); // a map's key
    }

    @Test
    void aMapMadeAnObjectSetsWhatItNames() throws Exception {
        List<String> uses = uses(
                "  void w(Object q, java.util.Map<?, ?> m, Object n) {",
                "    ScriptBytecodeAdapter.asType(ScriptBytecodeAdapter.createMap(new Object[] {\"code\", \"x\"}), Part.class);",
                "    ScriptBytecodeAdapter.castToType(ScriptBytecodeAdapter.createMap(new Object[] {\"size\", q, \"code\", n}), Part.class);",
                "    ScriptBytecodeAdapter.asType(m, Part.class);",
                "    ScriptBytecodeAdapter.asType(ScriptBytecodeAdapter.createMap(new Object[] {n, \"x\"}), Bolt.class);",
                "    ScriptBytecodeAdapter.castToType(q, Part.class);",
                "    ScriptBytecodeAdapter.castToType(ScriptBytecodeAdapter.createMap(new Object[] {\"code\", \"x\"}), java.util.HashMap.class);",
                "  }");
        String[] all = {"Part#code. write inferred", "Part#setCode(String). call inferred", "Part#size. write inferred"
        };
        assertThat(at(uses, 3)).containsExactlyInAnyOrder(all[0], all[1]);
        assertThat(at(uses, 4)).containsExactlyInAnyOrder(all);
        assertThat(at(uses, 5)).containsExactlyInAnyOrder(all); // the keys are not shown
        assertThat(at(uses, 6)).containsExactlyInAnyOrder(all);
        assertThat(at(uses, 7)).isEmpty(); // every assignment to a typed variable looks so
        assertThat(at(uses, 8)).isEmpty();
    }

    /** The same, in the instructions a compile with {@code invokedynamic} gives. */
    @Test
    void aMapMadeAnObjectByInvokedynamic() throws Exception {
        List<String> uses = uses(
                "  void w(Object q, java.util.Map<?, ?> m, Object n) {",
                "    Indy.invoke$asType(ScriptBytecodeAdapter.createMap(new Object[] {\"code\", \"x\"}), Part.class);",
                "    Indy.cast$(ScriptBytecodeAdapter.createMap(new Object[] {\"size\", 3}));",
                "    Indy.invoke$asType(q, Part.class);",
                "    Indy.cast$(m);",
                "    Indy.cast$(q);",
                "    Indy.init$(Part.class, m);",
                "    Indy.init$(Part.class, q);",
                "    Indy.init$(Word.class, q);",
                "  }");
        String[] all = {"Part#code. write inferred", "Part#setCode(String). call inferred", "Part#size. write inferred"
        };
        assertThat(at(uses, 3)).containsExactlyInAnyOrder(all[0], all[1]);
        assertThat(at(uses, 4)).containsExactlyInAnyOrder(all[2]);
        assertThat(at(uses, 5)).containsExactlyInAnyOrder(all);
        assertThat(at(uses, 6)).containsExactlyInAnyOrder(all);
        assertThat(at(uses, 7)).isEmpty();
        assertThat(at(uses, 8)).containsExactlyInAnyOrder(all);
        assertThat(at(uses, 9)).containsExactlyInAnyOrder(all); // no constructor of Part takes q itself
        assertThat(at(uses, 10)).isEmpty();
    }

    @Test
    void codeCompiledWithoutInvokedynamicIsReadAsWithIt() throws Exception {
        List<String> uses = uses(
                "  static CallSite[] $getCallSiteArray() { return null; }",
                "  static void $createCallSiteArray_1(String[] n) { n[0] = \"code\"; n[1] = \"<$constructor$>\"; n[2] = \"add\"; n[3] = \"code\"; n[4] = \"put\"; }",
                "  void w(Object q, Part t) { CallSite[] s = $getCallSiteArray();",
                "    s[3].callGetProperty(s[1].callConstructor(Bolt.class));",
                "    s[2].call(s[1].callConstructor(Bolt.class), s[0].callGetProperty(q));",
                "    s[4].call(s[1].callConstructor(Part.class), ArrayUtil.createArray(q, q, t, t));",
                "    s[3].callGetProperty(Part.class);",
                "  }");
        assertThat(at(uses, 5)).contains("Part#code. read bound", "Part#getCode(). call bound");
        assertThat(at(uses, 6)).contains("Part#add(Object). call bound", "code read", "getCode call");
        assertThat(at(uses, 7)).contains("Part#put(`Object,Object,Object,Object`). call bound");
        assertThat(at(uses, 8)).noneMatch(u -> u.contains("ode")); // no static property
    }

    private static String gstring(String text) {
        return "(String) (Object) ShortTypeHandling.castToString(new GStringImpl(new Object[] {q}, new String[] {\""
                + text + "\", \"\"}))";
    }

    /** What {@code uses} has on {@code line}: the target, the relation and the grade, or a name mentioned. */
    private static List<String> at(List<String> uses, int line) {
        return uses.stream()
                .filter(u -> u.startsWith(line + " ") && !u.contains(" type "))
                .map(u -> u.replaceAll("^\\d+ (Use#w\\S+ )?", "").replace(" dynamic Groovy", ""))
                .filter(u -> !u.contains("<init>"))
                .toList();
    }

    /** The uses in a class {@code Use} of {@code body}, its second line the first of them, and of a source that says the same. */
    private List<String> uses(String... body) throws Exception {
        String text = "\n" + String.join("\n", body) + "\n}\n";
        compile("p/Use", IMPORTS + "public class Use {" + text);
        LangCopiesTest.source(classes.resolve("p/Use.class"), "Use.groovy", null);
        indy(classes.resolve("p/Use.class"));
        String said = text.replaceAll("(?m)^.*s\\[3].callGetProperty\\(s.*$", "new Bolt().code")
                .replaceAll("(?m)^.*s\\[2].call.*$", "new Bolt().add(q.code)")
                .replaceAll("(?m)^.*s\\[4].call.*$", "new Part().put(q, q, t, t)")
                .replaceAll("(?m)^.*s\\[3].callGetProperty\\(P.*$", "Part.code");
        return LangCopiesTest.facts(dir, classes, "src/p/Use.groovy", "package p; class Use {" + said);
    }

    /** Makes each call of {@code Indy.kind$name} in the class at {@code file} Groovy's {@code invokedynamic} of that kind and name. */
    private static void indy(Path file) throws Exception {
        ClassNode cn = new ClassNode();
        new ClassReader(Files.readAllBytes(file)).accept(cn, 0);
        Handle bsm = new Handle(
                Opcodes.H_INVOKESTATIC, "org/codehaus/groovy/vmplugin/v8/IndyInterface", "bootstrap", "()V", false);
        for (MethodNode m : cn.methods) {
            for (AbstractInsnNode in : m.instructions.toArray()) {
                if (!(in instanceof MethodInsnNode call) || !call.owner.equals("p/Indy")) continue;
                String[] name = call.name.split("\\$", 2);
                m.instructions.set(call, new InvokeDynamicInsnNode(name[0], call.desc, bsm, name[1], 0));
            }
        }
        ClassWriter cw = new ClassWriter(0);
        cn.accept(cw);
        Files.write(file, cw.toByteArray());
    }

    private void compile(String name, String... lines) throws Exception {
        LangCopiesTest.compile(classes, name, String.join("\n", lines));
    }
}
