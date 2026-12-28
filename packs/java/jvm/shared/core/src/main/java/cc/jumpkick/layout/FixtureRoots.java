// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import cc.jumpkick.model.BuildBlock;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * Where a module's test fixtures lie, module-relative: the sources the fixtures compile takes and
 * the resources copied beside their classes. {@code [java.test] fixtures} names the source root;
 * its resources are the {@code resources} directory beside a root named {@code java}, else the one
 * inside the root. With no key the conventional {@code src/fixtures} is taken when it is there
 * ({@code declared} false), but in the simple layout, whose main sources are all of {@code src}.
 */
public record FixtureRoots(String sources, String resources, boolean declared) {

    /** The roots {@code build} names or takes by convention, there or not; null when {@code fixtures = false}. */
    public static @Nullable FixtureRoots of(BuildBlock build, boolean simpleLayout) {
        String root = build.fixtures();
        if (BuildBlock.NO_FIXTURES.equals(root)) return null;
        if (root == null) return simpleLayout ? null : at(BuildBlock.DEFAULT_FIXTURES, false);
        return at(root, true);
    }

    /**
     * The source root, and beside one named {@code java} those of the other languages, as beside {@code
     * src/main/java}.
     */
    public List<String> languages() {
        if (!sources.equals("java") && !sources.endsWith("/java")) return List.of(sources);
        String parent = sources.substring(0, sources.length() - "java".length());
        return List.of(sources, parent + "kotlin", parent + "groovy", parent + "scala");
    }

    /** The roots among {@link #languages} whose {@code .java} files are compiled ({@link ModuleLayout#JAVA_DIRS}). */
    public List<String> java() {
        if (!sources.equals("java") && !sources.endsWith("/java")) return List.of(sources);
        String parent = sources.substring(0, sources.length() - "java".length());
        return ModuleLayout.JAVA_DIRS.stream().map(d -> parent + d).toList();
    }

    private static FixtureRoots at(String root, boolean declared) {
        String r = root.replace('\\', '/');
        while (r.endsWith("/")) r = r.substring(0, r.length() - 1);
        String parent = r.equals("java") ? "" : r.endsWith("/java") ? r.substring(0, r.length() - 4) : r + "/";
        return new FixtureRoots(r, parent + "resources", declared);
    }
}
