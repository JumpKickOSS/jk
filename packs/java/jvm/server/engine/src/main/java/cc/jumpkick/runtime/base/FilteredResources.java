// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.layout.ModuleLayout;
import cc.jumpkick.layout.ResourceFilter;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.JkBuild;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * A module's resource roots with {@code [java.resources]} applied: the layout root, the extra
 * {@code dirs}, and each {@code filtered} root expanded into {@code target/filtered-resources/<root>}
 * (test roots into {@code target/filtered-test-resources/<root>}), which the resource copy mirrors
 * like any other root. A staged file is rewritten only when its bytes change.
 */
public final class FilteredResources {

    public static final String MAIN_STAGE = "filtered-resources";
    public static final String TEST_STAGE = "filtered-test-resources";

    private FilteredResources() {}

    /** The main resource roots in copy order, filtered ones staged first; adds unexpanded names to {@code unresolved}. */
    public static List<Path> mainRoots(
            Path moduleDir, JkBuild build, BuildLayout layout, boolean compact, Set<String> unresolved)
            throws IOException {
        BuildBlock.Resources r = build.build().resources();
        Path layoutRoot = ModuleLayout.mainResourcesDir(moduleDir, compact);
        return roots(
                moduleDir,
                layoutRoot,
                r.dirs(),
                r.filtered(),
                layout.targetDir().resolve(MAIN_STAGE),
                build,
                unresolved);
    }

    /** The default test suite's extra roots: {@code test-dirs} and the staged {@code test-filtered}. */
    public static List<Path> testRoots(Path moduleDir, JkBuild build, BuildLayout layout, Set<String> unresolved)
            throws IOException {
        BuildBlock.Resources r = build.build().resources();
        return roots(
                moduleDir,
                null,
                r.testDirs(),
                r.testFiltered(),
                layout.targetDir().resolve(TEST_STAGE),
                build,
                unresolved);
    }

    /**
     * {@link #testRoots} without staging anything: the roots a test run copies, as they stand on
     * disk. Read-only, for the forecast; {@link #testStageOutOfSync} says whether a staged root
     * still holds what its source expands to.
     */
    public static List<Path> testRootsAsStaged(Path moduleDir, JkBuild build, BuildLayout layout) {
        BuildBlock.Resources r = build.build().resources();
        Set<Path> filteredRoots = new HashSet<>();
        for (String rel : r.testFiltered())
            filteredRoots.add(moduleDir.resolve(rel).normalize());
        List<Path> out = new ArrayList<>();
        for (String rel : r.testDirs()) {
            Path dir = moduleDir.resolve(rel);
            if (Files.isDirectory(dir) && !filteredRoots.contains(dir.normalize())) out.add(dir);
        }
        Path stageBase = layout.targetDir().resolve(TEST_STAGE);
        for (String rel : r.testFiltered()) {
            if (Files.isDirectory(moduleDir.resolve(rel))) out.add(stageBase.resolve(rel));
        }
        return out;
    }

    /**
     * Whether a {@code test-filtered} root's staged copy is not what the root expands to now: a
     * file missing, different, or left over. Read-only; true when anything will not read.
     */
    public static boolean testStageOutOfSync(Path moduleDir, JkBuild build, BuildLayout layout) {
        Map<String, String> values = ResourceFilter.values(build);
        ResourceFilter filter = ResourceFilter.of(build);
        Path stageBase = layout.targetDir().resolve(TEST_STAGE);
        try {
            for (String rel : build.build().resources().testFiltered()) {
                Path root = moduleDir.resolve(rel);
                Path staged = stageBase.resolve(rel);
                if (!Files.isDirectory(root)) {
                    if (Files.exists(staged)) return true;
                    continue;
                }
                if (expandedOutOfSync(root, filter, values, staged, Set.of())) return true;
                Set<String> expected = new HashSet<>();
                PathUtil.forEachRegularFile(
                        root,
                        (file, attrs) -> expected.add(root.relativize(file).toString()));
                boolean[] extra = {false};
                PathUtil.forEachRegularFile(staged, (file, attrs) -> {
                    if (!expected.contains(staged.relativize(file).toString())) extra[0] = true;
                });
                if (extra[0]) return true;
            }
        } catch (IOException e) {
            return true;
        }
        return false;
    }

    /**
     * Whether {@code classes} differs from what the main roots would copy into it, read-only: the
     * forecast's question. A filtered root is compared by its expanded bytes.
     */
    public static boolean mainOutOfSync(Path moduleDir, JkBuild build, Path classes) {
        return mainOutOfSync(moduleDir, build, classes, Set.of());
    }

    /** As {@link #mainOutOfSync(Path, JkBuild, Path)}, passing over the tree-relative paths in {@code skip}. */
    public static boolean mainOutOfSync(Path moduleDir, JkBuild build, Path classes, Set<String> skip) {
        BuildBlock.Resources r = build.build().resources();
        Map<String, String> values = ResourceFilter.values(build);
        ResourceFilter filter = ResourceFilter.of(build);
        try {
            for (String rel : r.filtered()) {
                Path root = moduleDir.resolve(rel);
                if (Files.isDirectory(root) && expandedOutOfSync(root, filter, values, classes, skip)) return true;
            }
        } catch (IOException e) {
            return true;
        }
        return false;
    }

    /** The extra, unfiltered main roots that exist; the forecast compares them as copied. */
    public static List<Path> extraMainDirs(Path moduleDir, JkBuild build) {
        List<Path> out = new ArrayList<>();
        for (String rel : build.build().resources().dirs()) {
            Path dir = moduleDir.resolve(rel);
            if (Files.isDirectory(dir)) out.add(dir);
        }
        return out;
    }

    /** Whether {@code root}'s layout root is listed as filtered, so the raw copy must not be compared. */
    public static boolean layoutRootFiltered(Path moduleDir, JkBuild build, boolean compact) {
        Path layoutRoot = ModuleLayout.mainResourcesDir(moduleDir, compact).normalize();
        for (String rel : build.build().resources().filtered()) {
            if (moduleDir.resolve(rel).normalize().equals(layoutRoot)) return true;
        }
        return false;
    }

    private static List<Path> roots(
            Path moduleDir,
            @Nullable Path layoutRoot,
            List<String> dirs,
            List<String> filtered,
            Path stageBase,
            JkBuild build,
            Set<String> unresolved)
            throws IOException {
        Map<String, String> values = ResourceFilter.values(build);
        ResourceFilter filter = ResourceFilter.of(build);
        Set<Path> filteredRoots = new HashSet<>();
        for (String rel : filtered) filteredRoots.add(moduleDir.resolve(rel).normalize());
        List<Path> out = new ArrayList<>();
        if (layoutRoot != null && Files.isDirectory(layoutRoot) && !filteredRoots.contains(layoutRoot.normalize())) {
            out.add(layoutRoot);
        }
        for (String rel : dirs) {
            Path dir = moduleDir.resolve(rel);
            if (Files.isDirectory(dir) && !filteredRoots.contains(dir.normalize())) out.add(dir);
        }
        for (String rel : filtered) {
            Path root = moduleDir.resolve(rel);
            Path staged = stageBase.resolve(rel);
            if (!Files.isDirectory(root)) {
                PathUtil.deleteRecursively(staged);
                continue;
            }
            stage(root, staged, filter, values, unresolved);
            out.add(staged);
        }
        return out;
    }

    /** Expand {@code root} into {@code staged}: changed files rewritten, files no longer in {@code root} removed. */
    static void stage(Path root, Path staged, ResourceFilter filter, Map<String, String> values, Set<String> unresolved)
            throws IOException {
        Set<Path> wanted = new HashSet<>();
        List<Path> files = new ArrayList<>();
        PathUtil.forEachRegularFile(root, (file, attrs) -> files.add(file));
        for (Path file : files) {
            Path rel = root.relativize(file);
            Path target = staged.resolve(rel.toString());
            wanted.add(target.normalize());
            byte[] bytes =
                    filter.filter(String.valueOf(file.getFileName()), Files.readAllBytes(file), values, unresolved);
            if (Files.isRegularFile(target) && Arrays.equals(Files.readAllBytes(target), bytes)) continue;
            Files.createDirectories(target.getParent());
            Files.write(target, bytes);
        }
        if (!Files.isDirectory(staged)) return;
        List<Path> stale = new ArrayList<>();
        PathUtil.forEachRegularFile(staged, (file, attrs) -> {
            if (!wanted.contains(file.normalize())) stale.add(file);
        });
        for (Path file : stale) Files.deleteIfExists(file);
    }

    private static boolean expandedOutOfSync(
            Path root, ResourceFilter filter, Map<String, String> values, Path classes, Set<String> skip)
            throws IOException {
        List<Path> files = new ArrayList<>();
        PathUtil.forEachRegularFile(root, (file, attrs) -> files.add(file));
        for (Path file : files) {
            String rel = root.relativize(file).toString();
            if (skip.contains(rel.replace('\\', '/'))) continue;
            Path copy = classes.resolve(rel);
            if (!Files.isRegularFile(copy)) return true;
            byte[] want = filter.filter(
                    String.valueOf(file.getFileName()), Files.readAllBytes(file), values, new HashSet<>());
            if (!Arrays.equals(want, Files.readAllBytes(copy))) return true;
        }
        return false;
    }
}
