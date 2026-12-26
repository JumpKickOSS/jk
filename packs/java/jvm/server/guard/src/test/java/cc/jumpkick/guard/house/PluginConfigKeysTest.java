// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.house;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.CodeText;
import cc.jumpkick.model.Variants;
import cc.jumpkick.testing.RepoText;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.tomlj.Toml;
import org.tomlj.TomlParseResult;
import org.tomlj.TomlTable;

/**
 * A plugin reads only the config keys its {@code jk-plugin.toml} declares under {@code [schema]}: an
 * undeclared key is refused in a user's table, so what reads it never sees a value. The reads are the
 * worker's (a config accessor called with a literal) and the descriptor's own conditions and
 * {@code ${config.…}} interpolations. That a worker and its descriptor name one wire prefix is the
 * declared rule {@code wire-prefix-pairs}.
 */
@Tag("tree")
class PluginConfigKeysTest {

    private static final Pattern CONFIG_READ =
            Pattern.compile("\\.(?:string|stringOpt|bool|stringList|group|intValue)\\(\\s*\"([^\"]+)\"");
    private static final Pattern CONDITION = Pattern.compile("\\bconfig\\s*=\\s*\"([^\"]+)\"");
    private static final Pattern INTERPOLATION = Pattern.compile("\\$\\{config\\.([^}]+)}");
    /** A TOML comment: a whole line, or a tail that holds no quote (a {@code #} in a string has one after it). */
    private static final Pattern COMMENT = Pattern.compile("(?m)(?:^|\\s)#[^\"\\n]*$|^\\s*#.*$");

    @Test
    void every_config_key_a_plugin_reads_is_declared_in_its_schema() {
        RepoText text = HouseTree.checkout();
        assertThat(descriptors(text)).as("plugin descriptors").hasSizeGreaterThan(15);
        assertThat(undeclared(text)).as("declare the key under [schema]").isEmpty();
    }

    @Test
    void an_undeclared_read_is_found_in_the_worker_and_in_the_descriptor(@TempDir Path root) throws Exception {
        HouseTree.plant(root, "plugins/demo/jk-plugin.toml", """
                [plugin]
                id = "demo"

                [schema]
                version = { type = "string" }

                [sub-schema.nested]
                name = { type = "string" }

                [[contribute.platform-dependency]]
                coordinate = "g:a:${config.version}:${config.flavour}"
                when = { config = "platform", equals = "true" }  # not ${config.comment}
                """);
        HouseTree.plant(root, "plugins/demo/src/main/java/Demo.java", """
                class Demo {
                    void run(Config c) {
                        c.string("version");
                        c.group("nested");
                        c.string("build-type");
                        c.string("variant.tier");
                        c.bool("quiet"); // c.bool("commented")
                    }
                }
                """);
        assertThat(undeclared(HouseTree.of(root)))
                .containsExactly(
                        "plugins/demo: flavour (jk-plugin.toml)",
                        "plugins/demo: platform (jk-plugin.toml)",
                        "plugins/demo: quiet (Demo.java)");
    }

    private static List<String> descriptors(RepoText text) {
        return text.files("plugins/*/jk-plugin.toml");
    }

    private static List<String> undeclared(RepoText text) {
        List<String> out = new ArrayList<>();
        for (String descriptor : descriptors(text)) {
            String module = descriptor.substring(0, descriptor.lastIndexOf('/'));
            String raw = text.blanked(descriptor, CodeText.Blank.NONE);
            Set<String> declared = declared(raw);
            TreeMap<String, String> reads = new TreeMap<>();
            for (String rel : text.files(module + "/src/main/java/**/*.java"))
                collect(CONFIG_READ, text.blanked(rel, CodeText.Blank.COMMENTS), rel, reads);
            String live = COMMENT.matcher(raw).replaceAll("");
            collect(CONDITION, live, descriptor, reads);
            collect(INTERPOLATION, live, descriptor, reads);
            reads.forEach((key, file) -> {
                String top = key.contains(".") ? key.substring(0, key.indexOf('.')) : key;
                // The build injects the chosen build type and each variant dimension (VariantApply).
                if (top.equals(Variants.BUILD_TYPE) || top.equals("variant") || declared.contains(top)) return;
                out.add(module + ": " + key + " (" + file.substring(file.lastIndexOf('/') + 1) + ")");
            });
        }
        return out;
    }

    /** The keys of {@code [schema]} and the tables of {@code [sub-schema]}. */
    private static Set<String> declared(String descriptor) {
        TomlParseResult doc = Toml.parse(descriptor);
        Set<String> out = new TreeSet<>();
        for (String name : List.of("schema", "sub-schema")) {
            TomlTable table = doc.getTable(name);
            if (table != null) out.addAll(table.keySet());
        }
        return out;
    }

    private static void collect(Pattern read, String text, String file, TreeMap<String, String> reads) {
        Matcher m = read.matcher(text);
        while (m.find()) reads.putIfAbsent(m.group(1), file);
    }
}
