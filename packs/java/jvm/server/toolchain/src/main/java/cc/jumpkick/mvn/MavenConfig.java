// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Objects;
import java.util.Properties;
import java.util.function.Consumer;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The {@code -D} options of a build's {@code .mvn/maven.config}, which Maven reads as if they were
 * on its command line: they are user properties, so they fill {@code ${revision}} and every other
 * placeholder ahead of the POM's own {@code <properties>}. The file sits in the {@code .mvn}
 * directory of the nearest directory at or above the POM's that has one, the one Maven's launcher
 * takes as the project root.
 */
final class MavenConfig {

    /** The config's path below the project root. */
    static final String PATH = ".mvn/maven.config";

    /** Splits a line holding several options; Maven 3.9 and later want one per line, older ones any spacing. */
    private static final Pattern OPTIONS = Pattern.compile("\\s+(?=-)");

    private MavenConfig() {}

    /** The config Maven reads for a build of {@code pom}, whether or not the file exists. */
    static Path file(Path pom) {
        Path dir = Objects.requireNonNull(pom.toAbsolutePath().normalize().getParent(), "pom directory");
        for (Path at = dir; at != null; at = at.getParent()) {
            if (Files.isDirectory(at.resolve(".mvn"))) return at.resolve(PATH);
        }
        return dir.resolve(PATH);
    }

    /** The options of the config of {@code pom}'s build that say what its POMs mean; none with no readable file. */
    static Options read(Path pom) {
        Path config = file(pom);
        if (!Files.isRegularFile(config)) return NONE;
        try {
            return parse(Files.readAllLines(config, StandardCharsets.UTF_8));
        } catch (IOException unreadable) {
            return NONE;
        }
    }

    static final Options NONE = new Options(new Properties(), List.of());

    /**
     * What the options say.
     *
     * @param properties the {@code -D} user properties
     * @param profiles the {@code -P} profile ids, one switched off with a {@code !} before it
     */
    record Options(Properties properties, List<String> profiles) {}

    /**
     * The {@code -Dname=value} and {@code -Pid,id} options of {@code lines}, each in every spelling of
     * Maven's command line ({@code -D name=value}, {@code --define name=value}, {@code
     * --activate-profiles id}); a bare {@code -Dname} is {@code true}. Blank lines, {@code #}
     * comments and every other option are skipped.
     */
    static Options parse(List<String> lines) {
        Properties props = new Properties();
        List<String> profiles = new ArrayList<>();
        Consumer<String> define = text -> define(props, text);
        Consumer<String> activate = text -> profiles.addAll(profileIds(text));
        // The option whose value is the next word.
        @Nullable Consumer<String> next = null;
        for (String line : lines) {
            String text = line.strip();
            if (text.isEmpty() || text.startsWith("#")) continue;
            for (String option : OPTIONS.split(text)) {
                if (next != null) {
                    next.accept(option);
                    next = null;
                    continue;
                }
                boolean defines = option.startsWith("-D") || named(option, "--define");
                if (!defines && !option.startsWith("-P") && !named(option, "--activate-profiles")) continue;
                Consumer<String> takes = defines ? define : activate;
                int flag = option.startsWith("--") ? (defines ? "--define" : "--activate-profiles").length() : 2;
                String value = option.substring(flag).strip();
                if (value.isEmpty()) next = takes;
                else takes.accept(value.startsWith("=") ? value.substring(1) : value);
            }
        }
        return new Options(props, List.copyOf(profiles));
    }

    private static boolean named(String option, String name) {
        return option.equals(name) || option.startsWith(name + " ") || option.startsWith(name + "=");
    }

    /** The ids of a {@code -P} value: {@code a,+b} switched on, {@code !c,-d} off, written {@code !c}, {@code !d}. */
    static List<String> profileIds(String value) {
        List<String> ids = new ArrayList<>();
        for (String each : value.split(",")) {
            String id = each.strip();
            boolean off = id.startsWith("!") || id.startsWith("-");
            if (off || id.startsWith("+")) id = id.substring(1).strip();
            if (!id.isEmpty()) ids.add(off ? "!" + id : id);
        }
        return ids;
    }

    private static void define(Properties props, String definition) {
        String text = definition.strip();
        int eq = text.indexOf('=');
        String name = (eq < 0 ? text : text.substring(0, eq)).strip();
        if (name.isEmpty()) return;
        props.setProperty(name, eq < 0 ? "true" : text.substring(eq + 1).strip());
    }
}
