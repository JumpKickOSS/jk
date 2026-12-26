// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Os;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.SearchPath;
import java.nio.file.Files;
import java.nio.file.InvalidPathException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * The programs a suite's tests started, as files a result can be keyed on. A test that starts a
 * program (IntelliJ's headless IDE runs {@code /sbin/ldconfig}) is cached only where the program
 * can be told apart from another of the same name: an absolute path names its file; a bare name is
 * the first executable file of that name on the {@code PATH} the test JVM had, so the key holds
 * every directory's entry up to it (absent ones too: a program put earlier on the path is another
 * program). A path relative to the directory the program ran in, and on Windows a bare name (the
 * search there also tries the program's own directory, the system directories and every {@code
 * PATHEXT}) or a path with no extension (Windows adds {@code .exe}), cannot be: such a suite stays
 * uncached and says why.
 *
 * <p>What keys the program is its file's content (jkd digests a read file by content, remembered
 * by its stat, so an unchanged file costs a stat): not what it reads, loads or starts in turn. The
 * script it was given is a file the run read ({@code DiscoveryRules.Recording}).
 */
final class TestPrograms {

    private TestPrograms() {}

    /** The files that identify the programs, or why one cannot be identified. */
    record Resolved(List<Path> files, @Nullable String unknowable) {}

    /**
     * Why {@code command} (a started program as the recording names it: the command line's first
     * word) can never be identified, or null when it can be (or may be, on the {@code PATH}).
     */
    static @Nullable String unknowable(String command) {
        return unknowable(command, Os.isWindows());
    }

    static @Nullable String unknowable(String command, boolean windows) {
        Path p = path(command);
        if (p == null) return notIdentified(command, "not a path jk can read");
        if (p.isAbsolute()) {
            // Windows runs C:\x\tool as C:\x\tool.exe: a name without an extension is not its file.
            Path name = p.getFileName();
            if (windows && (name == null || name.toString().indexOf('.') < 0))
                return notIdentified(command, "a path with no extension, which Windows completes");
            return null;
        }
        if (command.indexOf('/') >= 0 || (windows && command.indexOf('\\') >= 0))
            return notIdentified(command, "a path relative to the directory it ran in");
        if (windows) return notIdentified(command, "a bare name, which Windows looks up in several places");
        return null;
    }

    /**
     * The files that identify each of {@code commands}, the test JVM's {@code PATH} given (null:
     * none); the first that cannot be identified ends it with its reason.
     */
    static Resolved resolve(Iterable<String> commands, @Nullable String pathVar) {
        return resolve(commands, pathVar, Os.isWindows());
    }

    static Resolved resolve(Iterable<String> commands, @Nullable String pathVar, boolean windows) {
        List<Path> files = new ArrayList<>();
        for (String c : commands) {
            String why = unknowable(c, windows);
            if (why != null) return new Resolved(List.of(), why);
            Path p = path(c);
            if (p != null && p.isAbsolute()) {
                files.add(p.normalize());
                continue;
            }
            why = onPath(c, pathVar, files);
            if (why != null) return new Resolved(List.of(), why);
        }
        return new Resolved(List.copyOf(files), null);
    }

    /**
     * Adds to {@code files} each directory's entry named {@code name} along {@code pathVar} up to the
     * first executable file, as the JDK's launch searches; why it cannot when the search depends on
     * a directory jk does not know (an empty or relative entry: the directory the program ran in),
     * meets a directory of that name, or finds nothing.
     */
    private static @Nullable String onPath(String name, @Nullable String pathVar, List<Path> files) {
        if (pathVar == null || pathVar.isEmpty()) return notIdentified(name, "no PATH to find it on");
        List<Path> seen = new ArrayList<>();
        for (String entry : SearchPath.entries(pathVar)) {
            Path dir = SearchPath.path(entry);
            if (dir == null || !dir.isAbsolute())
                return notIdentified(name, "the PATH holds a directory relative to where it ran");
            Path candidate = dir.resolve(name).normalize();
            seen.add(candidate);
            if (Files.isDirectory(candidate)) return notIdentified(name, candidate + " is a directory");
            if (Files.isRegularFile(candidate) && PathUtil.isRunnable(candidate)) {
                files.addAll(seen);
                return null;
            }
        }
        return notIdentified(name, "not found on the PATH");
    }

    private static String notIdentified(String command, String why) {
        return "its tests start " + command + ", which jk cannot identify (" + why
                + "), and a program sees the whole environment";
    }

    private static @Nullable Path path(String s) {
        try {
            return Path.of(s);
        } catch (InvalidPathException e) {
            return null;
        }
    }
}
