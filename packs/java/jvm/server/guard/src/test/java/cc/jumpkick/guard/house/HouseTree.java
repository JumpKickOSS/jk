// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.house;

import cc.jumpkick.guard.api.Text;
import cc.jumpkick.guard.api.runtime.TextView;
import cc.jumpkick.testing.RepoRoot;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;

/** The sources a house rule reads: the checkout's, or a tree a test plants a violation in. */
final class HouseTree {

    /** Sources that break a rule on purpose, for the rules {@code jk-guards.toml} declares. */
    private static final String FIXTURES = "server/guard/fixtures/";

    private HouseTree() {}

    static Text checkout() {
        return of(RepoRoot.find(HouseTree.class));
    }

    static Text of(Path root) {
        return new TextView(root, List.of(root));
    }

    /** {@code body} written as the file {@code rel} under {@code root}. */
    static void plant(Path root, String rel, String body) throws IOException {
        Path file = root.resolve(rel);
        Files.createDirectories(file.getParent());
        Files.writeString(file, body);
    }

    /** Every module's production Java sources, from the root. */
    static List<String> mainJava(Text text) {
        return text.files("**/src/main/java/**/*.java").stream()
                .filter(rel -> !rel.startsWith(FIXTURES))
                .toList();
    }

    /** The 1-based line of {@code offset}. */
    static int lineOf(String text, int offset) {
        int line = 1;
        for (int i = 0; i < offset && i < text.length(); i++) if (text.charAt(i) == '\n') line++;
        return line;
    }
}
