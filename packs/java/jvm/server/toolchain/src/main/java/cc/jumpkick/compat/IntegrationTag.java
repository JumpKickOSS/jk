// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.JkBuild;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.function.Predicate;
import java.util.regex.Pattern;

/**
 * Tests tagged {@code integration}, in a build that says nothing of the tag. Maven and Gradle run
 * them with every other; jk's built-in {@code integration} suite would claim them and plain {@code
 * jk test} leave them out. The member that has some is written {@code [test.suites.integration]
 * tags = []}: its suite of that name keeps its directory and the classes Failsafe gave it, and claims no
 * tag. A build that leaves the tag out itself ({@code <excludedGroups>}, {@code excludeTags}) has a
 * suite that names it, and keeps it.
 */
final class IntegrationTag {

    private IntegrationTag() {}

    private static final String LITERAL = '"' + DeclaredSuite.INTEGRATION + '"';

    /** An annotation that carries the tag to what it is on, in Java or Kotlin, or Groovy or Scala as Java has it. */
    private static final Pattern ANNOTATION = Pattern.compile("@interface\\b|\\bannotation\\s+class\\b");

    /** A constant that holds the tag's name. */
    private static final Pattern CONSTANT = Pattern.compile("=\\s*" + LITERAL);

    /** A tag or a TestNG group that is a constant's name. */
    private static final Pattern BY_CONSTANT =
            Pattern.compile("@Tag\\(\\s*[A-Za-z_]|\\bgroups\\s*=\\s*[{\\[]?\\s*[A-Za-z_]");

    /** How the build's sources say the tag for others to use: an annotation that carries it, a constant that names it. */
    private record Shared(boolean annotation, boolean constant) {}

    /** {@code c} with the members that hold such tests written to run them; {@code base} is the build's directory. */
    static ProjectImport.Converted kept(ProjectImport.Converted c, Path base) throws IOException {
        List<Path> trees = new ArrayList<>(List.of(base.resolve("src")));
        for (String dir : c.modules().keySet()) trees.add(base.resolve(dir).resolve("src"));
        Shared shared = new Shared(
                anySource(
                        trees,
                        text -> text.contains(LITERAL)
                                && ANNOTATION.matcher(text).find(),
                        f -> true),
                anySource(trees, text -> CONSTANT.matcher(text).find(), f -> true));
        JkBuild root = keep(c.root(), base, shared);
        Map<String, JkBuild> modules = new LinkedHashMap<>();
        for (Map.Entry<String, JkBuild> e : c.modules().entrySet()) {
            modules.put(e.getKey(), keep(e.getValue(), base.resolve(e.getKey()), shared));
        }
        return new ProjectImport.Converted(
                root,
                modules,
                c.report(),
                c.frontend(),
                c.machineCredentials(),
                c.pinsResolved(),
                c.overrides(),
                c.declared());
    }

    private static JkBuild keep(JkBuild build, Path dir, Shared shared) throws IOException {
        BuildBlock block = build.build();
        DeclaredSuite table = block.testSuites().get(DeclaredSuite.INTEGRATION);
        if (table != null && (table.untagged() || table.claimsTags())) return build;
        Path src = dir.resolve("src");
        List<Path> roots = new ArrayList<>(List.of(src));
        block.testExtraSrc().forEach(r -> roots.add(dir.resolve(r)));
        boolean tagged = anySource(
                roots,
                text -> shared.annotation()
                        || text.contains(LITERAL)
                        || shared.constant() && BY_CONSTANT.matcher(text).find(),
                f -> !f.startsWith(src) || isTest(dir, f));
        if (!tagged) return build;
        Map<String, DeclaredSuite> suites = new LinkedHashMap<>(block.testSuites());
        suites.put(
                DeclaredSuite.INTEGRATION,
                Objects.requireNonNullElse(table, DeclaredSuite.ofTags(List.of()))
                        .withTags(List.of()));
        return build.withBuild(block.withTestSuites(suites));
    }

    /** Whether {@code f} is under a {@code src/<name>} of {@code dir} that holds tests: any but the main sources and the fixtures. */
    private static boolean isTest(Path dir, Path f) {
        Path src = dir.resolve("src");
        if (!f.startsWith(src)) return false;
        String set = src.relativize(f).getName(0).toString();
        return !set.equals("main") && !set.equals("testFixtures") && !set.equals(TestSuites.GUARD);
    }

    /** Whether a source under {@code roots} that {@code of} takes has a text {@code says} holds of. */
    private static boolean anySource(List<Path> roots, Predicate<String> says, Predicate<Path> of) throws IOException {
        Predicate<Path> wanted = f -> isSource(f) && of.test(f) && says.test(text(f));
        for (Path root : roots) {
            if (Files.isRegularFile(root) && wanted.test(root)) return true;
            if (Files.isDirectory(root) && PathUtil.anyRegularFile(root, d -> false, wanted)) return true;
        }
        return false;
    }

    private static String text(Path f) {
        try {
            return Files.readString(f, StandardCharsets.ISO_8859_1);
        } catch (IOException unread) {
            return ""; // the compile reads it, and says why it cannot
        }
    }

    private static boolean isSource(Path f) {
        String name = f.toString();
        return name.endsWith(".java") || name.endsWith(".kt") || name.endsWith(".groovy") || name.endsWith(".scala");
    }
}
