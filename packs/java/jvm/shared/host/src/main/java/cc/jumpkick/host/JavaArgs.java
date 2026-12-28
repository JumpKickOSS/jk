// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import java.io.IOException;
import java.nio.charset.Charset;
import java.nio.charset.CharsetEncoder;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Set;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The arguments of a JDK program, as its launcher reads them: the one writer of {@code @argfile}s,
 * and the one check that a command line reaches the program unchanged.
 *
 * <p>A launcher decodes its command line, and {@code java} its argument files too, in the system's
 * encoding ({@code sun.jnu.encoding}), which on Windows is the ANSI code page and not UTF-8. The
 * JDK's other tools read an argument file themselves, as UTF-8 ({@link #write}). A letter the
 * system's encoding lacks has no spelling the launcher takes: {@code JDK_JAVA_OPTIONS} is decoded the same way, a Windows
 * volume has short 8.3 names only when it was set up to, a path relative to the working directory
 * reaches neither jk's home nor another drive, and a JDK in such a folder does not start at all. So
 * there is one rule: a command with such a letter is refused, naming what holds it, before the
 * launcher would fail with a class or a jar not found.
 */
public final class JavaArgs {

    /** The JDK's launchers jk starts, by name without a suffix. */
    private static final Set<String> LAUNCHERS =
            Set.of("java", "javaw", "javac", "javadoc", "jar", "jcmd", "jlink", "jmod", "jpackage", GraalLauncher.NAME);

    private JavaArgs() {}

    /**
     * What makes a JVM write its standard streams in UTF-8, as jk reads what a program it starts
     * prints. Left alone a JVM whose output is redirected writes the system's encoding: a Windows
     * code page, where a letter outside ASCII is read as another and a secret that holds one is not
     * found, or ASCII under the C locale. The default charset is not changed, which a test or a
     * program may ask for.
     *
     * <p>JDK 17 and 18 know only these names. From 19 the documented ones ({@code stdout.encoding}) decide, and
     * the JDK gives them these values where they are not set: so a user's own arguments win by either
     * name, wherever they stand after these.
     */
    public static final List<String> UTF8_OUTPUT =
            List.of("-Dsun.stdout.encoding=UTF-8", "-Dsun.stderr.encoding=UTF-8");

    /**
     * {@code command} with {@link #UTF8_OUTPUT} before every argument of its own when it starts a JDK
     * program; itself when it starts another.
     */
    static List<String> printingUtf8(List<String> command) {
        if (command.isEmpty()) return command;
        String name = name(command.get(0));
        if (!LAUNCHERS.contains(name) || name.equals(GraalLauncher.NAME)) return command;
        boolean java = name.equals("java") || name.equals("javaw");
        List<String> flags =
                java ? UTF8_OUTPUT : UTF8_OUTPUT.stream().map(f -> "-J" + f).toList();
        if (command.size() > flags.size()
                && command.subList(1, 1 + flags.size()).equals(flags)) return command;
        List<String> out = new ArrayList<>(command);
        out.addAll(1, flags);
        return out;
    }

    /**
     * Writes {@code args} to {@code file} as {@code program} reads it, one quoted token a line, and
     * returns what the program is given in their place. {@code javac} and {@code javadoc} read the
     * file in their JVM's default charset, which before JDK 18 is the system's: they are told UTF-8.
     *
     * @throws IOException when the file cannot be written, or {@code program} cannot read an argument
     */
    public static List<String> write(Path file, String program, List<String> args) throws IOException {
        String name = name(program);
        Charset charset = name.equals("java") ? launcherCharset() : StandardCharsets.UTF_8;
        refuse(program, args, charset);
        StringBuilder body = new StringBuilder();
        for (String a : args) body.append(token(a)).append('\n');
        Files.writeString(file, body, charset);
        String path = file.toAbsolutePath().normalize().toString();
        String named = "@" + (name.equals("java") ? openable(path, Os.isWindows()) : path);
        return name.startsWith("java") && !name.equals("java")
                ? List.of("-J-Dfile.encoding=UTF-8", named)
                : List.of(named);
    }

    /** The longest path Windows opens for a program that has not asked for longer ones, as no JDK's launcher has. */
    private static final int WINDOWS_PATH = 259;

    /**
     * {@code path} as {@code java}'s launcher opens it: on Windows a longer one than the system's
     * limit has the prefix that lifts it.
     */
    static String openable(String path, boolean windows) {
        if (!windows || path.length() <= WINDOWS_PATH || path.startsWith("\\\\?\\")) return path;
        return path.startsWith("\\\\") ? "\\\\?\\UNC" + path.substring(1) : "\\\\?\\" + path;
    }

    /** Refuses {@code command} when it starts a JDK program that cannot read all of it. */
    static void check(List<String> command) throws IOException {
        if (command.isEmpty() || !LAUNCHERS.contains(name(command.get(0)))) return;
        refuse(command.get(0), command, launcherCharset());
    }

    /**
     * {@code arg} as one token of an argument file, always quoted: outside quotes the file's grammar
     * ends a token at white space, opens a quoted run at a quote and a comment at a {@code #},
     * wherever in the token it stands. Inside, only a backslash, the quote and a line's end need a
     * backslash.
     */
    public static String token(String arg) {
        StringBuilder out = new StringBuilder("\"");
        for (int i = 0; i < arg.length(); i++) {
            char c = arg.charAt(i);
            switch (c) {
                case '\\':
                case '"':
                    out.append('\\').append(c);
                    break;
                case '\n':
                    out.append("\\n");
                    break;
                case '\r':
                    out.append("\\r");
                    break;
                case '\f':
                    out.append("\\f");
                    break;
                default:
                    out.append(c);
            }
        }
        return out.append('"').toString();
    }

    /** What {@code java} cannot read of {@code text} on this system, said as an error; null when it reads it all. */
    public static @Nullable String unreadable(String text) {
        return unreadable("java", List.of(text), launcherCharset());
    }

    private static void refuse(String program, List<String> args, Charset charset) throws IOException {
        String why = unreadable(name(program), args, charset);
        if (why != null) throw new IOException(why);
    }

    /** The first argument {@code charset} lacks a letter of, narrowed to the element of a path list that holds it. */
    private static @Nullable String unreadable(String program, List<String> args, Charset charset) {
        CharsetEncoder encoder = charset.newEncoder();
        for (String arg : args) {
            if (encoder.canEncode(arg)) continue;
            String named = arg;
            for (String element : arg.split(Pattern.quote(Classpaths.SEPARATOR), -1)) {
                if (encoder.canEncode(element)) continue;
                named = element;
                break;
            }
            return named + ": " + program + " cannot read it in the system encoding " + charset.name()
                    + ", which lacks " + lacking(named, encoder)
                    + ": use a folder or name without such letters";
        }
        return null;
    }

    /** The letters of {@code text} that {@code encoder} lacks, each once. */
    private static String lacking(String text, CharsetEncoder encoder) {
        List<String> out = new ArrayList<>();
        text.codePoints()
                .mapToObj(Character::toString)
                .filter(c -> !encoder.canEncode(c))
                .distinct()
                .forEach(out::add);
        return String.join(" ", out);
    }

    /** The encoding a launcher decodes its command line in, and {@code java} its argument files. */
    private static Charset launcherCharset() {
        String name = System.getProperty("sun.jnu.encoding");
        return name == null ? Charset.defaultCharset() : Charset.forName(name);
    }

    /** {@code program}'s file name, lower-case, without the suffix Windows starts it by. */
    private static String name(String program) {
        Path file = Path.of(program).getFileName();
        String name = file == null ? "" : file.toString().toLowerCase(Locale.ROOT);
        return name.endsWith(".exe") || name.endsWith(".cmd") ? name.substring(0, name.length() - 4) : name;
    }
}
