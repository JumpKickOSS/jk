// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.SourceLayout;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Layout;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.InvalidPathException;
import java.nio.file.Path;
import java.util.Collection;
import java.util.List;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;

/**
 * The folders a module names outside its own directory. One in the same project is written as the way
 * there ({@code ../src}); one beyond the project is a path of this machine, which no jk.toml holds.
 */
public final class ProjectFolders {

    private ProjectFolders() {}

    /**
     * {@code folder}, absolute, as {@code module} names it: {@code ../src}; null beyond the project, and
     * for the module's own directory.
     */
    public static @Nullable String outside(Path module, Path folder) {
        Path from = module.toAbsolutePath().normalize();
        Path to = folder.normalize();
        if (to.startsWith(from) || !to.startsWith(top(from))) return null;
        return from.relativize(to).toString().replace('\\', '/');
    }

    /** Whether {@code folder}, module-relative or absolute, lies beyond the project {@code module} is in. */
    public static boolean beyond(@Nullable Path module, String folder) {
        try {
            Path path = Path.of(folder);
            if (module == null) return path.isAbsolute();
            Path from = module.toAbsolutePath().normalize();
            return !from.resolve(path).normalize().startsWith(top(from));
        } catch (InvalidPathException e) {
            return false; // a glob, which names nothing outside
        }
    }

    /** Whether {@code folder}, module-relative, is not below the module. */
    public static boolean leaves(String folder) {
        return folder.equals("..")
                || folder.startsWith("../")
                || Path.of(folder).isAbsolute();
    }

    /** Whether {@code folder} holds a source of any language jk compiles. */
    public static boolean holdsSources(Path folder) {
        return holds(folder, true);
    }

    /** Whether {@code folder} holds a file. */
    public static boolean holdsFiles(Path folder) {
        return holds(folder, false);
    }

    private static boolean holds(Path folder, boolean sources) {
        try {
            return PathUtil.anyRegularFile(folder, d -> false, f -> !sources || TestSuites.isSource(f));
        } catch (IOException e) {
            return true; // it is there and cannot be read: better said than passed over
        }
    }

    /**
     * {@code build} with the traditional layout named, where its tree looks like the simple one and it
     * lists folders below {@code src} of its own: the simple layout's one source folder is all of {@code
     * src}, so the tests there ({@code src/unit}) would compile with the program, and the rest twice.
     * {@code main} are the module's own source folders.
     */
    public static JkBuild layout(JkBuild build, Path module, Collection<String> main) {
        if (SourceLayout.looksTraditional(module) || main.contains("src")) return build;
        BuildBlock b = build.build();
        boolean named = Stream.of(
                        b.extraSrc(),
                        b.testExtraSrc(),
                        b.resources().dirs(),
                        b.resources().testDirs())
                .flatMap(List::stream)
                .anyMatch(f -> f.startsWith("src/") || f.startsWith("test/") || f.equals("resources"));
        return named ? build.withProject(build.project().withLayout(Layout.TRADITIONAL)) : build;
    }

    /**
     * The project's own top directory: that of the checkout; else that of the Gradle build, or the
     * outermost of the directories above the module that hold a POM, one in the other; and at least the
     * module's parent.
     */
    private static Path top(Path module) {
        for (Path dir = module; dir != null; dir = dir.getParent()) {
            if (Files.exists(dir.resolve(".git"))) return dir;
        }
        Path top = module.getParent() == null || module.getParent().getParent() == null ? module : module.getParent();
        for (Path dir = top; dir != null; dir = dir.getParent()) {
            for (String settings : List.of("settings.gradle", "settings.gradle.kts"))
                if (Files.isRegularFile(dir.resolve(settings))) return dir;
        }
        for (Path dir = top; dir != null && Files.isRegularFile(dir.resolve("pom.xml")); dir = dir.getParent())
            top = dir;
        return top;
    }
}
