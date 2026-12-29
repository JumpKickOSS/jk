// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compat.ImportedLombok;
import cc.jumpkick.config.JkBuildEditor;
import cc.jumpkick.config.MemberFolders;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.resolver.TestEngines;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * What an imported Maven module's lock shows of its libraries that its POM does not say: a JUnit 4 that
 * only another library brings, whose tests Surefire runs and jk runs for a module that declares it, and a
 * Lombok that its BOM holds too old for jk's javac.
 */
final class ImportedTests {

    private static final String JUNIT4 = TestEngines.JUNIT4.trigger();

    /** What a JUnit 4 test, or a JUnit 3 suite the JUnit 4 jar runs, names. */
    private static final Pattern USES_JUNIT4 =
            Pattern.compile("\\b(?:junit\\.framework\\.|org\\.junit\\.(?:Test|Rule|ClassRule|runner\\.|runners\\.))");

    private ImportedTests() {}

    /**
     * Declares JUnit 4 in the manifest {@code file} of {@code m}, which solves to {@code lock}, where its
     * tests use one that it does not declare; the line that says so, null when nothing changed.
     */
    static @Nullable String junit4(Members.Member m, Path file, Lockfile lock) throws IOException {
        for (List<Dependency> of : m.build().dependencies().byScope().values()) {
            if (of.stream().anyMatch(d -> JUNIT4.equals(d.module()))) return null;
        }
        String version = version(lock, JUNIT4);
        if (version == null
                || version(lock, TestEngines.JUNIT4.engine().module()) != null
                || Versions.compare(version, TestEngines.JUNIT4.floor()) < 0
                || !usesJUnit4(m)) return null;
        String text = Files.readString(file);
        Files.writeString(file, JkBuildEditor.addDependency(text, Scope.TEST, "junit", "junit", "junit", version));
        return m.name() + ": its tests use JUnit 4, which only another library brings: " + JUNIT4 + " " + version
                + " written to [java.test-dependencies], for jk runs JUnit 4 tests of a module that declares it";
    }

    /** The row for the Lombok {@code lock} holds where {@code m} does not pin one, which the import has judged. */
    static @Nullable String lombok(Members.Member m, Lockfile lock) {
        String version = version(lock, "org.projectlombok:lombok");
        if (version == null
                || m.build().dependencies().byScope().values().stream()
                        .flatMap(List::stream)
                        .anyMatch(d -> d.module().equals("org.projectlombok:lombok")
                                && !d.isPlatformManaged()
                                && d.version() instanceof VersionSelector.Exact)) return null;
        return ImportedLombok.tooOld(version);
    }

    private static @Nullable String version(Lockfile lock, String module) {
        for (Lockfile.Artifact row : lock.artifacts()) {
            if (module.equals(row.moduleGroup() + ":" + row.moduleArtifact())) return row.version();
        }
        return null;
    }

    private static boolean usesJUnit4(Members.Member m) throws IOException {
        for (String root : CaseLaunches.testSourceRoots(m, List.of())) {
            Path at = m.dir().resolve(root).normalize();
            if (!Files.exists(at)) continue;
            boolean[] found = {false};
            PathUtil.forEachRegularFile(at, MemberFolders.skip(at), (f, x) -> {
                String name = f.getFileName().toString();
                if (found[0] || !name.endsWith(".java") && !name.endsWith(".kt") && !name.endsWith(".groovy")) return;
                found[0] = USES_JUNIT4
                        .matcher(Files.readString(f, StandardCharsets.ISO_8859_1))
                        .find();
            });
            if (found[0]) return true;
        }
        return false;
    }
}
