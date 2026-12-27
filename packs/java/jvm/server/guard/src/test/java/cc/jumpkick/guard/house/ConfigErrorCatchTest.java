// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.house;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.CodeText;
import cc.jumpkick.testing.RepoText;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A broken {@code ~/.jk/config.toml} is never a silent fallback. A {@code catch (Exception)} around a
 * read that throws {@code UserConfigParseException}, or around a method of the same module that calls
 * one, puts {@code catch (UserConfigParseException unparsed) { throw unparsed; }} ahead of itself, or
 * renders the exception's message, which carries file:line:col.
 */
@Tag("tree")
class ConfigErrorCatchTest {

    /** A catch that swallows on purpose, and why. */
    private static final Set<String> ALLOWED = Set.of(
            // A background freshen that never throws; its log line carries the message and the position.
            "shared/core/src/main/java/cc/jumpkick/templates/OfficialTemplatesFreshen.java");

    @Test
    void no_broad_catch_swallows_a_config_error() {
        RepoText text = HouseTree.checkout();
        assertThat(doors(text))
                .as("methods whose javadoc declares @throws UserConfigParseException, the reads this rule follows")
                .hasSizeGreaterThan(3);
        List<String> sites = sites(text);
        assertThat(sites.stream().filter(s -> ALLOWED.stream().noneMatch(s::startsWith)))
                .as("let UserConfigParseException through ahead of the broad catch, or render the exception's message")
                .isEmpty();
        assertThat(ALLOWED)
                .as("an exemption no site needs is deleted")
                .allMatch(f -> sites.stream().anyMatch(s -> s.startsWith(f)));
    }

    private static final String READER = """
            final class Reader {
                /**
                 * The manifest's text.
                 *
                 * @throws UserConfigParseException when the user's config.toml does not parse
                 */
                static String read(Path manifest) throws IOException {
                    return manifest.toString();
                }
            }

            final class Projects {
                static String load(Path manifest) throws IOException {
                    return Reader.read(manifest).strip();
                }
            }
            """;

    @Test
    void a_swallowing_catch_is_found_around_a_read_and_one_hop_from_it(@TempDir Path root) throws Exception {
        HouseTree.plant(root, "m/src/main/java/Reader.java", READER);
        HouseTree.plant(root, "m/src/main/java/Uses.java", """
                class Uses {
                    String direct(Path p) {
                        try {
                            return Reader.read(p);
                        } catch (Exception e) {
                            return null;
                        }
                    }

                    String wrapped(Path p) {
                        try {
                            return Projects.load(p);
                        } catch (RuntimeException | IOException e) {
                            return null;
                        }
                    }

                    String letThrough(Path p) {
                        try {
                            return Projects.load(p);
                        } catch (UserConfigParseException unparsed) {
                            throw unparsed;
                        } catch (Exception e) {
                            return null;
                        }
                    }

                    String rendered(Path p) {
                        try {
                            return Reader.read(p);
                        } catch (Exception e) {
                            return Errors.text(e);
                        }
                    }
                }
                """);
        assertThat(sites(HouseTree.of(root)))
                .containsExactly(
                        "m/src/main/java/Uses.java:5: catch (Exception e) around Reader.read",
                        "m/src/main/java/Uses.java:13: catch (RuntimeException | IOException e) around Projects.load");
    }

    /** The reads: every method whose javadoc declares the throw, so a new strict reader is followed. */
    private static List<Callee> doors(RepoText text) {
        List<Callee> out = new ArrayList<>();
        for (String rel : HouseTree.mainJava(text)) for (String d : declaredReads(text, rel)) out.add(callee(d, rel));
        return out;
    }

    private static List<String> sites(RepoText text) {
        List<Callee> doors = doors(text);
        List<String> files = HouseTree.mainJava(text);
        // One hop: a method that calls a read is a read to a caller in its own module.
        Map<String, List<Callee>> wrappers = new HashMap<>();
        for (String rel : files)
            for (String w : wrappersIn(text, rel, doors))
                wrappers.computeIfAbsent(moduleOf(rel), k -> new ArrayList<>()).add(callee(w, rel));
        List<String> out = new ArrayList<>();
        for (String rel : files) {
            for (String site : broadCatches(text, rel, doors, wrappers.getOrDefault(moduleOf(rel), List.of())))
                out.add(rel + ":" + site.replace("\t", ": "));
        }
        return out;
    }

    /** A javadoc that says the declaration under it throws {@code UserConfigParseException}. */
    private static final Pattern THROWS_CONFIG_ERROR =
            Pattern.compile("/\\*\\*(?:(?!\\*/).)*?@throws\\s+UserConfigParseException\\b.*?\\*/", Pattern.DOTALL);
    /** The name such a declaration declares: annotations skipped, the identifier before its {@code (}. */
    private static final Pattern DECLARED_NAME =
            Pattern.compile("\\s*(?:@\\w+(?:\\([^)]*\\))?\\s*)*[^;{=(]*?(\\w+)\\s*\\(");

    private static final Pattern METHOD_HEADER =
            Pattern.compile("(\\w+)\\s*\\((?:[^()]|\\([^()]*\\))*\\)\\s*(?:throws\\s+[\\w.\\s,]+)?$");
    private static final Pattern NOT_A_METHOD = Pattern.compile("=|->|\\b(?:class|record|interface|enum|new)\\b");
    private static final Pattern TYPE_HEADER = Pattern.compile("(?<![\\w$.])(?:class|interface|enum|record)\\s+(\\w+)");
    private static final Set<String> STATEMENT_KEYWORDS =
            Set.of("if", "for", "while", "switch", "catch", "synchronized", "try", "return", "else", "do", "throw");

    private static final Pattern TRY = Pattern.compile("(?<![\\w$])try\\s*");
    private static final Pattern CATCH = Pattern.compile("\\G\\s*catch\\s*\\(");
    private static final Pattern BROAD =
            Pattern.compile("(?<![\\w$.])(?:Exception|RuntimeException|Throwable)(?![\\w$])");
    private static final Pattern NARROW_CONFIG =
            Pattern.compile("(?<![\\w$])(?:UserConfigParseException|JkBuildParseException)(?![\\w$])");

    /** A method a call can name: its file's class, its own name, and the file that declares it. */
    private record Callee(String owner, String name, String file) {}

    /** A method or type body in blanked code: its name and the offsets of its braces. */
    private record Method(String name, int open, int close) {}

    /** The methods {@code rel} declares to throw {@code UserConfigParseException}, as "owner TAB name". */
    private static List<String> declaredReads(RepoText text, String rel) {
        String raw = text.blanked(rel, CodeText.Blank.NONE);
        if (!raw.contains("UserConfigParseException")) return List.of();
        List<Method> types = types(text.blanked(rel, CodeText.Blank.COMMENTS_AND_STRINGS));
        List<String> out = new ArrayList<>();
        Matcher doc = THROWS_CONFIG_ERROR.matcher(raw);
        while (doc.find()) {
            Matcher name = DECLARED_NAME.matcher(raw).region(doc.end(), raw.length());
            if (name.lookingAt()) out.add(ownerAt(types, doc.end(), rel) + "\t" + name.group(1));
        }
        return out;
    }

    /** The methods of {@code rel} that call one of {@code doors}, as "owner TAB name". */
    private static List<String> wrappersIn(RepoText text, String rel, List<Callee> doors) {
        String code = text.blanked(rel, CodeText.Blank.COMMENTS_AND_STRINGS);
        Pattern direct = calls(doors, List.of(), rel);
        if (!direct.matcher(code).find()) return List.of();
        List<Method> types = types(code);
        List<String> out = new ArrayList<>();
        for (Method m : methods(code)) {
            if (direct.matcher(code).region(m.open(), m.close()).find())
                out.add(ownerAt(types, m.open(), rel) + "\t" + m.name());
        }
        return out;
    }

    /**
     * One "line TAB site" per broad catch in {@code rel}, on a try around a read or a wrapper of its
     * module, that neither lets the config error through nor renders it.
     */
    private static List<String> broadCatches(RepoText text, String rel, List<Callee> doors, List<Callee> wrappers) {
        String code = text.blanked(rel, CodeText.Blank.COMMENTS_AND_STRINGS);
        List<String> out = new ArrayList<>();
        if (!code.contains("catch")) return out;
        Pattern reach = calls(doors, wrappers, rel);
        Matcher t = TRY.matcher(code);
        while (t.find()) {
            int open = t.end();
            if (open < code.length() && code.charAt(open) == '(')
                open = skipSpace(code, closing(code, open, '(', ')') + 1);
            if (open >= code.length() || code.charAt(open) != '{') continue;
            int close = closing(code, open, '{', '}');
            Matcher door = reach.matcher(code).region(open, close);
            if (!door.find()) continue;
            String read = door.group().replaceAll("\\s*\\($", "").replaceAll("\\s+", "");
            boolean through = false;
            int at = close + 1;
            Matcher c = CATCH.matcher(code);
            while (c.find(at) && c.start() == at) {
                int paren = c.end() - 1;
                int parenEnd = closing(code, paren, '(', ')');
                String types = code.substring(paren + 1, parenEnd);
                int body = code.indexOf('{', parenEnd);
                if (body < 0) break;
                int bodyEnd = closing(code, body, '{', '}');
                String handler = code.substring(body, bodyEnd + 1);
                String var = types.strip().replaceAll(".*\\s", "");
                if (NARROW_CONFIG.matcher(types).find()) {
                    through = true;
                } else if (BROAD.matcher(types).find() && !through) {
                    if (handlesConfigError(handler, var)) {
                        if (rethrows(handler, var)) through = true;
                    } else {
                        out.add(HouseTree.lineOf(code, c.start()) + "\tcatch (" + types.strip() + ") around " + read);
                    }
                }
                at = bodyEnd + 1;
            }
        }
        return out;
    }

    /** A callee from its "owner TAB name" line and the file that declares it. */
    private static Callee callee(String line, String file) {
        String[] parts = line.split("\t", 2);
        return new Callee(parts[0], parts[1], file);
    }

    /**
     * A call of a read or of a wrapper in {@code rel}'s module: {@code Owner.name(} anywhere, a bare
     * {@code name(} in the file that declares it.
     */
    private static Pattern calls(List<Callee> doors, List<Callee> wrappers, String rel) {
        String module = moduleOf(rel);
        Set<String> alternatives = new LinkedHashSet<>();
        for (Callee d : doors) addCall(alternatives, d, rel);
        for (Callee w : wrappers) if (moduleOf(w.file()).equals(module)) addCall(alternatives, w, rel);
        return Pattern.compile("(?:" + String.join("|", alternatives) + ")\\s*\\(");
    }

    private static void addCall(Set<String> alternatives, Callee c, String rel) {
        alternatives.add("(?<![\\w$])" + Pattern.quote(c.owner()) + "\\s*\\.\\s*" + Pattern.quote(c.name()));
        if (c.file().equals(rel)) alternatives.add("(?<![\\w$.])" + Pattern.quote(c.name()));
    }

    /** Every brace whose header reads as a method or constructor declaration, lambdas and statements left out. */
    private static List<Method> methods(String code) {
        List<Method> out = new ArrayList<>();
        for (int i = code.indexOf('{'); i >= 0; i = code.indexOf('{', i + 1)) {
            int from = Math.max(
                    code.lastIndexOf(';', i - 1), Math.max(code.lastIndexOf('{', i - 1), code.lastIndexOf('}', i - 1)));
            String header = code.substring(from + 1, i).strip();
            if (header.isEmpty() || NOT_A_METHOD.matcher(header).find()) continue;
            Matcher h = METHOD_HEADER.matcher(header);
            if (!h.find() || STATEMENT_KEYWORDS.contains(h.group(1))) continue;
            out.add(new Method(h.group(1), i, closing(code, i, '{', '}')));
        }
        return out;
    }

    /** The module a main source belongs to: its path before {@code src/main/java}. */
    private static String moduleOf(String rel) {
        int at = rel.indexOf("src/main/java/");
        return at < 0 ? "" : rel.substring(0, at);
    }

    /** Every class, interface, enum and record body in blanked code, by name. */
    private static List<Method> types(String code) {
        List<Method> out = new ArrayList<>();
        Matcher t = TYPE_HEADER.matcher(code);
        while (t.find()) {
            int open = code.indexOf('{', t.end());
            if (open >= 0) out.add(new Method(t.group(1), open, closing(code, open, '{', '}')));
        }
        return out;
    }

    /** The innermost type declared around {@code offset}: the name a caller qualifies its member with. */
    private static String ownerAt(List<Method> types, int offset, String rel) {
        String owner = "";
        int innermost = -1;
        for (Method t : types) {
            if (t.open() < offset && offset < t.close() && t.open() > innermost) {
                owner = t.name();
                innermost = t.open();
            }
        }
        if (!owner.isEmpty()) return owner;
        String file = rel.substring(rel.lastIndexOf('/') + 1);
        return file.endsWith(".java") ? file.substring(0, file.length() - 5) : file;
    }

    /** Whether a broad handler lets a config.toml error out or shows its message, which carries the position. */
    private static boolean handlesConfigError(String handler, String var) {
        String v = Pattern.quote(var);
        return handler.contains("UserConfigParseException")
                || rethrows(handler, var)
                || Pattern.compile("Errors\\.text\\(\\s*" + v + "\\s*\\)")
                        .matcher(handler)
                        .find()
                || Pattern.compile("(?<![\\w$])" + v + "\\.getMessage\\(\\)")
                        .matcher(handler)
                        .find();
    }

    private static boolean rethrows(String handler, String var) {
        return Pattern.compile("throw\\s+" + Pattern.quote(var) + "\\s*;")
                .matcher(handler)
                .find();
    }

    private static int skipSpace(String code, int i) {
        while (i < code.length() && Character.isWhitespace(code.charAt(i))) i++;
        return i;
    }

    /** The index of the bracket that closes the one at {@code open}; the last index when unbalanced. */
    private static int closing(String code, int open, char in, char out) {
        int depth = 0;
        for (int i = open; i < code.length(); i++) {
            char ch = code.charAt(i);
            if (ch == in) depth++;
            else if (ch == out && --depth == 0) return i;
        }
        return code.length() - 1;
    }
}
