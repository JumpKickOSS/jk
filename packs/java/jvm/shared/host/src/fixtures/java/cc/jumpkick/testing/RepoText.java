// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testing;

import cc.jumpkick.host.CodeText;
import cc.jumpkick.host.OutputDirs;
import cc.jumpkick.host.PathUtil;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The text of a source tree, for a test that holds the repository to a rule. The tree is walked
 * once, without {@code node_modules}, build output and dot-directories other than {@code .github}
 * and {@code .jk}. Paths are relative to the root, with forward slashes.
 */
public final class RepoText {

    private final Path root;
    private final ConcurrentHashMap<String, String> texts = new ConcurrentHashMap<>();
    private volatile @Nullable List<String> files;

    public RepoText(Path root) {
        this.root = root.toAbsolutePath().normalize();
    }

    /** Files matching a glob ({@code **}{@code /}, {@code **}, {@code *}, {@code ?}), sorted. */
    public List<String> files(String glob) {
        return all().stream().filter(globPattern(glob).asMatchPredicate()).toList();
    }

    /** The file's text under a {@link CodeText} view; lines and offsets are preserved. */
    public String blanked(String path, CodeText.Blank mode) {
        String text = texts.computeIfAbsent(path, p -> {
            try {
                return Files.readString(root.resolve(p));
            } catch (IOException e) {
                throw new UncheckedIOException(p + " is not readable under " + root, e);
            }
        });
        return CodeText.blank(text, mode);
    }

    private List<String> all() {
        List<String> known = files;
        if (known != null) return known;
        TreeSet<String> out = new TreeSet<>();
        try {
            PathUtil.forEachRegularFile(
                    root, RepoText::skipped, (file, attrs) -> out.add(PathUtil.slashedUnder(root, file)));
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
        known = List.copyOf(out);
        files = known;
        return known;
    }

    private static boolean skipped(Path dir) {
        String name = String.valueOf(dir.getFileName());
        if (name.equals("node_modules")) return true;
        if (name.equals("build") || name.equals(OutputDirs.TARGET)) return OutputDirs.isBuildOutputDir(dir);
        return name.startsWith(".") && !name.equals(".github") && !name.equals(".jk");
    }

    private static Pattern globPattern(String glob) {
        StringBuilder re = new StringBuilder();
        for (int i = 0; i < glob.length(); i++) {
            char c = glob.charAt(i);
            if (glob.startsWith("**/", i)) {
                re.append("(?:.*/)?");
                i += 2;
            } else if (glob.startsWith("**", i)) {
                re.append(".*");
                i++;
            } else {
                re.append(c == '*' ? "[^/]*" : c == '?' ? "[^/]" : Pattern.quote(String.valueOf(c)));
            }
        }
        return Pattern.compile(re.toString());
    }
}
