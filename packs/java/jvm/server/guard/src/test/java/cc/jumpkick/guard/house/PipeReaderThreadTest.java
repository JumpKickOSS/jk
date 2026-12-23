// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.house;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.guard.api.Blank;
import cc.jumpkick.guard.api.Text;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * No virtual thread reads a child's pipe: parked in the read it holds its carrier for as long as the
 * child is silent, and under one carrier every other virtual thread of the JVM waits behind it. Such
 * a body starts through {@code SessionContext.startPlatform} or {@code Thread.ofPlatform().daemon()}.
 */
@Tag("tree")
class PipeReaderThreadTest {

    private static final Pattern VIRTUAL_STARTER = Pattern.compile(
            "SessionContext\\.startVirtual\\(|Thread\\.ofVirtual\\(\\)(?:\\s*\\.[A-Za-z]+\\([^()]*\\))*\\s*\\.(?:start|unstarted)\\(");
    private static final Pattern PIPE_READ =
            Pattern.compile("\\.(?:getInputStream|getErrorStream|inputReader|errorReader)\\([^()]*\\)");

    @Test
    void no_virtual_thread_reads_a_process_pipe() {
        Text text = HouseTree.checkout();
        long starts = HouseTree.mainJava(text).stream()
                .filter(rel -> VIRTUAL_STARTER
                        .matcher(text.blanked(rel, Blank.COMMENTS_AND_STRINGS))
                        .find())
                .count();
        assertThat(starts).as("files that start a virtual thread").isPositive();
        assertThat(sites(text))
                .as("start it with SessionContext.startPlatform or Thread.ofPlatform().daemon()")
                .isEmpty();
    }

    @Test
    void a_pump_on_a_virtual_thread_is_found_and_one_on_a_platform_thread_is_not(@TempDir Path root) throws Exception {
        String pump = """
                class %s {
                    Thread pump(Process child, java.io.OutputStream out) {
                        return %s(() -> {
                            try {
                                child.getInputStream().transferTo(out);
                            } catch (java.io.IOException gone) {
                                // the child is gone
                            }
                        });
                    }
                }
                """;
        HouseTree.plant(
                root, "m/src/main/java/Bare.java", pump.formatted("Bare", "Thread.ofVirtual().name(\"pump\").start"));
        HouseTree.plant(
                root,
                "m/src/main/java/Session.java",
                pump.formatted("Session", "SessionContext.startVirtual").replace("(() ->", "(\"pump\", () ->"));
        HouseTree.plant(
                root,
                "m/src/main/java/Platform.java",
                pump.formatted("Platform", "Thread.ofPlatform().daemon().start"));
        assertThat(sites(HouseTree.of(root)))
                .containsExactly("m/src/main/java/Bare.java:3", "m/src/main/java/Session.java:3");
    }

    private static List<String> sites(Text text) {
        List<String> out = new ArrayList<>();
        for (String rel : HouseTree.mainJava(text)) {
            String code = text.blanked(rel, Blank.COMMENTS_AND_STRINGS);
            Matcher m = VIRTUAL_STARTER.matcher(code);
            while (m.find())
                if (PIPE_READ.matcher(callArguments(code, m.end() - 1)).find())
                    out.add(rel + ":" + HouseTree.lineOf(code, m.start()));
        }
        return out;
    }

    /** The text between the {@code (} at {@code open} and its matching {@code )}; to the end when unbalanced. */
    private static String callArguments(String code, int open) {
        int depth = 0;
        for (int i = open; i < code.length(); i++) {
            char c = code.charAt(i);
            if (c == '(') depth++;
            else if (c == ')' && --depth == 0) return code.substring(open + 1, i);
        }
        return code.substring(open + 1);
    }
}
