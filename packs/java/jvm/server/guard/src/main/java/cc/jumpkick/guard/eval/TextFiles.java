// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import cc.jumpkick.config.RequestScope;
import cc.jumpkick.host.OutputDirs;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.StatIdentity;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.layout.WalkSkip;
import java.io.IOException;
import java.io.InputStream;
import java.io.UncheckedIOException;
import java.nio.ByteBuffer;
import java.nio.charset.CharacterCodingException;
import java.nio.charset.CodingErrorAction;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Objects;
import java.util.Set;
import java.util.concurrent.atomic.LongAdder;
import org.jspecify.annotations.Nullable;

/**
 * The corpus a text rule can see: every regular file under the root a reader could read, minus
 * build output, VCS metadata and binaries. Pruned by name <em>and position</em>: {@code build} beside
 * a Gradle script is output, {@code cc/jumpkick/plugin/build} under {@code src/} is a package. A nested
 * checkout (a worktree, recognised by its {@code .git}) is another branch's tree.
 *
 * <p>Binaries are recognised three ways, cheapest first: by extension, by size — a file over
 * {@link #MAX_BYTES} is a model, an archive or a dump, not source, and is never read — and by a
 * NUL byte in the first {@link #SNIFF_BYTES}, checked before the whole file is read or decoded.
 */
final class TextFiles {

    /** What the blanker knows how to lex, and what it does not. */
    enum Language {
        JAVA(true, true),
        KOTLIN(true, true),
        JS(true, true),
        GROOVY(false, true),
        SCALA(false, true),
        /** Markdown, text, AsciiDoc: scanned whole, except that the {@code prose} view blanks Markdown's code. */
        PROSE(false, false),
        /** HTML: scanned whole, except that the {@code prose} view blanks its markup and code. */
        HTML(false, false),
        /** TOML, YAML, JSON, XML, properties, shell: not lexed; scanned whole under every mode. */
        CONFIG(false, false),
        UNKNOWN(false, false);

        final boolean lexable;
        final boolean code;

        Language(boolean lexable, boolean code) {
            this.lexable = lexable;
            this.code = code;
        }

        String id() {
            return name().toLowerCase(Locale.ROOT);
        }
    }

    private static final Set<String> SKIP_DIRS = Set.of(
            BuildLayout.TARGET,
            ".git",
            ".gradle",
            ".idea",
            ".kotlin",
            "node_modules",
            ".vscode-test",
            ".board",
            ".firebase");
    private static final List<String> BINARY_EXT = List.of(
            ".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico", ".jar", ".zip", ".xz", ".gz", ".tar", ".class", ".aot",
            ".woff", ".woff2", ".ttf", ".pdf", ".so", ".dylib", ".exe", ".dll", ".bin", ".idx", ".lock", ".mp4",
            ".webm", ".mov", ".mp3", ".wav", ".ogg");

    /** The largest file a text rule reads; source files are kilobytes, anything past this is data. */
    static final long MAX_BYTES = 2L * 1024 * 1024;

    /** How much of a file's head is checked for a NUL byte before the rest is read. */
    static final int SNIFF_BYTES = 8192;

    /** Files opened by {@link #read} so far: the seam that proves a batch reads each file once. */
    static final LongAdder READS = new LongAdder();

    private TextFiles() {}

    /** One corpus file; {@code identity} is its stat when the walk saw it, before any read. */
    record Entry(Path file, String rel, Language language, StatIdentity identity) {}

    /** One file of the corpus: its {@code /}-separated path relative to the root, the file, its attributes. */
    @FunctionalInterface
    interface CorpusVisit {
        void visit(String rel, Path file, BasicFileAttributes attrs) throws IOException;
    }

    /**
     * {@link #corpus(Path)}, walked once per request however many lanes and evaluators ask for it,
     * and once per lane run outside of one. The corpus of a directory inside {@code ctx}'s root is
     * read from the root's.
     */
    static List<Entry> corpus(EvalContext ctx, Path dir) throws IOException {
        Path r = ctx.root().toAbsolutePath().normalize();
        Path d = dir.toAbsolutePath().normalize();
        try {
            return ctx.memo(new CorpusKey(d), c -> {
                RequestScope scope = RequestScope.current();
                if (!scope.remembers() || !d.equals(r) && !within(r, d)) return walked(d);
                List<Entry> all = scope.getOnce(new CorpusKey(r), k -> walked(k.root()), TextFiles::bytes);
                return d.equals(r) ? all : under(all, r, d);
            });
        } catch (UncheckedIOException e) {
            throw e.getCause();
        }
    }

    /** What one root's corpus is remembered under. */
    private record CorpusKey(Path root) {}

    /** Remembers for the request what {@link TreeCorpus#scan} met of {@code root}'s corpus. */
    static void remember(Path root, List<Entry> met) {
        RequestScope.current()
                .get(new CorpusKey(root.toAbsolutePath().normalize()), k -> sorted(met), TextFiles::bytes);
    }

    /** About what a corpus's entries hold of the heap: each one's path twice, and its stat. */
    private static long bytes(List<Entry> corpus) {
        long sum = 0;
        for (Entry e : corpus) sum += 200 + 3L * e.rel().length();
        return sum;
    }

    private static List<Entry> walked(Path root) {
        try {
            return corpus(root);
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    /**
     * Whether a walk of {@code root} meets in {@code dir} what a walk of {@code dir} would: it goes
     * there, and no source root above it makes {@link #skip} judge what lies in it otherwise.
     */
    private static boolean within(Path root, Path dir) {
        if (!dir.startsWith(root)) return false;
        for (Path at = dir; !at.equals(root); at = Objects.requireNonNull(at.getParent(), "above a root")) {
            if (at.getFileName().toString().equals("src") || skip(root, at)) return false;
        }
        return true;
    }

    /** The entries of {@code all} (the corpus of {@code root}) in {@code dir}, as {@code dir}'s own. */
    private static List<Entry> under(List<Entry> all, Path root, Path dir) {
        String prefix = root.relativize(dir).toString().replace('\\', '/') + "/";
        List<Entry> out = new ArrayList<>();
        for (Entry e : all) {
            if (!e.rel().startsWith(prefix)) continue;
            out.add(new Entry(e.file(), e.rel().substring(prefix.length()), e.language(), e.identity()));
        }
        return out;
    }

    /** One corpus file as the walk met it. */
    static Entry entry(String rel, Path file, BasicFileAttributes attrs) throws IOException {
        return new Entry(file, rel, languageOf(file.getFileName().toString()), StatIdentity.of(file, attrs));
    }

    /** Every readable text file under {@code root}, sorted by relative path. */
    static List<Entry> corpus(Path root) throws IOException {
        List<Entry> out = new ArrayList<>();
        walk(root, (rel, p, attrs) -> out.add(entry(rel, p, attrs)));
        return sorted(out);
    }

    private static List<Entry> sorted(List<Entry> met) {
        List<Entry> out = new ArrayList<>(met);
        out.sort((a, b) -> a.rel.compareTo(b.rel));
        return out;
    }

    /**
     * Visit every file {@link #corpus} reads, with its {@code /}-separated path relative to {@code
     * root} and its attributes: the one predicate both the text rules and the tree lane's key use.
     */
    static void walk(Path root, CorpusVisit visit) throws IOException {
        walk(root, visit, null);
    }

    /** What {@link #walk(Path, CorpusVisit, DirVisit)} says of the directories it enters and skips. */
    interface DirVisit {
        /** A directory the walk entered, the root first, before its entries. */
        void entered(Path dir);

        /** A directory the walk did not enter (output, VCS metadata, a nested checkout). */
        void skipped(Path dir);

        /** A regular file in an entered directory that is not in the corpus (a binary, an oversized file). */
        default void left(Path file, BasicFileAttributes attrs) {}
    }

    /** As {@link #walk(Path, CorpusVisit)}, telling {@code dirs} (when given) each directory entered and skipped. */
    static void walk(Path root, CorpusVisit visit, @Nullable DirVisit dirs) throws IOException {
        Path r = root.toAbsolutePath().normalize();
        PathUtil.forEachRegularFile(
                r,
                d -> {
                    boolean skipped = skip(r, d);
                    if (skipped && dirs != null) dirs.skipped(d);
                    return skipped;
                },
                new PathUtil.FileVisit() {
                    @Override
                    public void accept(Path p, BasicFileAttributes attrs) throws IOException {
                        if (!corpus(p, attrs)) {
                            if (dirs != null) dirs.left(p, attrs);
                            return;
                        }
                        visit.visit(
                                r.relativize(p.toAbsolutePath().normalize())
                                        .toString()
                                        .replace('\\', '/'),
                                p,
                                attrs);
                    }

                    @Override
                    public void directory(Path dir, BasicFileAttributes attrs) {
                        if (dirs != null) dirs.entered(dir);
                    }
                });
    }

    /** Whether a regular file the walk met is one a text rule reads: not oversized, not a binary. */
    private static boolean corpus(Path p, BasicFileAttributes attrs) {
        if (attrs.size() > MAX_BYTES) return false;
        String name = p.getFileName().toString();
        // In a linked worktree `.git` is a pointer file naming the worktree, not a directory.
        if (SKIP_DIRS.contains(name)) return false;
        for (String ext : BINARY_EXT) if (name.endsWith(ext)) return false;
        return true;
    }

    static boolean skip(Path root, Path dir) {
        if (dir.equals(root)) return false;
        Path name = dir.getFileName();
        if (name == null) return false;
        if (WalkSkip.nestedCheckout(dir)) return true;
        String n = name.toString();
        // Gradle's build/ is the one beside a Gradle script; a package named build is a package.
        if (n.equals("build")) return OutputDirs.isBuildOutputDir(dir);
        if (!SKIP_DIRS.contains(n)) return false;
        String rel = "/" + root.relativize(dir).toString().replace('\\', '/');
        // `target` under a source root is a package, not output: the root's own src/ included.
        return !rel.contains("/src/");
    }

    /** Front-end sources that are not lexed but still have code lines: stylesheets and component files. */
    private static final Set<String> MARKUP_SOURCES = Set.of("css", "scss", "sass", "less", "vue", "svelte", "astro");

    /** A stylesheet or component file: not a code language, but its lines are code a size cap measures. */
    static boolean markupSource(String fileName) {
        String n = fileName.toLowerCase(Locale.ROOT);
        int dot = n.lastIndexOf('.');
        return dot >= 0 && MARKUP_SOURCES.contains(n.substring(dot + 1));
    }

    static Language languageOf(String fileName) {
        String n = fileName.toLowerCase(Locale.ROOT);
        int dot = n.lastIndexOf('.');
        String ext = dot < 0 ? "" : n.substring(dot + 1);
        return switch (ext) {
            case "java" -> Language.JAVA;
            case "kt", "kts" -> Language.KOTLIN;
            case "js", "mjs", "cjs", "jsx", "ts", "mts", "cts", "tsx" -> Language.JS;
            case "groovy", "gradle" -> Language.GROOVY;
            case "scala", "sc" -> Language.SCALA;
            case "md", "txt", "adoc", "rst" -> Language.PROSE;
            case "html", "htm" -> Language.HTML;
            case "toml",
                    "yml",
                    "yaml",
                    "json",
                    "xml",
                    "properties",
                    "sh",
                    "bash",
                    "zsh",
                    "ps1",
                    "cmd",
                    "bat",
                    "css",
                    "svg",
                    "sql",
                    "proto",
                    "g8",
                    "gitignore",
                    "editorconfig",
                    "nvmrc" -> Language.CONFIG;
            default -> n.equals("makefile") || n.equals("dockerfile") || dot < 0 ? Language.CONFIG : Language.UNKNOWN;
        };
    }

    /**
     * UTF-8 text, or {@code null} for a binary by another name: a NUL in the head, or bytes that
     * are not valid UTF-8.
     */
    static @Nullable String read(Path file) throws IOException {
        READS.increment();
        byte[] bytes;
        try (InputStream in = Files.newInputStream(file)) {
            byte[] head = in.readNBytes(SNIFF_BYTES);
            if (!sniff(head)) return null;
            byte[] rest = in.readAllBytes();
            if (rest.length == 0) {
                bytes = head;
            } else {
                bytes = new byte[head.length + rest.length];
                System.arraycopy(head, 0, bytes, 0, head.length);
                System.arraycopy(rest, 0, bytes, head.length, rest.length);
            }
        }
        try {
            return StandardCharsets.UTF_8
                    .newDecoder()
                    .onMalformedInput(CodingErrorAction.REPORT)
                    .onUnmappableCharacter(CodingErrorAction.REPORT)
                    .decode(ByteBuffer.wrap(bytes))
                    .toString();
        } catch (CharacterCodingException e) {
            return null;
        }
    }

    /** Whether {@code head} looks like text: no NUL byte, which no text encoding a rule reads emits. */
    static boolean sniff(byte[] head) {
        for (byte b : head) if (b == 0) return false;
        return true;
    }
}
