// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.house;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.CodeText;
import cc.jumpkick.testing.RepoText;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Closure over jk's JSON field vocabulary: <strong>no decoder reads a key no encoder writes</strong>.
 * Such a read is a decoder for a field nothing sends: the encoder dropped it, or the two spell it
 * differently.
 *
 * <p><strong>What the patterns can see</strong>, because a rule's count is bounded by its detection
 * pattern and not by the defect:
 *
 * <ul>
 *   <li>Reads: a {@code Jsonl.<reader>(…, "literal")} call, arguments split with real paren and
 *       string-literal balancing so a nested call in receiver position is not a blind spot. A key
 *       passed as a <em>constant</em> is invisible: it is owned by definition, and its writer spells
 *       it from the same constant.
 *   <li>Writes: a {@code \"key\":} JSON-object literal inside a Java string, a {@code .put("key", …)}
 *       on a map, a typed field call on a JSON builder, a key of the pack host's {@code J.obj("key",
 *       value, …)}, or a map entry a Gradle init script jk ships sets, whose output the
 *       Gradle import reads.
 * </ul>
 */
@Tag("tree")
class WireKeyClosureTest {

    /** The scripts jk runs inside Gradle, whose output jk decodes. */
    private static final String GRADLE_SCRIPTS = "**/src/main/resources/**/*.gradle";

    /**
     * The one read written by tests alone: {@code sourceOutput} is a field of the Java compiler's
     * spec-file entry (JavaIncrementalCompiler), which nothing but its tests calls. It goes with
     * that entry.
     */
    private static final String PLUGIN_SPEC =
            "shared/plugin-sdk/src/main/java/cc/jumpkick/plugin/protocol/PluginSpec.java:";

    @Test
    void every_json_key_read_is_written_somewhere_in_the_tree() {
        RepoText text = HouseTree.checkout();
        assertThat(reads(text).keySet()).as("keys read by literal").hasSizeGreaterThan(40);
        List<String> orphans = new ArrayList<>(orphans(text));
        assertThat(orphans.removeIf(site -> site.startsWith("\"sourceOutput\" at " + PLUGIN_SPEC)))
                .as("the exception for sourceOutput is deleted once nothing needs it")
                .isTrue();
        assertThat(orphans)
                .as("each reads a JSON key nothing in the tree writes: delete the read, or spell it as its writer does")
                .isEmpty();
    }

    @Test
    void a_misspelt_read_is_found_and_every_kind_of_writer_counts(@TempDir Path root) throws Exception {
        HouseTree.plant(root, "m/src/main/java/Codec.java", """
                class Codec {
                    void encode(Map<String, Object> out) {
                        out.put("mapped", 1);
                        J.obj("first", List.of("not", "keys"), "second", 2);
                        String s = "{\\"literal\\":1}";
                        json.optionalString("typed", s);
                    }

                    void decode(String line) {
                        Jsonl.str(line, "mapped");
                        Jsonl.str(nested(line, "x"), "first");
                        Jsonl.intValue(line, "second", 0);
                        Jsonl.str(line, "literal");
                        Jsonl.str(line, "typed");
                        Jsonl.str(line, "scripted");
                        Jsonl.str(line, "assigned");
                        Jsonl.str(line, "maped");
                        Jsonl.str(line, "keys");
                    }
                }
                """);
        HouseTree.plant(root, "m/src/main/resources/x/model.init.gradle", "x.assigned = 1\nout << [scripted: 1]\n");
        assertThat(orphans(HouseTree.of(root)))
                .containsExactly(
                        "\"keys\" at m/src/main/java/Codec.java:18", "\"maped\" at m/src/main/java/Codec.java:17");
    }

    /** Each key read and never written, with where it is read. */
    private static List<String> orphans(RepoText text) {
        Set<String> writes = new LinkedHashSet<>();
        for (String rel : HouseTree.mainJava(text)) writtenKeys(text.blanked(rel, CodeText.Blank.NONE), writes);
        for (String rel : text.files(GRADLE_SCRIPTS)) {
            Matcher entry = GROOVY_ENTRY.matcher(text.blanked(rel, CodeText.Blank.COMMENTS));
            while (entry.find()) writes.add(entry.group(1) == null ? entry.group(2) : entry.group(1));
        }
        List<String> out = new ArrayList<>();
        reads(text).forEach((key, sites) -> {
            if (!writes.contains(key)) for (String site : sites) out.add("\"" + key + "\" at " + site);
        });
        return out;
    }

    /** Every key read by literal, with a "file:line" per file that reads it. */
    private static Map<String, List<String>> reads(RepoText text) {
        Map<String, List<String>> out = new TreeMap<>();
        for (String rel : HouseTree.mainJava(text)) readKeys(rel, text.blanked(rel, CodeText.Blank.NONE), out);
        return out;
    }

    // ---- scanning ------------------------------------------------------------------------------

    /** A map entry of a Groovy script: {@code [name: value, …]}, or {@code map.name = value}. */
    private static final Pattern GROOVY_ENTRY = Pattern.compile("[\\[,]\\s*(\\w+)\\s*:|\\b\\w+\\.(\\w+)\\s*=(?!=)");

    private static final Pattern PACK_OBJECT = Pattern.compile("\\bJ\\.obj\\s*\\(");

    private static final Pattern READER =
            Pattern.compile("Jsonl\\.(?:str|intValue|longValue|doubleValue|bool|has|strArray|nested|strMap)\\s*\\(");

    private static final Pattern JSON_KEY_LITERAL = Pattern.compile("\\\\\"([^\"\\\\]+)\\\\\"\\s*:");

    private static final Pattern MAP_PUT = Pattern.compile("\\.put\\(\\s*\"([^\"]+)\"\\s*,");

    /**
     * The typed field calls on {@code RequestJson}: {@code bool("key", …)}, {@code
     * optionalString("key", …)} and the rest, each name a whole word followed at once by its paren.
     * Found by name at each {@code (}, not by a regex alternation tried at every character.
     */
    private static final Set<String> REQUEST_FIELD_CALLS = Set.of(
            "bool",
            "number",
            "string",
            "array",
            "map",
            "token",
            "optionalTrue",
            "optionalString",
            "optionalNonBlankString",
            "optionalNonEmptyString",
            "optionalNumber",
            "optionalArray",
            "optionalMap",
            "optionalToken");

    /** The first argument of a request field call, a string literal followed by a comma. */
    private static final Pattern REQUEST_FIELD_KEY = Pattern.compile("\\s*\"([^\"]+)\"\\s*,");

    /** Every key read as a string literal: the second argument of a {@code Jsonl} reader call. */
    private static void readKeys(String rel, String body, Map<String, List<String>> out) {
        if (!body.contains("Jsonl.")) return;
        Matcher m = READER.matcher(body);
        Set<String> seen = new LinkedHashSet<>();
        while (m.find()) {
            List<String> args = arguments(body, m.end());
            if (args.size() < 2) continue;
            String key = stringLiteral(args.get(1).strip());
            if (key == null || !seen.add(key)) continue;
            out.computeIfAbsent(key, k -> new ArrayList<>()).add(rel + ":" + HouseTree.lineOf(body, m.start()));
        }
    }

    private static void writtenKeys(String body, Set<String> keys) {
        // Each pattern starts with a fixed fragment; a file without it is skipped before the regex.
        if (body.contains("\\\"")) {
            Matcher literal = JSON_KEY_LITERAL.matcher(body);
            while (literal.find()) keys.add(literal.group(1));
        }
        if (body.contains(".put(")) {
            Matcher put = MAP_PUT.matcher(body);
            while (put.find()) keys.add(put.group(1));
        }
        Matcher object = PACK_OBJECT.matcher(body);
        while (object.find()) {
            List<String> args = arguments(body, object.end());
            for (int i = 0; i < args.size(); i += 2) {
                String key = stringLiteral(args.get(i).strip());
                if (key != null) keys.add(key);
            }
        }
        Matcher requestField = REQUEST_FIELD_KEY.matcher(body);
        for (int paren = body.indexOf('('); paren >= 0; paren = body.indexOf('(', paren + 1)) {
            int start = paren;
            while (start > 0 && isWordChar(body.charAt(start - 1))) start--;
            if (start == paren || !REQUEST_FIELD_CALLS.contains(body.substring(start, paren))) continue;
            requestField.region(paren + 1, body.length());
            if (requestField.lookingAt()) keys.add(requestField.group(1));
        }
    }

    /** A regex word character ({@code \w}), so a call name starts where {@code \b} would put it. */
    private static boolean isWordChar(char c) {
        return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9');
    }

    /**
     * Split the argument list that starts at {@code from} (just past the opening paren) on top-level
     * commas, respecting nested parens/brackets/braces and string and char literals. A regex that
     * gives up on a comma inside a receiver call is exactly the blind spot that makes a green scan
     * meaningless.
     */
    private static List<String> arguments(String body, int from) {
        List<String> args = new ArrayList<>();
        StringBuilder current = new StringBuilder();
        int depth = 0;
        for (int i = from; i < body.length(); i++) {
            char c = body.charAt(i);
            if (c == '"' || c == '\'') {
                int end = literalEnd(body, i);
                current.append(body, i, Math.min(end, body.length()));
                i = end - 1;
                continue;
            }
            if (c == '(' || c == '[' || c == '{') depth++;
            else if (c == ')' || c == ']' || c == '}') {
                if (depth == 0) {
                    args.add(current.toString());
                    return args;
                }
                depth--;
            } else if (c == ',' && depth == 0) {
                args.add(current.toString());
                current.setLength(0);
                continue;
            }
            current.append(c);
        }
        return args;
    }

    /** Index just past the string or char literal whose opening quote sits at {@code start}. */
    private static int literalEnd(String body, int start) {
        char quote = body.charAt(start);
        for (int i = start + 1; i < body.length(); i++) {
            char c = body.charAt(i);
            if (c == '\\') {
                i++;
                continue;
            }
            if (c == quote) return i + 1;
        }
        return body.length();
    }

    /** The content of {@code arg} when it is a plain string literal, else {@code null}. */
    private static @Nullable String stringLiteral(String arg) {
        if (arg.length() < 2 || arg.charAt(0) != '"' || arg.charAt(arg.length() - 1) != '"') return null;
        String inner = arg.substring(1, arg.length() - 1);
        return inner.contains("\"") ? null : inner;
    }
}
