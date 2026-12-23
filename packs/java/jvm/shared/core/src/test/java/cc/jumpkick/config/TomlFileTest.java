// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class TomlFileTest {

    @Test
    void reads_scoped_scalars_and_section_presence(@TempDir Path tmp) throws Exception {
        Path toml = tmp.resolve("jk.toml");
        Files.writeString(toml, """
                # comment
                name     = "widget"
                jdk      = "corretto-25"   # trailing comment
                java     = 25

                [native]
                always = true

                [dependencies]
                jdk = "not-the-project-one"
                """);
        TomlFile file = TomlFile.read(toml);
        assertThat(file.get("jdk")).isEqualTo("corretto-25");
        assertThat(file.getInt("java", 0)).isEqualTo(25);
        assertThat(file.get("native.graal")).isNull();
        assertThat(file.hasTable("native")).isTrue();
        assertThat(file.hasTable("spring-boot")).isFalse();
    }

    @Test
    void an_inline_table_reads_as_its_dotted_keys(@TempDir Path tmp) throws Exception {
        Path toml = tmp.resolve("jk.toml");
        Files.writeString(toml, """
                name = "widget"
                jdk  = { vendor = "corretto", version = ">=21.0.4", required = true }  # binding
                java = 21
                """);
        TomlFile file = TomlFile.read(toml);
        assertThat(file.get("jdk.vendor")).isEqualTo("corretto");
        assertThat(file.get("jdk.version")).isEqualTo(">=21.0.4");
        assertThat(file.get("jdk.required")).isEqualTo("true");
        assertThat(file.getInt("java", 0)).isEqualTo(21);
    }

    @Test
    void a_key_of_an_array_of_tables_is_no_key_of_the_file(@TempDir Path tmp) throws Exception {
        Path lock = tmp.resolve("jk-lock.toml");
        Files.writeString(lock, """
                version = 1

                [jdk]
                vendor = "temurin"
                version = "25.0.1"

                [[artifact]]
                name = "a:b"
                vendor = "decoy"
                """);
        TomlFile file = TomlFile.read(lock);
        assertThat(file.get("jdk.vendor")).isEqualTo("temurin");
        assertThat(file.get("jdk.version")).isEqualTo("25.0.1");
    }

    @Test
    void a_head_ends_at_the_first_array_of_tables(@TempDir Path tmp) throws Exception {
        Path lock = tmp.resolve("jk-lock.toml");
        Files.writeString(lock, """
                version = 1

                [jdk]
                vendor = "temurin"
                version = "25.0.1"

                [[artifact]]
                name = "a:b"
                vendor = "decoy"
                """);
        TomlFile file = TomlFile.head(lock);
        assertThat(file.get("jdk.vendor")).isEqualTo("temurin");
        assertThat(file.get("graal.vendor")).isNull();
        assertThat(file.hasKey("artifact")).isFalse();
        assertThat(file.get("artifact.vendor")).isNull();
    }

    @Test
    void section_after_an_array_of_tables_still_reads(@TempDir Path tmp) throws Exception {
        Path toml = tmp.resolve("jk.toml");
        Files.writeString(toml, """
                [[train.profile]]
                name = "hot"
                modules = "decoy"

                [workspace]
                members = ["app", "lib"]
                """);
        TomlFile file = TomlFile.read(toml);
        assertThat(file.strings("workspace.members")).containsExactly("app", "lib");
        assertThat(file.get("train.profile.name")).isNull();
        assertThat(file.hasTable("workspace")).isTrue();
    }

    @Test
    void missing_file_reads_as_absent(@TempDir Path tmp) {
        TomlFile file = TomlFile.read(tmp.resolve("nope.toml"));
        assertThat(file.get("jdk")).isNull();
        assertThat(file.getInt("jdk", 7)).isEqualTo(7);
    }

    @Test
    void array_lines_read_literal_strings_and_skip_trailing_comments(@TempDir Path tmp) throws Exception {
        Path toml = tmp.resolve("jk.toml");
        Files.writeString(toml, """
                modules = ['a#b', "c\\"d"]  # was ["old"]
                multi = [
                  "x",  # not "y"
                  'z',
                ]

                [native]
                graal = "yes"
                """);
        TomlFile file = TomlFile.read(toml);
        assertThat(file.strings("modules")).containsExactly("a#b", "c\"d");
        assertThat(file.strings("multi")).containsExactly("x", "z");
        assertThat(file.get("native.graal")).isEqualTo("yes");
    }

    @Test
    void lines_inside_a_multiline_string_are_text_not_keys_or_headers(@TempDir Path tmp) throws Exception {
        Path toml = tmp.resolve("jk.toml");
        Files.writeString(toml, """
                description = \"""
                name = "decoy"
                [native]
                \"""
                name = "widget"
                notes = '''
                java = 8
                '''
                java = 25
                banner = \"""one line\"""
                """);
        TomlFile file = TomlFile.read(toml);
        assertThat(file.get("name")).isEqualTo("widget");
        assertThat(file.getInt("java", 0)).isEqualTo(25);
        assertThat(file.get("banner")).isEqualTo("one line");
        assertThat(file.hasTable("native")).isFalse();
    }

    @Test
    void an_inline_table_ends_at_its_own_closing_brace(@TempDir Path tmp) throws Exception {
        Path toml = tmp.resolve("jk.toml");
        Files.writeString(toml, """
                jdk = { vendor = "corretto", version = "25" }  # pinned {for now}
                """);
        TomlFile file = TomlFile.read(toml);
        assertThat(file.get("jdk.vendor")).isEqualTo("corretto");
        assertThat(file.get("jdk.version")).isEqualTo("25");
    }

    @Test
    void quoted_keys_and_headers_read_as_their_bare_spelling(@TempDir Path tmp) throws Exception {
        Path toml = tmp.resolve("jk.toml");
        Files.writeString(toml, """
                "name" = "widget"
                "a.b" = "dotted inside quotes"
                jdk = { 'vendor' = "temurin" }

                [ "native" ]
                'graal' = "yes"

                [cache."remote"]
                url = "https://cache.example"
                """);
        TomlFile file = TomlFile.read(toml);
        assertThat(file.get("name")).isEqualTo("widget");
        assertThat(file.get("a.b")).isNull();
        assertThat(file.get("jdk.vendor")).isEqualTo("temurin");
        assertThat(file.get("native.graal")).isEqualTo("yes");
        assertThat(file.get("cache.remote.url")).isEqualTo("https://cache.example");
        assertThat(file.hasTable("native")).isTrue();
    }

    @Test
    void a_nested_array_has_no_strings_and_opens_no_table(@TempDir Path tmp) throws Exception {
        Path toml = tmp.resolve("jk.toml");
        Files.writeString(toml, """
                matrix = [
                  ["a", "b"],
                  ["c"],
                ]
                pairs = [["x"]]
                name = "widget"
                """);
        TomlFile file = TomlFile.read(toml);
        assertThat(file.strings("matrix")).isEmpty();
        assertThat(file.strings("pairs")).isEmpty();
        assertThat(file.get("name")).isEqualTo("widget");
        assertThat(file.hasTable("\"c\"")).isFalse();
    }

    @Test
    void an_unwanted_multiline_array_is_skipped_whole(@TempDir Path tmp) throws Exception {
        Path toml = tmp.resolve("jk.toml");
        Files.writeString(toml, """
                matrix = [
                  ["name"],
                ]
                name = "widget"
                """);
        assertThat(TomlFile.read(toml).get("name")).isEqualTo("widget");
    }

    @Test
    void a_nested_inline_table_reads_as_its_dotted_keys(@TempDir Path tmp) throws Exception {
        Path toml = tmp.resolve("jk.toml");
        Files.writeString(toml, """
                java = { note = "} ]", layout = "traditional", jdk = { vendor = "graalvm" }, args = ["a", "}"] } # { }
                """);
        TomlFile file = TomlFile.read(toml);
        assertThat(file.get("java.layout")).isEqualTo("traditional");
        assertThat(file.get("java.jdk.vendor")).isEqualTo("graalvm");
        assertThat(file.strings("java.args")).containsExactly("a", "}");
        assertThat(file.get("java.jdk")).isNull();
        assertThat(file.hasTable("java.jdk")).isTrue();
    }

    @Test
    void a_malformed_file_keeps_the_keys_before_the_fault(@TempDir Path tmp) throws Exception {
        Path toml = tmp.resolve("config.toml");
        Files.writeString(toml, "[engine]\njobs = 4\n\n[cache\ndir = 1\n");
        assertThat(TomlFile.read(toml).get("engine.jobs")).isEqualTo("4");
    }

    /** A project's lock holds texts of their own: a line of one that opens an array ends the head early. */
    @Test
    void a_head_cut_inside_a_string_keeps_the_scalars_above_it(@TempDir Path tmp) throws Exception {
        Path lock = tmp.resolve("jk-lock.toml");
        Files.writeString(
                lock,
                "form = 2\nproject-id = \"abc\"\n\n[pack.java.members]\n"
                        + "app = '''\nversion = 1\n[[artifact]]\nname = \"a:b\"\n'''\n");
        assertThat(TomlFile.head(lock).get("project-id")).isEqualTo("abc");
    }
}
