// SPDX-License-Identifier: Apache-2.0
package jkbench;

import java.lang.classfile.ClassFile;
import java.lang.classfile.ClassModel;
import java.lang.classfile.ClassTransform;
import java.lang.classfile.CodeBuilder;
import java.lang.classfile.CodeElement;
import java.lang.classfile.CodeTransform;
import java.lang.classfile.MethodTransform;
import java.lang.constant.ClassDesc;
import java.lang.constant.MethodTypeDesc;
import java.lang.instrument.ClassFileTransformer;
import java.lang.instrument.Instrumentation;
import java.security.ProtectionDomain;
import java.util.Map;
import java.util.Set;

/**
 * A measurement aid for docs/spikes/lazy-graph-facts.md (TestLazyFactsSpike), never shipped: a
 * Java agent for the pack's javac worker that records every javac task the worker makes (its
 * options and sources) to the file named by the agent argument, one JSON object per line, so a
 * replay can run the same compiles as a facts-only pass. It prepends a call to {@link Hook#log}
 * to JavacTool.getTask. The jar is on the boot class path (its manifest), so jdk.compiler can be
 * made to read the class.
 */
public final class Agent {
    private Agent() {}

    static final String TOOL = "com/sun/tools/javac/api/JavacTool";

    public static void premain(String arg, Instrumentation inst) throws Exception {
        Hook.open(arg);
        Module compiler = ModuleLayer.boot().findModule("jdk.compiler").orElseThrow();
        inst.redefineModule(compiler, Set.of(Hook.class.getModule()), Map.of(), Map.of(), Set.of(), Map.of());
        ClassFileTransformer t = new ClassFileTransformer() {
            @Override
            public byte[] transform(Module m, ClassLoader l, String name, Class<?> c, ProtectionDomain pd, byte[] bytes) {
                if (!TOOL.equals(name)) return null;
                try {
                    return hook(bytes);
                } catch (Throwable e) {
                    System.err.println("jkbench: JavacTool not hooked: " + e);
                    return null;
                }
            }
        };
        inst.addTransformer(t, true);
        for (Class<?> c : inst.getAllLoadedClasses()) {
            if (c.getName().equals(TOOL.replace('/', '.'))) inst.retransformClasses(c);
        }
    }

    static byte[] hook(byte[] bytes) {
        ClassFile cf = ClassFile.of();
        ClassModel cm = cf.parse(bytes);
        CodeTransform prepend = new CodeTransform() {
            @Override
            public void atStart(CodeBuilder b) {
                b.aload(2).aload(4).aload(6).invokestatic(
                        ClassDesc.of("jkbench.Hook"),
                        "log",
                        MethodTypeDesc.ofDescriptor("(Ljava/lang/Object;Ljava/lang/Iterable;Ljava/lang/Iterable;)V"));
            }

            @Override
            public void accept(CodeBuilder b, CodeElement e) {
                b.with(e);
            }
        };
        return cf.transformClass(cm, ClassTransform.transformingMethods(
                mm -> mm.methodName().equalsString("getTask")
                        && mm.methodTypeSymbol().parameterCount() == 6
                        && mm.methodTypeSymbol().returnType().descriptorString().equals("Lcom/sun/source/util/JavacTask;"),
                MethodTransform.transformingCode(prepend)));
    }
}
