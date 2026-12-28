// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.TestSuites;
import java.io.File;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;
import java.util.TreeSet;
import java.util.regex.Pattern;
import org.apache.maven.model.Model;

/**
 * The tests Surefire runs with the others and jk does not: every module has an {@code integration}
 * suite, which claims the tag of that name with no table written ({@code
 * DeclaredSuite.withConvention}), so plain {@code jk test} leaves out what a source tags so. No
 * manifest key gives the tag back to the default suite; it is a row naming the sources.
 */
final class IntegrationTag {

    /** JUnit's {@code @Tag("integration")} and TestNG's {@code groups = {"db", "integration"}}. */
    private static final Pattern TAGGED =
            Pattern.compile("@(?:[\\w.]+\\.)?Tag\\(\\s*(?:value\\s*=\\s*)?\"" + TestSuites.INTEGRATION
                    + "\"\\s*\\)|\\bgroups\\s*=\\s*[{\\[]?[^)}\\]]*?\"" + TestSuites.INTEGRATION + "\"");

    /** The class names a row spells out. */
    private static final int NAMED = 3;

    private IntegrationTag() {}

    /** The row, when Surefire's tag lists leave the tests in and a test source carries the tag. */
    static void report(Model model, List<String> includeTags, List<String> excludeTags, ImportReport.Builder report) {
        if (excludeTags.contains(TestSuites.INTEGRATION)) return;
        if (!includeTags.isEmpty() && !includeTags.contains(TestSuites.INTEGRATION)) return;
        Set<String> tagged = tagged(model);
        if (tagged.isEmpty()) return;
        List<String> named = tagged.stream().limit(NAMED).toList();
        int more = tagged.size() - named.size();
        report.warning("tests tagged " + TestSuites.INTEGRATION + " (" + String.join(", ", named)
                + (more == 0 ? "" : " and " + more + " more")
                + "): Maven runs them with the others; JumpKick's " + TestSuites.INTEGRATION
                + " suite claims the tag, so plain jk test leaves them out: run jk test -s "
                + TestSuites.INTEGRATION + " too, or give them another tag");
    }

    private static Set<String> tagged(Model model) {
        Set<String> out = new TreeSet<>();
        for (Path root : testRoots(model)) {
            try {
                PathUtil.forEachRegularFile(root, (file, attrs) -> {
                    if (!TestSuites.isSource(file)) return;
                    if (TAGGED.matcher(new String(Files.readAllBytes(file), StandardCharsets.UTF_8))
                            .find()) {
                        String name = file.getFileName().toString();
                        out.add(name.substring(0, name.lastIndexOf('.')));
                    }
                });
            } catch (IOException e) {
                throw new UncheckedIOException("cannot read the test sources in " + root, e);
            }
        }
        return out;
    }

    /** {@code src/test}, which holds every language's tests, and a test directory the POM puts elsewhere. */
    private static Set<Path> testRoots(Model model) {
        Set<Path> out = new LinkedHashSet<>();
        File dir = model.getProjectDirectory();
        if (dir == null) return out;
        Path conventional = dir.toPath().resolve("src/test").normalize();
        if (Files.isDirectory(conventional)) out.add(conventional);
        String declared = model.getBuild() == null ? null : model.getBuild().getTestSourceDirectory();
        if (declared != null && !declared.contains("${")) {
            Path other = dir.toPath().resolve(declared).normalize();
            if (!other.startsWith(conventional) && Files.isDirectory(other)) out.add(other);
        }
        return out;
    }
}
