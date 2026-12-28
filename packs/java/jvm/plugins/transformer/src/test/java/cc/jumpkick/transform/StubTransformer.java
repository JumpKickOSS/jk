// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.transform;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;

/**
 * A class transformer's stand-in, run for real: changes {@code target/classes/a/Kept.class} (or the
 * test classes, told {@code --tests}), adds {@code a/Added.class}, and leaves what it was given
 * beside them. {@code --throw} ends it as an uncaught exception does, {@code --at} prints a
 * located line, {@code --remove} takes the classes away.
 */
public final class StubTransformer {

    private StubTransformer() {}

    public static void main(String[] args) throws IOException {
        List<String> argv = List.of(args);
        Path classes = Path.of(argv.contains("--tests") ? "target/test-classes" : "target/classes");
        if (argv.contains("--throw")) {
            System.err.println("Exception in thread \"main\" java.lang.IllegalStateException: no pool class");
            System.err.println("\tat org.lib.Pool.find(Pool.java:9)");
            System.err.println("\tat app//a.Writer$Inner.main(Writer.java:3)");
            System.exit(1);
        }
        if (argv.contains("--at")) {
            System.err.println(Path.of("conf/rules.txt").toAbsolutePath() + ":4: rule is odd");
        }
        if (argv.contains("--remove")) {
            Files.delete(classes.resolve("a/Kept.class"));
            Files.delete(classes.resolve("a"));
            Files.delete(classes);
            return;
        }
        Files.writeString(classes.resolve("a/Kept.class"), "changed");
        Files.writeString(classes.resolve("a/Added.class"), "added");
        Files.writeString(classes.resolve("argv.txt"), String.join("\n", argv));
        Files.writeString(classes.resolve("classpath.txt"), System.getProperty("java.class.path"));
        Files.writeString(classes.resolve("property.txt"), System.getProperty("weave", "unset"));
        Files.writeString(classes.resolve("env.txt"), String.valueOf(System.getenv("WEAVE")));
        Files.writeString(classes.resolve("rules.txt"), String.valueOf(Files.exists(Path.of("conf/rules.txt"))));
        Files.writeString(classes.resolve("other.txt"), String.valueOf(Files.exists(Path.of("conf/other.txt"))));
    }
}
