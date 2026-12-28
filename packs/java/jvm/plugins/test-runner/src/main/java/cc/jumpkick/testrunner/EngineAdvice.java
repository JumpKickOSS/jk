// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * What to do about test classes no engine ran, by the framework each is written for: the {@code jk
 * add} that brings its engine. JUnit 4, TestNG and Spock are declared themselves, since {@code jk
 * lock} adds the engine a declared framework needs; Kotest's engine is a library of its own, at the
 * version the classes compile against.
 */
final class EngineAdvice {

    private EngineAdvice() {}

    /**
     * One framework's tests: the words of a class file that show it ({@link TestClassShape#says}),
     * the ids of the engines that run it, and what {@code jk add --test} takes for them, or null when
     * only the framework's own documentation says.
     */
    private record Framework(
            String name,
            List<String> words,
            Set<String> engines,
            @Nullable String add) {}

    /** A class every version of Kotest has, in the jar that names the version. */
    private static final String KOTEST_SPEC = "io/kotest/core/spec/Spec.class";

    private static final Pattern JAR_VERSION = Pattern.compile("-(\\d[^/\\\\!]*?)\\.jar(?:!.*)?$");

    /** Spock comes before JUnit 4: a specification of Spock 1 is a JUnit 4 class too, and Spock's own jar brings that. */
    private static final List<Framework> FRAMEWORKS = List.of(
            new Framework(
                    "Spock",
                    List.of("spock/lang/Specification"),
                    Set.of("spock", MemberClasses.VINTAGE_ID),
                    "org.spockframework:spock-core"),
            new Framework(
                    "Kotest", List.of("io/kotest/core/spec/"), Set.of("kotest"), "io.kotest:kotest-runner-junit5"),
            new Framework("ScalaTest", List.of("org/scalatest/"), Set.of("scalatest"), null),
            new Framework("TestNG", List.of("Lorg/testng/annotations/Test;"), Set.of("testng"), "org.testng:testng"),
            new Framework(
                    "Jupiter",
                    List.of("Lorg/junit/jupiter/"),
                    Set.of("junit-jupiter"),
                    "org.junit.jupiter:junit-jupiter"),
            new Framework("JUnit 4", TestClassShape.JUNIT4_WORDS, Set.of(MemberClasses.VINTAGE_ID), "junit:junit"));

    /**
     * A line for each framework {@code classes} are written for whose engine is not on the class
     * path, then one for those whose is, or whose framework the class files do not say.
     */
    static String lines(Path root, List<String> classes, ClassLoader loader) {
        ClassByClass.Engines registered = ClassByClass.engines(loader);
        TestClassShape shape = new TestClassShape(root, loader);
        Map<Framework, List<String>> missing = new LinkedHashMap<>();
        List<String> other = new ArrayList<>();
        for (String name : classes) {
            Framework f = of(name, shape);
            if (f == null || runs(registered, f)) other.add(name);
            else missing.computeIfAbsent(f, k -> new ArrayList<>()).add(name);
        }
        StringBuilder sb = new StringBuilder();
        for (Map.Entry<Framework, List<String>> e : missing.entrySet()) {
            sb.append("\n  ")
                    .append(e.getKey().name())
                    .append(" (")
                    .append(Claims.named(e.getValue()))
                    .append("): ")
                    .append(remedy(e.getKey(), loader));
        }
        if (!other.isEmpty()) {
            sb.append("\n  ")
                    .append(Claims.named(other))
                    .append(": add the engine of the framework to [java.test-dependencies]");
        }
        return sb.toString();
    }

    /** The commands that bring the engines {@code classes} lack, joined, or null when no class file says one. */
    static @Nullable String commands(Path root, List<String> classes, ClassLoader loader) {
        ClassByClass.Engines registered = ClassByClass.engines(loader);
        TestClassShape shape = new TestClassShape(root, loader);
        Set<String> commands = new LinkedHashSet<>();
        for (String name : classes) {
            Framework f = of(name, shape);
            if (f != null && f.add() != null && !runs(registered, f)) commands.add(command(f, f.add(), loader));
        }
        return commands.isEmpty() ? null : String.join(", ", commands);
    }

    private static boolean runs(ClassByClass.Engines registered, Framework f) {
        return f.engines().stream()
                .anyMatch(id -> MemberClasses.VINTAGE_ID.equals(id)
                        ? registered.vintage()
                        : registered.others().contains(id));
    }

    private static @Nullable Framework of(String name, TestClassShape shape) {
        for (Framework f : FRAMEWORKS) if (shape.says(name, f.words())) return f;
        return null;
    }

    private static String remedy(Framework f, ClassLoader loader) {
        String add = f.add();
        return add == null ? "add its JUnit Platform engine to [java.test-dependencies]" : command(f, add, loader);
    }

    private static String command(Framework f, String add, ClassLoader loader) {
        String version =
                f.engines().contains("kotest") ? jarVersion(String.valueOf(loader.getResource(KOTEST_SPEC))) : null;
        return "jk add " + add + (version == null ? "" : "@" + version) + " --test";
    }

    /** The version in the name of the jar {@code url} points into, or null. */
    static @Nullable String jarVersion(String url) {
        Matcher m = JAR_VERSION.matcher(url);
        return m.find() ? m.group(1) : null;
    }
}
