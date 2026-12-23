// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.run.SourceLocation;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;
import org.tomlj.Toml;
import org.tomlj.TomlTable;

/**
 * A {@code jk.toml} value of the wrong type, or a key its table does not know, fails the parse
 * with a {@link JkBuildParseException} at that key: never tomlj's own exception, never a silent drop.
 */
class TomlTableReaderTest {

    private static final String HEAD = "name = \"m\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\n";

    @TempDir
    Path tmp;

    private Path manifest(String body) throws Exception {
        Path f = tmp.resolve("jk.toml");
        String text = body.replace("|", "\n");
        // A body behind ^ is a top-level key, which goes above HEAD's [java].
        Files.writeString(f, text.startsWith("^") ? text.substring(1) + "\n" + HEAD : HEAD + text);
        return f;
    }

    @ParameterizedTest
    @CsvSource(
            delimiter = ';',
            value = {
                "[java.manifest]|Foo = 1; java.manifest.Foo must be a string",
                "[java.variants.flavor]|default = 1|[java.variants.flavor.free]; [java.variants.flavor].default must be a string",
                "[java.image]|base = 1; java.image.base must be a string",
                "[java.image]|aot-cache = 'yes'; java.image.aot-cache must be true or false",
                "[java.image]|ports = 1; java.image.ports must be an array",
                "[java.build]|lint = 'no'; [java.build].lint must be true or false",
                "[java.build]|extra-src = 'x'; [java.build].extra-src must be an array",
                "[test]|workers = '2'; [test].workers must be an integer >= 0",
                "[java.test]|jvm-args = 'x'; [java.test].jvm-args must be an array of JVM flags",
                "[java.dependencies]|foo = { group = 'g', name = 'a', version = '1', optional = 'yes' }; java.dependencies.foo.optional must be true or false",
                "[java.dependencies]|foo = { group = 'g', name = 'a', version = '1', classifier = 1 }; java.dependencies.foo.classifier must be a string",
                "[java.dependencies]|foo = { group = 'g', name = 'a', version = 1 }; java.dependencies.foo.version must be a string",
                "[java.dependencies]|foo = { git = 'https://x/y.git', submodules = 'no' }; java.dependencies.foo.submodules must be true or false",
                "[java.native]|main = 1; [java.native].main must be a string",
                "[java.resolve]|platform = 1; [java.resolve].platform must be a string",
                "[java.application]|main = 1; [java.application].main must be a string",
                "[profiles.dev]|inherits = 1; profiles.dev.inherits must be a string",
                "[[java.kotlin-plugins]]|coordinate = 1; [[java.kotlin-plugins]].coordinate must be a string",
                "[java.plugins]|foo = { sha256 = 1 }; java.plugins.foo.sha256 must be a string",
                "[workspace]|members = ['a']|[workspace.java.dependencies]|foo = { group = 1, version = '1' }; workspace.java.dependencies.foo.group must be a string",
                "[java.m2]|integration = 'yes'; [java.m2].integration must be true or false",
                "[java.resources]|properties = 1; [java.resources] properties must be a table",
                "^description = 1; description must be a string",
                "layout = 1; java.layout must be a string",
                "kotlin = 1; java.kotlin must be a version string",
                "variants = 1; `java.variants` must be a table",
                "manifest = 1; `java.manifest` must be a table",
                "repositories = 1; `java.repositories` must be a table",
                "^profiles = 1; `profiles` must be a table",
                "features = 1; `java.features` must be a table",
                "application = 1; `java.application` must be a table",
                "^workspace = 1; `workspace` must be a table",
                "^test = 1; `test` must be a table",
                "dependencies = 1; [java.dependencies] must be a table",
                "[java.image]|bogus = 1; [java.image] unknown key `bogus`",
                "[test]|bogus = 1; [test] unknown key `bogus`",
            })
    void a_mistyped_or_unknown_key_is_a_parse_error(String body, String message) throws Exception {
        Path f = manifest(body.replace('\'', '"'));
        assertThatThrownBy(() -> JkBuildParser.parse(f))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining(message);
    }

    @ParameterizedTest
    @CsvSource(
            delimiter = ';',
            value = {
                "[java.train]|command = 1; [java.train] command must be a string",
                "[java.train]|require-fresh = 'yes'; [java.train] require-fresh must be true or false",
                "[java.train]|bogus = 1; [java.train] unknown key `bogus`",
                "[[java.train.profile]]|name = 'p'|bogus = 1; unknown key `bogus`",
                "[[java.train.profile]]|name = 'p'|args = [1]; to be a list of strings",
                "train = 1; `java.train` must be a table",
            })
    void the_train_table_is_strict(String body, String message) throws Exception {
        Path f = manifest(body.replace('\'', '"'));
        assertThatThrownBy(() -> JkBuildParser.trainConfig(f))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining(message);
    }

    @ParameterizedTest
    @CsvSource(
            delimiter = ';',
            value = {
                "[java.deny]|yanked = 1; java.deny.yanked must be a string",
                "[java.deny]|bogus = 1; [java.deny] unknown key `bogus`",
                "[java.deny.sources]|allow = ['x']; [java.deny.sources] unknown key `allow`",
                "[java.deny.licenses]|deny = 'GPL-*'; [java.deny.licenses] deny must be an array",
                "deny = 1; `java.deny` must be a table",
            })
    void the_deny_table_is_strict(String body, String message) throws Exception {
        Path f = manifest(body.replace('\'', '"'));
        assertThatThrownBy(() -> JkBuildParser.denyPolicy(f))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining(message);
    }

    @ParameterizedTest
    @CsvSource(
            delimiter = ';',
            value = {
                "[workspace]|members = ['a']|bogus = 1; [workspace] unknown key `bogus`",
                "^guards = 1; `guards` must be a table",
                "[guards]|bogus = 1; [guards] unknown key `bogus`",
                "^graph = 1; `graph` must be a table",
                "[graph]|bogus = 1; [graph] unknown key `bogus`",
                "^release = 1; `release` must be a table",
                "[release]|bogus = 1; [release] unknown key `bogus`",
                "deny = 1; `java.deny` must be a table",
                "[java.deny]|bogus = 1; [java.deny] unknown key `bogus`",
                "train = 1; `java.train` must be a table",
                "[java.train]|bogus = 1; [java.train] unknown key `bogus`",
                "node = true; java.node must be a string",
                "[java.node]|bogus = 1; [java.node] unknown key `bogus`",
                "jvm = 1; `java.jvm` must be a table",
                "[java.jvm]|max-ram-precent = 50; [java.jvm] unknown key `max-ram-precent`",
                "[java.jvm]|gc = 1; java.jvm.gc must be a string",
                "[java.jvm]|gc = 'zgcc'; java.jvm.gc must be one of default, none, g1, zgc, parallel, serial",
                "[java.jvm]|string-dedup = 'no'; java.jvm.string-dedup must be true or false",
                "[java.jvm]|max-ram-percent = '50'; java.jvm.max-ram-percent must be a number above 0 and at most 100",
                "[java.jvm]|max-ram-percent = 0; java.jvm.max-ram-percent must be a number above 0 and at most 100",
                "[java.jvm]|max-ram-percent = 150; java.jvm.max-ram-percent must be a number above 0 and at most 100",
                "[java.jvm]|args = '-Xmx2g'; `java.jvm.args` to be a list of strings",
                "[java.jvm]|args = [1]; `java.jvm.args` to be a list of strings",
            })
    void a_table_another_command_reads_is_checked_by_every_parse(String body, String message) throws Exception {
        Path f = manifest(body.replace('\'', '"'));
        assertThatThrownBy(() -> JkBuildParser.parse(f))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining(message);
    }

    @Test
    void a_jvm_table_with_every_key_parses() throws Exception {
        Path f =
                manifest("[java.jvm]\nmax-ram-percent = 12.5\ngc = \"ZGC\"\nstring-dedup = false\nargs = [\"-Xss2m\"]");
        JkBuildParser.parse(f);
        assertThat(JkBuildParser.jvmTuning(f)).isEqualTo(new PluginTuning(12.5, "ZGC", false, List.of("-Xss2m")));
    }

    @Test
    void a_bare_node_number_is_the_node_version() throws Exception {
        assertThat(JkBuildParser.parse(manifest("node = 1"))
                        .project()
                        .nodeSpec()
                        .version())
                .isEqualTo("1");
    }

    @Test
    void a_refusal_is_located_at_the_key() throws Exception {
        Path f = manifest("[java.image]\nname = \"app\"\nbase = 1\n");
        assertThatThrownBy(() -> JkBuildParser.parse(f))
                .isInstanceOfSatisfying(JkBuildParseException.class, e -> assertThat(e.location())
                        .isEqualTo(SourceLocation.at(8, 1).in(f)));
    }

    @Test
    void a_key_is_one_key_even_with_a_dot_in_it() {
        TomlTable table = Toml.parse("\"a.b\" = \"x\"\n[a]\nb = 1\n");
        assertThat(TomlTableReader.optionalString(table, "a.b", "a.b")).isEqualTo("x");
        assertThat(TomlTableReader.optionalInt(table, "missing", "missing")).isNull();
        assertThatThrownBy(() -> TomlTableReader.optionalInt(Toml.parse("n = 3000000000\n"), "n", "n"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessage("n must be an integer");
        assertThatThrownBy(() -> TomlTableReader.rejectUnknownKeys(table, List.of("a.b"), "[root]"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessage("[root] unknown key `a` (did you mean `a.b`?) — expected one of: a.b");
    }
}
