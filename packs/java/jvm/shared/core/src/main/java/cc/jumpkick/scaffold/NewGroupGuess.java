// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.scaffold;

import cc.jumpkick.host.GitConfigFiles;
import cc.jumpkick.host.WorkingDirectory;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Optional;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * Default {@code groupId} for {@code jk init} from git user email: GitHub → {@code io.github.*},
 * free-mail → {@code com.example}, else reverse domain.
 */
public final class NewGroupGuess {

    static final String FALLBACK = "com.example";

    /** Free-mail providers that we explicitly don't want surfacing as a groupId. */
    private static final Set<String> FREE_MAIL = Set.of(
            "gmail.com",
            "googlemail.com",
            "outlook.com",
            "hotmail.com",
            "live.com",
            "msn.com",
            "proton.me",
            "protonmail.com",
            "yahoo.com",
            "ymail.com",
            "icloud.com",
            "me.com",
            "mac.com",
            "fastmail.com",
            "aol.com",
            "duck.com",
            "pm.me");

    private static final Pattern EMAIL_LINE =
            Pattern.compile("^\\s*email\\s*=\\s*(.+?)\\s*$", Pattern.CASE_INSENSITIVE);

    private NewGroupGuess() {}

    /** Convenience entry point that uses the working directory and {@code $HOME}. */
    public static String guess() {
        return guess(
                WorkingDirectory.current(),
                Optional.ofNullable(System.getProperty("user.home"))
                        .map(Path::of)
                        .orElse(null));
    }

    /**
     * The group from git's user file alone, walking no directory: for the engine's new-project form,
     * whose process has a working directory that belongs to no project. The walk {@link #guess()}
     * makes from there read whichever repository the engine happened to start in (under a test
     * JVM, the checkout's own {@code .git/config}).
     */
    public static String forUser() {
        return forUser(Optional.ofNullable(System.getProperty("user.home"))
                .map(Path::of)
                .orElse(null));
    }

    /** As {@link #forUser()}, for the user whose home is {@code home}. */
    static String forUser(@Nullable Path home) {
        return forUser(home, GitConfigFiles.named());
    }

    /** As {@link #forUser(Path)}, with git's user file named by {@code GIT_CONFIG_GLOBAL} given. */
    static String forUser(@Nullable Path home, @Nullable Path named) {
        return userEmail(home, named).map(NewGroupGuess::groupForEmail).orElse(FALLBACK);
    }

    /** Caller supplies cwd + home (tests and {@code jk new}). */
    public static String guess(Path cwd, @Nullable Path home) {
        return guess(cwd, home, GitConfigFiles.named());
    }

    /** As {@link #guess(Path, Path)}, with git's user file named by {@code GIT_CONFIG_GLOBAL} given. */
    static String guess(Path cwd, @Nullable Path home, @Nullable Path named) {
        return readEmail(cwd, home, named).map(NewGroupGuess::groupForEmail).orElse(FALLBACK);
    }

    /** Maps an email to a groupId per the rules in the class javadoc. */
    public static String groupForEmail(String email) {
        int at = email.indexOf('@');
        if (at <= 0 || at == email.length() - 1) return FALLBACK;
        String localPart = email.substring(0, at).toLowerCase(Locale.ROOT);
        String domain = email.substring(at + 1).toLowerCase(Locale.ROOT);

        if (domain.equals("github.com") || domain.equals("github.io") || domain.equals("users.noreply.github.com")) {
            String user = stripNoreplyPrefix(localPart);
            if (user.isEmpty()) return FALLBACK;
            return "io.github." + sanitizeIdentifier(user);
        }
        if (FREE_MAIL.contains(domain)) return FALLBACK;
        return reverseDomain(domain);
    }

    /**
     * GitHub's noreply emails look like {@code 12345+username@users.noreply.github.com} (with the
     * leading digits as the user id). Strip the {@code <digits>+} prefix so the resulting group lands
     * on the username, not the user id.
     */
    private static String stripNoreplyPrefix(String localPart) {
        int plus = localPart.indexOf('+');
        if (plus < 0) return localPart;
        return localPart.substring(plus + 1);
    }

    /** Reverse {@code widgetco.com} → {@code com.widgetco}; multi-label domains preserved. */
    static String reverseDomain(String domain) {
        var labels = List.of(domain.split("\\."));
        if (labels.isEmpty()) return FALLBACK;
        var sb = new StringBuilder();
        for (int i = labels.size() - 1; i >= 0; i--) {
            var label = sanitizeIdentifier(labels.get(i));
            if (label.isEmpty()) continue;
            if (sb.length() > 0) sb.append('.');
            sb.append(label);
        }
        return sb.length() == 0 ? FALLBACK : sb.toString();
    }

    /**
     * Drop characters that can't appear in a Java package segment, and prefix an underscore if the
     * segment now starts with a digit. Belt-and-suspenders — a domain label like {@code 3com} would
     * otherwise produce {@code com.3com}, which is invalid.
     */
    private static String sanitizeIdentifier(String label) {
        var sb = new StringBuilder();
        for (int i = 0; i < label.length(); i++) {
            char c = label.charAt(i);
            if (Character.isLetterOrDigit(c) || c == '_') sb.append(c);
        }
        if (sb.length() == 0) return "";
        if (Character.isDigit(sb.charAt(0))) sb.insert(0, '_');
        return sb.toString();
    }

    /**
     * Walk from {@code cwd} up to the filesystem root; at each level prefer the repo-local {@code
     * .git/config} (what {@code git config user.email} writes) over an in-tree {@code .gitconfig}.
     * If nothing matched, try git's user file ({@code GIT_CONFIG_GLOBAL}, else {@code ~/.gitconfig}).
     * Return the first {@code user.email} found.
     */
    static Optional<String> readEmail(Path cwd, @Nullable Path home, @Nullable Path named) {
        // The user's global config is the fallback below, consulted after every repo-level and
        // in-tree config; as an ancestor it would answer first for any cwd under the home directory
        // — the same file, the wrong precedence — and a test tree under the home could never be
        // config-free. So the walk skips the home directory itself, and the account's, which the
        // pack host keeps when it points user.home at a private home (a tree under the account's
        // home would read the account's file).
        var notWalked = new ArrayList<Path>();
        Optional.ofNullable(System.getProperty("user.home")).map(Path::of).ifPresent(notWalked::add);
        Optional.ofNullable(GitConfigFiles.accountHome()).ifPresent(notWalked::add);
        return readEmail(cwd, home, named, notWalked);
    }

    /** As {@link #readEmail(Path, Path, Path)}, the walk passing by the directories in {@code notWalked}. */
    static Optional<String> readEmail(Path cwd, @Nullable Path home, @Nullable Path named, List<Path> notWalked) {
        var skip = notWalked.stream()
                .map(Path::toAbsolutePath)
                .map(Path::normalize)
                .toList();
        for (Path p = cwd; p != null; p = p.getParent()) {
            if (skip.contains(p.toAbsolutePath().normalize())) continue;
            var repo = parseEmail(p.resolve(".git").resolve("config"));
            if (repo.isPresent()) return repo;
            var found = parseEmail(p.resolve(".gitconfig"));
            if (found.isPresent()) return found;
        }
        return userEmail(home, named);
    }

    /** The {@code user.email} of git's user file: the one {@code GIT_CONFIG_GLOBAL} names, as git reads it, else {@code ~/.gitconfig}. */
    static Optional<String> userEmail(@Nullable Path home, @Nullable Path named) {
        Path global = named != null ? named : home == null ? null : home.resolve(".gitconfig");
        return global == null ? Optional.empty() : parseEmail(global);
    }

    private static Optional<String> parseEmail(Path file) {
        if (!Files.isRegularFile(file)) return Optional.empty();
        try {
            boolean inUser = false;
            for (var raw : Files.readAllLines(file)) {
                String line = raw.trim();
                if (line.isEmpty() || line.startsWith("#") || line.startsWith(";")) continue;
                if (line.startsWith("[")) {
                    inUser = line.equalsIgnoreCase("[user]");
                    continue;
                }
                if (!inUser) continue;
                Matcher m = EMAIL_LINE.matcher(line);
                if (m.matches()) {
                    String value = stripQuotes(m.group(1).trim());
                    if (!value.isEmpty()) return Optional.of(value);
                }
            }
        } catch (IOException ignored) {
            // best-effort; treat as missing
        }
        return Optional.empty();
    }

    private static String stripQuotes(String s) {
        if (s.length() >= 2 && s.charAt(0) == '"' && s.charAt(s.length() - 1) == '"') {
            return s.substring(1, s.length() - 1);
        }
        return s;
    }
}
