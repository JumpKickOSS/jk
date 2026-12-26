// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import java.io.File;
import java.nio.file.Files;
import java.nio.file.InvalidPathException;
import java.nio.file.Path;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The absolute paths a build tool put into a value it evaluated ({@code -Dx=/home/me/checkout/data}),
 * written from the module's directory, where jk starts the test JVM as Maven and Gradle do. Inside
 * the checkout such a path is the project's; any other of this machine's (its home, its JDK) is
 * nobody else's.
 *
 * @param module the module's directory
 * @param root the checkout's top: the module's, or a directory above it
 */
public record PortablePaths(Path module, Path root) {

    public PortablePaths {
        module = module.toAbsolutePath().normalize();
        root = root.toAbsolutePath().normalize();
        if (!module.startsWith(root)) root = module;
    }

    /**
     * {@code value} with each path under {@link #root} written from {@link #module}, {@code .} for the
     * module itself; null when a path of this machine is left in it.
     */
    public @Nullable String portable(String value) {
        Path whole = path(value);
        if (whole != null && whole.isAbsolute() && whole.normalize().startsWith(root)) return fromModule(whole);
        String out = value;
        // A root of "/" names no checkout.
        if (root.getNameCount() > 0) out = replaced(value);
        return ofThisMachine(out) ? null : out;
    }

    /** Whether {@code value} is an absolute path of its own, as {@code /dev/urandom} is. */
    public static boolean isAbsolute(String value) {
        Path path = path(value);
        return path != null && path.isAbsolute();
    }

    /** Each path under the root that stands at a boundary in {@code value} ({@code -javaagent:<path>=x}), from the module. */
    private String replaced(String value) {
        String top = root.toString();
        StringBuilder out = new StringBuilder();
        int from = 0;
        for (int at = value.indexOf(top); at >= 0; at = value.indexOf(top, from)) {
            int end = at + top.length();
            boolean starts = (at == 0 || boundary(value.charAt(at - 1))) && !value.startsWith("file:", at - 5);
            boolean ends = end == value.length() || separator(value.charAt(end)) || boundary(value.charAt(end));
            if (!starts || !ends) {
                out.append(value, from, end);
                from = end;
                continue;
            }
            while (end < value.length() && !boundary(value.charAt(end))) end++;
            Path path = path(value.substring(at, end));
            out.append(value, from, at).append(path == null ? value.substring(at, end) : fromModule(path));
            from = end;
        }
        return out.append(value, from, value.length()).toString();
    }

    private String fromModule(Path path) {
        String relative = module.relativize(path.normalize()).toString().replace('\\', '/');
        return relative.isEmpty() ? "." : relative;
    }

    /** An absolute path at a boundary; {@code //} is a URL's. */
    private static final Pattern ABSOLUTE =
            Pattern.compile("(?:^|[=:,;\"'\\s])((?:/(?!/)|[A-Za-z]:[\\\\/])[^=:,;\"'\\s]*)");

    /**
     * Whether a path of this machine is in {@code value}: one beside the checkout, in the user's home
     * or the JDK, or any other that is there now. {@code /api/v1} and {@code /dev/urandom} are not.
     */
    private boolean ofThisMachine(String value) {
        Matcher absolute = ABSOLUTE.matcher(value);
        while (absolute.find()) {
            Path path = path(absolute.group(1));
            if (path == null || !path.isAbsolute()) continue;
            path = path.normalize();
            if (path.getNameCount() == 0 || path.startsWith("/dev")) continue;
            if (Files.exists(path) || under(path, root.getParent())) return true;
            if (under(path, home("user.home")) || under(path, home("java.home"))) return true;
        }
        return false;
    }

    private static boolean under(Path path, @Nullable Path dir) {
        return dir != null && dir.getNameCount() > 0 && path.startsWith(dir);
    }

    private static @Nullable Path home(String property) {
        return path(System.getProperty(property, ""));
    }

    private static boolean separator(char c) {
        return c == '/' || c == '\\';
    }

    private static boolean boundary(char c) {
        return c == '='
                || c == ','
                || c == ';'
                || c == '"'
                || c == '\''
                || c == File.pathSeparatorChar
                || c == ':'
                || Character.isWhitespace(c);
    }

    private static @Nullable Path path(String value) {
        try {
            return value.isBlank() ? null : Path.of(value);
        } catch (InvalidPathException notAPath) {
            return null;
        }
    }
}
