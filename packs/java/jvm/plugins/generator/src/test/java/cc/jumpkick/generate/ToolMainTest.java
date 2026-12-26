// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.generate;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.IOException;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import org.junit.jupiter.api.Test;

class ToolMainTest {

    @Test
    void an_option_without_its_value_is_named() {
        String[] args = {"--out", "dir", "--src"};
        assertThat(ToolMain.value(args, 1)).isEqualTo("dir");
        assertThatThrownBy(() -> ToolMain.value(args, 3))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessage("--src needs a value");
    }

    @Test
    void the_tools_own_exception_is_thrown_and_an_error_keeps_the_call_around_it() throws Exception {
        Method tool = ToolMainTest.class.getDeclaredMethod("tool", String.class);
        assertThat(ToolMain.invoke(tool, null, "fine")).isEqualTo("fine");
        assertThatThrownBy(() -> ToolMain.invoke(tool, null, "refuse"))
                .isExactlyInstanceOf(IOException.class)
                .hasMessage("refused");
        assertThatThrownBy(() -> ToolMain.invoke(tool, null, "die"))
                .isInstanceOf(InvocationTargetException.class)
                .hasCauseInstanceOf(LinkageError.class);
    }

    static String tool(String what) throws IOException {
        if (what.equals("refuse")) throw new IOException("refused");
        if (what.equals("die")) throw new LinkageError("died");
        return what;
    }
}
