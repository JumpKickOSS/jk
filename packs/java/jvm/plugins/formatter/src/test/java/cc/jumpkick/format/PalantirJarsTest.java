// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.format;

import static org.assertj.core.api.Assertions.assertThat;

import java.lang.classfile.ClassFile;
import java.lang.classfile.Instruction;
import java.lang.classfile.instruction.InvokeInstruction;
import java.lang.constant.ClassDesc;
import java.lang.constant.ConstantDescs;
import java.lang.constant.MethodTypeDesc;
import java.util.List;
import org.junit.jupiter.api.Test;

class PalantirJarsTest {

    private static final ClassDesc TREE = ClassDesc.of("com.sun.tools.javac.tree.JCTree");
    private static final ClassDesc UNIT = ClassDesc.of("com.sun.tools.javac.tree.JCTree$JCCompilationUnit");
    private static final ClassDesc TABLE = ClassDesc.of("com.sun.tools.javac.tree.EndPosTable");

    /** palantir's {@code Trees.getEndPosition}: tree.getEndPosition(unit.endPositions). */
    private static byte[] asksTheTable() {
        return ClassFile.of()
                .build(
                        ClassDesc.of("Ends"),
                        cb -> cb.withMethodBody(
                                "end",
                                MethodTypeDesc.of(ConstantDescs.CD_int, TREE, UNIT),
                                ClassFile.ACC_STATIC,
                                code -> code.aload(0)
                                        .aload(1)
                                        .getfield(UNIT, "endPositions", TABLE)
                                        .invokevirtual(
                                                TREE, "getEndPosition", MethodTypeDesc.of(ConstantDescs.CD_int, TABLE))
                                        .ireturn()));
    }

    private static List<String> instructions(byte[] body) {
        var method = ClassFile.of().parse(body).methods().getFirst();
        return method.code()
                .orElseThrow()
                .elementStream()
                .filter(e -> e instanceof Instruction)
                .map(e -> ((Instruction) e).opcode().name())
                .toList();
    }

    @Test
    void anEndAskedOfTheTableIsAskedOfTheTree() {
        byte[] own = PalantirJars.rewrite(asksTheTable());

        assertThat(instructions(own))
                .containsExactly("ALOAD_0", "ALOAD_1", "POP", "ACONST_NULL", "POP", "INVOKEVIRTUAL", "IRETURN");
        // The call left is the tree's own, without the table's type.
        var call = ClassFile.of()
                .parse(own)
                .methods()
                .getFirst()
                .code()
                .orElseThrow()
                .elementStream()
                .filter(e -> e instanceof InvokeInstruction)
                .map(e -> (InvokeInstruction) e)
                .toList();
        assertThat(call).singleElement().satisfies(i -> {
            assertThat(i.name().stringValue()).isEqualTo("getEndPosition");
            assertThat(i.type().stringValue()).isEqualTo("()I");
        });
    }

    @Test
    void aClassThatAsksNoTableKeepsItsBytes() {
        byte[] plain = ClassFile.of().build(ClassDesc.of("Plain"), cb -> {});
        assertThat(PalantirJars.rewrite(plain)).isSameAs(plain);
    }
}
