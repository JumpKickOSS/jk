// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.jsonl.MiniJson;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.TreeSet;
import java.util.jar.JarFile;
import java.util.regex.Pattern;
import java.util.zip.ZipEntry;

/**
 * The {@code resource-config.json} that has native-image embed the resources of the application's
 * own jars, which GraalVM's Gradle and Maven plugins write when a framework turns their resource
 * detection on. Without it an image holds only the resources some metadata names, and a program
 * that looks for its {@code application.yml} finds none and says nothing.
 */
final class NativeResources {

    private NativeResources() {}

    /** What a jar carries for tools or that native-image reads itself: GraalVM's plugins' own exclusions. */
    private static final Pattern NOT_RESOURCES = Pattern.compile("META-INF/(services|native-image|maven)/.*"
            + "|META-INF/(LICENSE|NOTICE).*|META-INF/.*[.](md|adoc)|META-INF/(INDEX\\.LIST|MANIFEST\\.MF)"
            + "|(.*/)?package\\.html|.*\\.class");

    /** The names of the resources in {@code jars}, sorted. */
    static List<String> in(List<Path> jars) throws IOException {
        TreeSet<String> names = new TreeSet<>();
        for (Path jar : jars) {
            try (JarFile file = new JarFile(jar.toFile())) {
                file.stream()
                        .filter(e -> !e.isDirectory())
                        .map(ZipEntry::getName)
                        .filter(n -> !NOT_RESOURCES.matcher(n).matches())
                        .forEach(names::add);
            }
        }
        return List.copyOf(names);
    }

    /** Writes the configuration for {@code names} into {@code dir} and returns the arguments that read it. */
    static List<String> configure(Path dir, List<String> names) throws IOException {
        List<Object> includes = J.list();
        for (String n : names) includes.add(J.obj("pattern", Pattern.quote(n)));
        Files.writeString(
                dir.resolve("resource-config.json"), MiniJson.write(J.obj("resources", J.obj("includes", includes))));
        return List.of(
                "-H:+UnlockExperimentalVMOptions",
                "-H:ConfigurationFileDirectories=" + dir.toAbsolutePath(),
                "-H:-UnlockExperimentalVMOptions");
    }
}
