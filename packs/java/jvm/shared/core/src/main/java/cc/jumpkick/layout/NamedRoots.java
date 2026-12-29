// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import cc.jumpkick.config.JavaTable;
import cc.jumpkick.config.TomlFile;
import cc.jumpkick.host.WorkingDirectory;
import cc.jumpkick.lock.ManifestPaths;
import java.nio.file.InvalidPathException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;

/**
 * The folders and files a module's manifest names as sources of its main code, its tests or its
 * fixtures: {@code extra-src} of {@code [java.build]}, {@code [java.test]} and each variant, {@code
 * generated-src}, {@code fixtures} and {@code [java.multi-release]}. A folder so named is what the
 * manifest says it is, wherever it lies: {@code src/unit/java} as {@code [java.test] extra-src} holds
 * tests of the default suite, and there is no suite {@code unit} of it.
 */
public final class NamedRoots {

    private NamedRoots() {}

    private static final String TEST_SOURCES = JavaTable.key("test.extra-src");

    private static final String RELEASES = JavaTable.key("multi-release");

    private static final String VARIANTS = JavaTable.key("variants");

    /** Those of the module at {@code dir}, absolute and normalized, there or not; none without a manifest. */
    public static List<Path> of(Path dir) {
        TomlFile manifest = TomlFile.read(ManifestPaths.manifestIn(dir));
        List<String> named = new ArrayList<>(manifest.strings(JavaTable.key("build.extra-src")));
        named.addAll(manifest.strings(JavaTable.key("build.generated-src")));
        named.addAll(manifest.strings(TEST_SOURCES));
        String fixtures = manifest.get(JavaTable.key("test.fixtures"));
        if (fixtures != null) named.add(fixtures); // true and false name no folder that is there
        for (String release : manifest.keys(RELEASES)) {
            String root = manifest.get(RELEASES + "." + release);
            if (root != null) named.add(root);
            named.addAll(manifest.strings(RELEASES + "." + release));
        }
        for (String dimension : manifest.keys(VARIANTS)) {
            for (String value : manifest.keys(VARIANTS + "." + dimension)) {
                named.addAll(manifest.strings(VARIANTS + "." + dimension + "." + value + ".extra-src"));
            }
        }
        return resolved(dir, named);
    }

    /** Those of them whose tests are the default suite's: {@code [java.test] extra-src}. */
    static List<Path> tests(Path dir) {
        return resolved(dir, TomlFile.read(ManifestPaths.manifestIn(dir)).strings(TEST_SOURCES));
    }

    private static List<Path> resolved(Path dir, List<String> named) {
        if (named.isEmpty()) return List.of();
        Path own = WorkingDirectory.resolve(dir);
        List<Path> out = new ArrayList<>();
        for (String name : named) {
            try {
                out.add(own.resolve(name).normalize());
            } catch (InvalidPathException refused) {
                // No folder here has such a name; the build that reads the key says so.
            }
        }
        return out;
    }

    /** Whether {@code path} is one of {@code roots} or lies in one. */
    static boolean hold(List<Path> roots, Path path) {
        if (roots.isEmpty()) return false;
        Path at = WorkingDirectory.resolve(path);
        for (Path root : roots) if (at.startsWith(root)) return true;
        return false;
    }
}
