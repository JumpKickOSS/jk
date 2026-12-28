// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.protocol;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.plugin.PluginConfig;
import cc.jumpkick.plugin.ProjectFacts;
import cc.jumpkick.plugin.RuntimeEntry;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The unified spec writer and reader round-trip every line type without loss. */
class PluginSpecTest {

    @Test
    void round_trips_the_spec_vocabulary(@TempDir Path dir) throws Exception {
        SpecWriter w = new SpecWriter()
                .op(PluginProtocol.OP_COMPILE, "compile-java", "jk-java-compiler")
                .configString("moduleName", "widget")
                .configBool("incremental", true)
                .configInt("release", 25)
                .configList("flags", List.of("-parameters", "-g"))
                .project(new ProjectFacts(
                        "com.example",
                        "widget",
                        "1.2.3",
                        25,
                        "com.example.Main",
                        true,
                        false,
                        Map.of("Built-By", "jk")))
                .layout(Map.of("classesDir", dir.resolve("classes"), "moduleDir", dir))
                .javaHome(dir.resolve("jdk"))
                .artifact(dir.resolve("widget.jar"))
                .cp(dir.resolve("dep.jar"), PluginProtocol.ROLE_COMPILE)
                .cp(dir.resolve("proc.jar"), PluginProtocol.ROLE_PROCESSOR)
                .cp(dir.resolve("friend.jar"), PluginProtocol.ROLE_FRIEND)
                .cp(dir.resolve("scala3-compiler.jar"), PluginProtocol.ROLE_COMPILER)
                .cpAnalysis(dir.resolve("dep.jar"), dir.resolve("dep-state").resolve("zinc"))
                .entry("dep-1.0.jar", dir.resolve("dep.jar"), false, null)
                .entry("snap-2.0.jar", dir.resolve("snap.jar"), true, null)
                .source(dir.resolve("Main.java"))
                .arg("-Xlint:all")
                .compilerPlugin("org.jetbrains.kotlin.allopen", dir.resolve("allopen.jar"), List.of("annotation=X"))
                .stepOutput("android-res", dir.resolve("res"))
                .extra("protoc", dir.resolve("protoc"))
                .secret("gpgPassphrase", "hunter2")
                .commandArgs(List.of("--fast"))
                .offline(false);

        Path spec = dir.resolve("worker.spec");
        Files.write(spec, w.lines(), StandardCharsets.UTF_8);
        PluginSpec s = PluginSpec.read(spec);

        assertThat(s.op()).isEqualTo(PluginProtocol.OP_COMPILE);
        assertThat(s.name()).contains("compile-java");
        assertThat(s.pluginId()).isEqualTo("jk-java-compiler");

        PluginConfig c = s.config();
        assertThat(c.string("moduleName")).isEqualTo("widget");
        assertThat(c.bool("incremental", false)).isTrue();
        assertThat(c.intValue("release", 0)).isEqualTo(25);
        assertThat(c.stringList("flags")).containsExactly("-parameters", "-g");

        ProjectFacts p = s.project();
        assertThat(p.group()).isEqualTo("com.example");
        assertThat(p.name()).isEqualTo("widget");
        assertThat(p.version()).isEqualTo("1.2.3");
        assertThat(p.javaRelease()).isEqualTo(25);
        assertThat(p.mainClass()).isEqualTo("com.example.Main");
        assertThat(p.nativeDeclared()).isTrue();
        assertThat(p.manifest()).containsEntry("Built-By", "jk");

        assertThat(s.classesDir()).isEqualTo(dir.resolve("classes").toAbsolutePath());
        assertThat(s.moduleDir()).isEqualTo(dir.toAbsolutePath());
        assertThat(s.javaHome()).isEqualTo(dir.resolve("jdk").toAbsolutePath());
        assertThat(s.artifactPath()).isEqualTo(dir.resolve("widget.jar").toAbsolutePath());

        assertThat(s.compileClasspath()).containsExactly(dir.resolve("dep.jar").toAbsolutePath());
        assertThat(s.processorClasspath())
                .containsExactly(dir.resolve("proc.jar").toAbsolutePath());
        assertThat(s.friendPaths()).containsExactly(dir.resolve("friend.jar").toAbsolutePath());
        assertThat(s.compilerClasspath())
                .containsExactly(dir.resolve("scala3-compiler.jar").toAbsolutePath());
        assertThat(s.classpathAnalyses())
                .containsExactly(Map.entry(
                        dir.resolve("dep.jar").toAbsolutePath(),
                        dir.resolve("dep-state").resolve("zinc").toAbsolutePath()));

        assertThat(s.entries()).extracting(RuntimeEntry::fileName).containsExactly("dep-1.0.jar", "snap-2.0.jar");
        assertThat(s.entries()).extracting(RuntimeEntry::snapshot).containsExactly(false, true);

        assertThat(s.sources()).containsExactly(dir.resolve("Main.java").toAbsolutePath());
        assertThat(s.args()).containsExactly("-Xlint:all");
        assertThat(s.compilerPlugins()).singleElement().satisfies(cp -> {
            assertThat(cp.id()).isEqualTo("org.jetbrains.kotlin.allopen");
            assertThat(cp.options()).containsExactly("annotation=X");
        });
        assertThat(s.stepOutput("android-res")).contains(dir.resolve("res").toAbsolutePath());
        assertThat(s.extra("protoc")).contains(dir.resolve("protoc").toAbsolutePath());
        assertThat(s.secret("gpgPassphrase")).contains("hunter2");
        assertThat(s.commandArgs()).containsExactly("--fast");
        assertThat(s.offline()).isFalse();
    }

    /** A null string config is unset, not a null literal the reader trips over. */
    @Test
    void a_null_string_config_is_unset(@TempDir Path dir) throws Exception {
        Path spec = dir.resolve("null.spec");
        Files.write(
                spec,
                new SpecWriter()
                        .op(PluginProtocol.OP_PACKAGE, null, "jk-quarkus")
                        .configString("present", "yes")
                        .configString("absent", null)
                        .lines(),
                StandardCharsets.UTF_8);
        PluginSpec parsed = PluginSpec.read(spec);
        assertThat(parsed.config().stringOpt("present")).contains("yes");
        assertThat(parsed.config().stringOpt("absent")).isEmpty();
    }

    /**
     * A table's entries and a string-map value reach a worker as the nested maps the engine
     * validated, the same as through the build-plugin harness: each leaf line of an entry lands
     * under its entry, not on the table's key.
     */
    @Test
    void nested_entries_and_maps_read_as_the_engine_wrote_them(@TempDir Path dir) throws Exception {
        Map<String, Object> api = new LinkedHashMap<>();
        api.put("tool", "org.acme:gen:1.0");
        api.put("depth", 3L);
        Map<String, Map<String, Object>> entries = new LinkedHashMap<>();
        entries.put("api", api);
        entries.put("plain", Map.of());
        Map<String, Object> values = new LinkedHashMap<>();
        values.put("options", Map.of("k", "v"));
        values.put(PluginConfig.ENTRIES, entries);
        Path spec = dir.resolve("nested.spec");
        Files.write(
                spec,
                new SpecWriter()
                        .op(PluginProtocol.OP_PACKAGE, null, "gen")
                        .configValues(values)
                        .lines(),
                StandardCharsets.UTF_8);

        PluginConfig read = PluginSpec.read(spec).config();
        assertThat(read.stringMap("options")).containsExactly(Map.entry("k", "v"));
        assertThat(read.entries().keySet()).containsExactly("api", "plain");
        assertThat(read.entries().get("api"))
                .containsEntry("tool", "org.acme:gen:1.0")
                .containsEntry("depth", 3L);
        assertThat(read.entries().get("plain")).isEmpty();
    }

    /**
     * The one line whose absence is not "unset". Every other field defaults to empty or zero, but a
     * spec that never states a network policy has to read as the restrictive answer: the failure
     * mode of a fork path that forgot to stamp it must be a refusal a developer sees, not a request
     * a user was told would not happen.
     */
    @Test
    void a_spec_with_no_policy_line_reads_as_offline(@TempDir Path dir) throws Exception {
        Path spec = dir.resolve("bare.spec");
        Files.write(
                spec,
                new SpecWriter()
                        .op(PluginProtocol.OP_PACKAGE, null, "jk-quarkus")
                        .lines(),
                StandardCharsets.UTF_8);
        PluginSpec parsed = PluginSpec.read(spec);
        assertThat(parsed.name()).isEmpty();
        assertThat(parsed.classesDir()).isNull();
        assertThat(parsed.javaHome()).isNull();
        assertThat(parsed.artifactPath()).isNull();
        assertThat(parsed.offline()).isTrue();
    }

    @Test
    void container_only_runtime_entry_keeps_its_nullable_jar(@TempDir Path dir) throws Exception {
        Path spec = dir.resolve("container.spec");
        Files.write(
                spec,
                new SpecWriter()
                        .op(PluginProtocol.OP_PACKAGE, null, "jk-android")
                        .entry("android.aar", null, false, dir.resolve("android-aar"))
                        .lines(),
                StandardCharsets.UTF_8);

        RuntimeEntry entry = PluginSpec.read(spec).entries().get(0);
        assertThat(entry.jar()).isNull();
        assertThat(entry.container()).isEqualTo(dir.resolve("android-aar").toAbsolutePath());
    }

    @Test
    void an_entry_says_whether_it_is_provided_and_whether_it_is_a_workspace_members(@TempDir Path dir)
            throws Exception {
        Path jar = dir.resolve("lib.jar").toAbsolutePath();
        List<RuntimeEntry> entries = List.of(
                new RuntimeEntry("lib-1.jar", jar, false, null, "g", "lib", "1", false, true),
                new RuntimeEntry("both-1.jar", jar, false, null, "g", "both", "1", true, true),
                new RuntimeEntry("dep-1.jar", jar, false, null, "g", "dep", "1"));
        SpecWriter w = new SpecWriter().op(PluginProtocol.OP_PACKAGE, null, "jk-quarkus");
        entries.forEach(w::entry);
        Path spec = Files.write(dir.resolve("members.spec"), w.lines(), StandardCharsets.UTF_8);

        assertThat(PluginSpec.read(spec).entries()).isEqualTo(entries);
    }

    @Test
    void reply_writer_omits_absent_optional_fields() {
        assertThat(PluginReply.diagnostic("warning", null, 0, 0, "message"))
                .doesNotContain("\"file\"", "\"line\"", "\"col\"");
        assertThat(PluginReply.file("Main.java", "unchanged", null)).doesNotContain("\"msg\"");
    }

    @Test
    void an_arg_with_spaces_is_one_arg_on_both_sides(@TempDir Path dir) throws Exception {
        // javac's plugin syntax is one argument carrying the name and its options; a spec that
        // split it on whitespace would hand javac a plugin with no options and stray files.
        String plugin = "-Xplugin:ErrorProne -Xep:NullAway:ERROR -XepOpt:NullAway:AnnotatedPackages=com.example";
        Path spec = dir.resolve("worker.spec");
        Files.write(
                spec,
                new SpecWriter()
                        .op(PluginProtocol.OP_COMPILE, null, "jk-java-compiler")
                        .arg(plugin)
                        .arg("--should-stop=ifError=FLOW")
                        .lines(),
                StandardCharsets.UTF_8);

        assertThat(PluginSpec.read(spec).args()).containsExactly(plugin, "--should-stop=ifError=FLOW");
    }
}
