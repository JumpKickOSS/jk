// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.jsonl.JsonFields;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.objectweb.asm.tree.ClassNode;

/**
 * One Kotlin or Groovy source for {@link LangFacts}: its text, its code with comments and string
 * text masked, its identifier tokens by line, the classes compiled from it, and the facts built
 * for it, which it writes as one fragment line.
 */
final class LangSource {

    /** A source's package statement, in its masked code. */
    static final Pattern PACKAGE = Pattern.compile("(?m)^\\s*package\\s+([\\w.]+)");

    final String rel;
    final String text;
    final String digest;
    final String pkg;
    final boolean kotlin;
    final String code; // text with comments and string text blanked
    final int[] lineStarts;
    final List<Tok> toks = new ArrayList<>();
    final Map<Integer, List<Tok>> byLine = new HashMap<>();
    final List<ClassNode> classes = new ArrayList<>();

    /** The copies kotlinc wrote for this source's calls of inline functions, each with its caller (null: not known). */
    final Map<ClassNode, LangCopies.@Nullable Caller> copies = new LinkedHashMap<>();

    final List<String> symbols = new ArrayList<>();
    final Map<String, Integer> symbolIds = new HashMap<>();
    final Set<String> decls = new LinkedHashSet<>();
    final Set<String> refs = new LinkedHashSet<>();
    final Set<String> mentions = new LinkedHashSet<>();
    final Set<Tok> claimed = new HashSet<>();
    final Map<String, Integer> cursor = new HashMap<>();

    /** The targets bound by the compiler, each with the span it is bound at. */
    private final Set<String> bound = new HashSet<>();

    /** The spans something is bound at. */
    private final Set<String> boundSpans = new HashSet<>();

    /** A Kotlin function's {@code @JvmName}: the name its classes have, and what stands before it. */
    private static final Pattern JVM_NAME = Pattern.compile("@JvmName\\s*\\(\\s*\"([^\"$]+)\"\\s*\\)");

    /** The functions compiled under another name ({@code @JvmName}), by that name: the token each is declared by. */
    final Map<String, Tok> renamed = new HashMap<>();

    LangSource(String rel, String text, String digest) {
        this.rel = rel;
        this.text = text;
        this.digest = digest;
        this.kotlin = rel.endsWith(".kt") || rel.endsWith(".kts");
        this.code = mask(text, kotlin);
        Matcher m = PACKAGE.matcher(code);
        this.pkg = m.find() ? m.group(1) : "";
        List<Integer> starts = new ArrayList<>();
        starts.add(0);
        for (int i = 0; i < text.length(); i++) if (text.charAt(i) == '\n') starts.add(i + 1);
        lineStarts = starts.stream().mapToInt(Integer::intValue).toArray();
        tokenize();
        if (kotlin) renamed();
    }

    private void renamed() {
        Matcher m = JVM_NAME.matcher(text);
        while (m.find()) {
            if (code.charAt(m.start()) != '@') continue; // in a comment
            Tok t = toks.stream().filter(x -> x.start > m.end()).findFirst().orElse(null);
            while (t != null && !t.text.equals("fun") && t.index + 1 < toks.size()) t = toks.get(t.index + 1);
            while (t != null && after(t.end) != '(') t = t.index + 1 < toks.size() ? toks.get(t.index + 1) : null;
            if (t != null) renamed.putIfAbsent(m.group(1), t);
        }
    }

    int lines() {
        return lineStarts.length;
    }

    int lineOf(int offset) {
        int lo = 0;
        int hi = lineStarts.length - 1;
        while (lo < hi) {
            int mid = (lo + hi + 1) >>> 1;
            if (lineStarts[mid] <= offset) lo = mid;
            else hi = mid - 1;
        }
        return lo + 1;
    }

    private void tokenize() {
        int n = code.length();
        for (int i = 0; i < n; ) {
            char c = code.charAt(i);
            if (Character.isJavaIdentifierStart(c)) {
                int j = i + 1;
                while (j < n && Character.isJavaIdentifierPart(code.charAt(j))) j++;
                Tok t = new Tok(code.substring(i, j), i, j, lineOf(i), toks.size());
                toks.add(t);
                byLine.computeIfAbsent(t.line, k -> new ArrayList<>()).add(t);
                i = j;
            } else if (c == '`' && kotlin) {
                int j = code.indexOf('`', i + 1);
                int nl = code.indexOf('\n', i + 1);
                if (j < 0 || (nl >= 0 && nl < j)) {
                    i++;
                    continue;
                }
                Tok t = new Tok(code.substring(i + 1, j), i + 1, j, lineOf(i), toks.size());
                toks.add(t);
                byLine.computeIfAbsent(t.line, k -> new ArrayList<>()).add(t);
                i = j + 1;
            } else {
                i++;
            }
        }
    }

    @Nullable
    Tok prev(Tok t) {
        return t.index > 0 ? toks.get(t.index - 1) : null;
    }

    /** The first character after {@code offset} that is not white space, or 0. */
    char after(int offset) {
        for (int i = offset; i < code.length(); i++) {
            char c = code.charAt(i);
            if (!Character.isWhitespace(c)) return c;
        }
        return 0;
    }

    /** The last character before {@code offset} that is not white space, or 0. */
    char before(int offset) {
        for (int i = offset - 1; i >= 0; i--) {
            char c = code.charAt(i);
            if (!Character.isWhitespace(c)) return c;
        }
        return 0;
    }

    int sym(String s) {
        Integer id = symbolIds.get(s);
        if (id == null) {
            id = symbols.size();
            symbols.add(s);
            symbolIds.put(s, id);
        }
        return id;
    }

    /** [line, col, endCol] or [line, col, endLine, endCol]: 1-based, columns in UTF-8 bytes. */
    String span(int start, int end) {
        int l1 = lineOf(start);
        int l2 = lineOf(Math.max(start, end));
        int c1 = byteCol(l1, start);
        int c2 = byteCol(l2, end);
        return l1 == l2 ? "[" + l1 + "," + c1 + "," + c2 + "]" : "[" + l1 + "," + c1 + "," + l2 + "," + c2 + "]";
    }

    private int byteCol(int line, int pos) {
        int from = lineStarts[line - 1];
        int n = 1;
        for (int i = from; i < pos && i < text.length(); i++) {
            char ch = text.charAt(i);
            if (ch < 0x80) n += 1;
            else if (ch < 0x800) n += 2;
            else if (Character.isHighSurrogate(ch)) {
                n += 4;
                i++;
            } else n += 3;
        }
        return n;
    }

    /** A reference from {@code from} (null: the file) to {@code to}, at {@code span}. */
    void ref(@Nullable String from, String to, String rel, String span, @Nullable String ctx, @Nullable String grade) {
        if (grade == null) {
            bound.add(to + "\0" + span);
            boundSpans.add(span);
        }
        JsonFields r = JsonFields.object();
        if (from != null) r.number("from", sym(from));
        refs.add(r.number("to", sym(to))
                .string("rel", rel)
                .token("span", span)
                .optionalString("grade", grade)
                .optionalString("ctx", ctx)
                .finish());
    }

    /** Whether the compiled code refers to {@code to} at {@code span}. */
    boolean bound(String to, String span) {
        return bound.contains(to + "\0" + span);
    }

    /** Whether the compiled code refers to anything at {@code span}. */
    boolean boundAt(String span) {
        return boundSpans.contains(span);
    }

    /** A read of some constant named {@code name}, its class unknown ({@code ctx} says why): every one is a lead. */
    void namedConstant(@Nullable String from, String name, String span, String ctx) {
        JsonFields m = JsonFields.object();
        if (from != null) m.number("from", sym(from));
        mentions.add(m.string("kind", "name")
                .string("text", name)
                .string("rel", "read")
                .token("span", span)
                .string("ctx", ctx)
                .string("scheme", "java")
                .array("kinds", List.of("constant"))
                .finish());
    }

    /**
     * A call of a method named {@code name} whose declaration the compiled code does not show ({@code
     * ctx} says why): the linker finds it by name and grades it. {@code hidden}: whatever its
     * visibility, since nothing checked it.
     */
    void namedCall(@Nullable String from, String name, String span, String ctx, boolean hidden) {
        named(from, name, "call", List.of(), span, ctx, hidden);
    }

    /** A read or write of a field or property named {@code name} on a value whose type is not known, as {@link #namedCall}. */
    void namedField(@Nullable String from, String name, boolean write, String span, String ctx) {
        named(from, name, write ? "write" : "read", List.of("field", "constant", "property"), span, ctx, true);
    }

    private void named(
            @Nullable String from,
            String name,
            String rel,
            List<String> kinds,
            String span,
            String ctx,
            boolean hidden) {
        JsonFields m = JsonFields.object();
        if (from != null) m.number("from", sym(from));
        mentions.add(m.string("kind", "name")
                .string("text", name)
                .string("rel", rel)
                .token("span", span)
                .string("ctx", ctx)
                .string("scheme", "java")
                .optionalArray("kinds", kinds)
                .bool("unique", true)
                .token("hidden", Boolean.toString(hidden))
                .finish());
    }

    /** The package declaration at {@code [s, e)}, its statement at {@code [xs, xe)}. */
    void packageDecl(String pkgSym, int s, int e, int xs, int xe) {
        decls.add(JsonFields.object()
                .number("sym", sym(pkgSym))
                .string("kind", "module")
                .string("sub", "package")
                .string("name", pkg)
                .token("span", span(s, e))
                .token("extent", span(xs, xe))
                .finish());
    }

    /** The source's fragment: one line of JSON, in the form {@link GraphFacts#head(String)} reads. */
    String fragment() {
        return GraphFacts.head(LangFacts.EXTRACTOR, LangFacts.VERSION, rel, digest)
                .array("symbols", symbols)
                .token("decls", GraphFacts.tokens(decls))
                .token("refs", GraphFacts.tokens(refs))
                .token("mentions", GraphFacts.tokens(mentions))
                .finish();
    }

    /** Whether {@code at} is a line of this source. */
    boolean holds(LangSmap.At at) {
        return at.file().equals(rel.substring(rel.lastIndexOf('/') + 1))
                && at.pkg().equals(pkg);
    }

    /** The code on {@code line} without the white space around it; null for a blank one. */
    @Nullable
    String lineSpan(int line) {
        int start = lineStarts[line - 1];
        int end = line < lines() ? lineStarts[line] - 1 : code.length();
        while (start < end && Character.isWhitespace(code.charAt(start))) start++;
        while (end > start && Character.isWhitespace(code.charAt(end - 1))) end--;
        return end > start ? span(start, end) : null;
    }

    /** An identifier in a source's code. */
    record Tok(String text, int start, int end, int line, int index) {}

    /**
     * {@code text} with comments and string literal text blanked to spaces (newlines kept, so
     * offsets and lines hold), the code inside a template ({@code ${…}}, Kotlin and Groovy) kept.
     */
    static String mask(String text, boolean kotlin) {
        char[] out = text.toCharArray();
        int n = out.length;
        ArrayDeque<int[]> stack = new ArrayDeque<>(); // open templates: {brace depth, quote kind}
        int i = 0;
        int depth = 0;
        // quote: 0 code, 1 "..." , 2 """...""", 3 '...'
        int quote = 0;
        while (i < n) {
            char c = text.charAt(i);
            if (quote == 0) {
                if (c == '/' && i + 1 < n && text.charAt(i + 1) == '/') {
                    while (i < n && text.charAt(i) != '\n') out[i++] = ' ';
                    continue;
                }
                if (c == '/' && i + 1 < n && text.charAt(i + 1) == '*') {
                    int nest = 0;
                    while (i < n) {
                        if (text.startsWith("/*", i)) {
                            nest++;
                            blank(out, i, i + 2);
                            i += 2;
                            if (!kotlin) nest = 1;
                            continue;
                        }
                        if (text.startsWith("*/", i)) {
                            nest--;
                            blank(out, i, i + 2);
                            i += 2;
                            if (nest <= 0) break;
                            continue;
                        }
                        if (out[i] != '\n') out[i] = ' ';
                        i++;
                    }
                    continue;
                }
                if (c == '"') {
                    quote = text.startsWith("\"\"\"", i) ? 2 : 1;
                    i += quote == 2 ? 3 : 1;
                    continue;
                }
                if (c == '\'') {
                    quote = 3;
                    if (!kotlin && text.startsWith("'''", i)) {
                        quote = 4;
                        i += 3;
                        continue;
                    }
                    i++;
                    continue;
                }
                if (c == '{') depth++;
                if (c == '}') {
                    if (!stack.isEmpty() && stack.peek()[0] == depth) {
                        quote = stack.pop()[1];
                        i++;
                        continue;
                    }
                    depth--;
                }
                i++;
                continue;
            }
            // inside a string
            if (c == '\\' && quote != 2) {
                blank(out, i, Math.min(n, i + 2));
                i += 2;
                continue;
            }
            boolean templates = quote == 1 || quote == 2 || (!kotlin && quote == 1);
            if (templates && c == '$' && i + 1 < n && text.charAt(i + 1) == '{') {
                stack.push(new int[] {depth, quote});
                quote = 0;
                i += 2;
                continue;
            }
            if (templates && c == '$' && i + 1 < n && Character.isJavaIdentifierStart(text.charAt(i + 1))) {
                // $name: a reference kept as code
                int j = i + 1;
                while (j < n && Character.isJavaIdentifierPart(text.charAt(j)) && text.charAt(j) != '$') j++;
                out[i] = ' ';
                i = j;
                continue;
            }
            if (quote == 1 && c == '"' || quote == 3 && c == '\'') {
                quote = 0;
                i++;
                continue;
            }
            if (quote == 2 && text.startsWith("\"\"\"", i)) {
                quote = 0;
                i += 3;
                continue;
            }
            if (quote == 4 && text.startsWith("'''", i)) {
                quote = 0;
                i += 3;
                continue;
            }
            if (c == '\n' && (quote == 1 || quote == 3)) {
                quote = 0; // an unterminated literal ends at its line
                i++;
                continue;
            }
            if (out[i] != '\n') out[i] = ' ';
            i++;
        }
        return new String(out);
    }

    private static void blank(char[] out, int from, int to) {
        for (int i = from; i < to && i < out.length; i++) if (out[i] != '\n') out[i] = ' ';
    }
}
