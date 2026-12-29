// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compat.ImportedLombok;
import cc.jumpkick.config.JkBuildEditor;
import cc.jumpkick.config.JkBuildParser;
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
 * another library or a BOM holds too old for the engine that runs its tests, and a Lombok too old for jk's
 * javac.
 */
final class ImportedTests {

    private static final String JUNIT4 = TestEngines.JUNIT4.trigger();

    /** What a JUnit 4 test, or a JUnit 3 suite the JUnit 4 jar runs, names. */
    private static final Pattern USES_JUNIT4 =
            Pattern.compile("\\b(?:junit\\.framework\\.|org\\.junit\\.(?:Test|Rule|ClassRule|runner\\.|runners\\.))");

    private ImportedTests() {}

    /**
     * Raises the JUnit 4 of {@code m}, which solves to {@code lock}, in its manifest {@code file} where another
     * library holds one that Vintage refuses: the lock then adds no engine, and the tests that use it do not
     * run. The line that says so, null when nothing changed.
     */
    static @Nullable String junit4(Members.Member m, Path file, Lockfile lock) throws IOException {
        String version = version(lock, JUNIT4);
        if (version == null
                || version(lock, TestEngines.JUNIT4.engine().module()) != null
                || Versions.compare(version, TestEngines.JUNIT4.floor()) >= 0
                || !usesJUnit4(m)) return null;
        String text = Files.readString(file);
        String raised = TestEngines.JUNIT4.suggested();
        Dependency managed = JkBuildParser.parseLocal(file).dependencies().of(Scope.MANAGED).stream()
                .filter(d -> JUNIT4.equals(d.module()))
                .findFirst()
                .orElse(null);
        Files.writeString(
                file,
                managed == null
                        ? JkBuildEditor.addDependency(text, Scope.MANAGED, "junit", "junit", "junit", raised)
                        : JkBuildEditor.setDependencyVersion(
                                text, Scope.MANAGED.tomlTable(), managed.library(), raised));
        return m.name() + ": " + JUNIT4 + " " + version + ", which its tests use, raised to " + raised
                + " in [java.managed-dependencies]: "
                + TestEngines.JUNIT4.engine().module() + " needs "
                + TestEngines.JUNIT4.floor() + "+";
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
