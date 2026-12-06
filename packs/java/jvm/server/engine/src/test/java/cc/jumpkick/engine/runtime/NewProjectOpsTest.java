// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.ManifestOverlay;
import cc.jumpkick.config.ManifestTranslation;
import cc.jumpkick.config.WorkspaceLoader;
import cc.jumpkick.giter8.Giter8TemplateIndex;
import cc.jumpkick.giter8.ShippedTemplates;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.jdk.InstalledJdk;
import cc.jumpkick.jdk.JdkInventory;
import cc.jumpkick.model.ImageTable;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.runtime.workspace.ImageBaseJava;
import cc.jumpkick.templates.OfficialTemplatesFreshen;
import cc.jumpkick.testing.RepoRoot;
import cc.jumpkick.testing.Symlinks;
import cc.jumpkick.testing.SysProps;
import cc.jumpkick.util.FileLocks;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.ExtendWith;
import org.junit.jupiter.api.io.TempDir;

class NewProjectOpsTest {

    @Test
    void no_template_is_the_app_template(@TempDir Path temp) throws Exception {
        // temp is under java.io.tmpdir → allowed parent
        var result = NewProjectOps.create(
                new NewProjectOps.Request("widget", temp.toString(), "com.acme", "java", "simple", null));
        Path root = result.path();
        assertThat(root).isEqualTo(temp.resolve("widget"));
        assertThat(root.resolve("jk.toml")).exists();
        assertThat(root.resolve("AGENTS.md")).exists();
        assertThat(Files.readString(root.resolve("AGENTS.md"))).contains("jk skill");
        String toml = Files.readString(root.resolve("jk.toml"));
        assertThat(toml).contains("name = \"widget\"").contains("group = \"com.acme\"");
        assertThat(toml).contains("main = \"com.acme.Main\"");
        assertThat(root.resolve("src/com/acme/Main.java")).isRegularFile();
    }

    @Test
    void rejects_existing_project(@TempDir Path temp) throws Exception {
        NewProjectOps.create(new NewProjectOps.Request("dup", temp.toString(), "com.example", "java", "simple", null));
        assertThatThrownBy(() -> NewProjectOps.create(
                        new NewProjectOps.Request("dup", temp.toString(), "com.example", "java", "simple", null)))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("already exists");
    }

    @Test
    void rejects_bad_name(@TempDir Path temp) {
        assertThatThrownBy(() -> NewProjectOps.create(
                        new NewProjectOps.Request("../evil", temp.toString(), "com.example", "java", "simple", null)))
                .isInstanceOf(IllegalArgumentException.class);
    }

    @Test
    void a_name_is_lowercase_letters_digits_and_dashes(@TempDir Path temp) {
        for (String bad : new String[] {"Widget", "my.app", "my_app", "1app"}) {
            assertThatThrownBy(() -> NewProjectOps.create(
                            new NewProjectOps.Request(bad, temp.toString(), "com.example", "java", null, null)))
                    .isInstanceOf(IllegalArgumentException.class)
                    .hasMessageContaining("invalid name '" + bad + "'");
        }
    }

    @Test
    void rejects_unknown_layout(@TempDir Path temp) {
        assertThatThrownBy(() -> NewProjectOps.create(
                        new NewProjectOps.Request("widget", temp.toString(), "com.example", "java", "mill", null)))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("layout must be");
    }

    @Test
    void auto_layout_scaffolds_traditional_tree(@TempDir Path temp) throws Exception {
        var result = NewProjectOps.create(
                new NewProjectOps.Request("widget", temp.toString(), "com.acme", "java", "auto", null));
        Path root = result.path();
        assertThat(root.resolve("src/main/java")).isDirectory();
        assertThat(Files.readString(root.resolve("jk.toml"))).doesNotContain("layout");
    }

    @Test
    void target_dir_scaffolds_into_the_requested_directory(@TempDir Path temp) throws Exception {
        // targetDir wins over parentDir/name for the write location.
        Path custom = temp.resolve("elsewhere/custom-home");
        var created = NewProjectOps.create(new NewProjectOps.Request(
                "x",
                temp.toString(),
                "com.example",
                "java",
                "simple",
                null,
                true,
                Map.of(),
                true,
                custom.toString(),
                null));
        assertThat(created.path()).isEqualTo(custom.toAbsolutePath().normalize());
        assertThat(custom.resolve("jk.toml")).exists();
        assertThat(temp.resolve("x")).doesNotExist();
    }

    @Test
    void target_dir_outside_the_allowlist_is_refused_without_relax(@TempDir Path temp) {
        assertThatThrownBy(() -> NewProjectOps.create(new NewProjectOps.Request(
                        "x",
                        temp.toString(),
                        "com.example",
                        "java",
                        "simple",
                        null,
                        true,
                        Map.of(),
                        false,
                        "/etc/pwned",
                        null)))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("HOME");
    }

    @Test
    void rejects_path_outside_home_and_tmp() {
        assertThatThrownBy(() -> NewProjectOps.create(
                        new NewProjectOps.Request("x", "/etc", "com.example", "java", "simple", null)))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("HOME");
    }

    @Test
    void symlinked_parent_pointing_outside_the_allowlist_is_refused(@TempDir Path temp) throws Exception {
        // Java.io.tmpdir is world-writable, so another local user can plant a link there;
        // a lexical check would accept it and the scaffolder would write through it. The target
        // must be genuinely outside both roots — @TempDir usually lives under /tmp, so it is not.
        Path outside = Path.of("/etc");
        Path home = Path.of(System.getProperty("user.home")).toAbsolutePath().normalize();
        Path tmpDir = Path.of(System.getProperty("java.io.tmpdir"));
        org.junit.jupiter.api.Assumptions.assumeTrue(
                Files.isDirectory(outside)
                        && !outside.startsWith(home)
                        && !outside.startsWith(tmpDir.toAbsolutePath().normalize()),
                "needs a directory outside $HOME and the temp dir");
        Path link = tmpDir.resolve("jk-test-escape-" + ProcessHandle.current().pid());
        Symlinks.create(link, outside);
        try {
            assertThatThrownBy(() -> NewProjectOps.assertAllowedParent(link))
                    .isInstanceOf(IllegalArgumentException.class)
                    .hasMessageContaining("must be under");
        } finally {
            Files.deleteIfExists(link);
        }
    }

    @Test
    void a_directory_under_the_engine_process_home_is_allowed() {
        // A private home: the process's HOME names it while user.home keeps the account's, as a
        // sandboxed test JVM or a pack host given a home of its own runs. Its @TempDirs live there.
        String home = Os.isWindows() ? System.getenv("USERPROFILE") : System.getenv("HOME");
        assumeTrue(home != null && Path.of(home).isAbsolute(), "needs an absolute home variable");
        NewProjectOps.assertAllowedParent(Path.of(home, ".jk-test-tmp", "not-made-yet")); // must not throw
    }

    @Test
    void a_real_directory_under_tmp_is_still_allowed(@TempDir Path temp) throws Exception {
        Path real = Files.createDirectories(Path.of(
                System.getProperty("java.io.tmpdir"),
                "jk-test-ok-" + ProcessHandle.current().pid()));
        try {
            NewProjectOps.assertAllowedParent(real); // must not throw
        } finally {
            Files.deleteIfExists(real);
        }
    }

    @Test
    void template_apply_seeds_agents_md_when_missing(@TempDir Path temp) throws Exception {
        Path g8 = temp.resolve("seed-agents.g8");
        Files.createDirectories(g8.resolve("src/main/g8"));
        Files.writeString(g8.resolve("default.properties"), "name=demo\n");
        Files.writeString(g8.resolve("src/main/g8/jk.toml"), "name = \"$name$\"\n");
        Path parent = temp.resolve("apps");
        Files.createDirectories(parent);
        var result = NewProjectOps.create(new NewProjectOps.Request(
                "widget",
                parent.toString(),
                "com.acme",
                "java",
                "traditional",
                g8.toAbsolutePath().toString()));
        assertThat(result.path().resolve("jk.toml")).exists();
        assertThat(result.path().resolve("AGENTS.md")).exists();
        assertThat(Files.readString(result.path().resolve("AGENTS.md"))).contains("jk skill");
    }

    @Test
    void failed_template_apply_cleans_the_target_so_retry_works(@TempDir Path temp) throws Exception {
        Path g8 = temp.resolve("no-jktoml.g8");
        Files.createDirectories(g8.resolve("src/main/g8"));
        Files.writeString(g8.resolve("default.properties"), "name=demo\n");
        Files.writeString(g8.resolve("src/main/g8/README.md"), "# $name$\n");
        Path parent = temp.resolve("apps");
        Files.createDirectories(parent);
        var request = new NewProjectOps.Request(
                "widget",
                parent.toString(),
                "com.acme",
                "java",
                "traditional",
                g8.toAbsolutePath().toString());

        assertThatThrownBy(() -> NewProjectOps.create(request)).hasMessageContaining("did not produce jk.toml");
        assertThat(parent.resolve("widget"))
                .as("failed scaffold must not leave a half-written target")
                .doesNotExist();

        // Fixing the template makes the same request succeed — no manual rm -rf in between.
        Files.writeString(g8.resolve("src/main/g8/jk.toml"), "name = \"$name$\"\n");
        assertThat(NewProjectOps.create(request).path().resolve("jk.toml")).exists();
    }

    @Test
    void layout_simple_reaches_path_templates(@TempDir Path temp) throws Exception {
        // Path refs have no indexed metadata (spec empty) — the flag must still set simple=yes.
        Path g8 = temp.resolve("dual.g8");
        String src = "src/main/g8/src/$if(simple.truthy)$.$else$main$endif$/$if(simple.truthy)$.$else$java$endif$";
        Files.createDirectories(g8.resolve(src));
        Files.writeString(g8.resolve("default.properties"), "name=demo\n");
        Files.writeString(g8.resolve("src/main/g8/jk.toml"), "name = \"$name$\"\n");
        Files.writeString(g8.resolve(src + "/Main.java"), "class Main {}\n");
        Path parent = temp.resolve("apps");
        Files.createDirectories(parent);

        var result = NewProjectOps.create(new NewProjectOps.Request(
                "widget",
                parent.toString(),
                "com.acme",
                "java",
                "simple",
                g8.toAbsolutePath().toString()));

        assertThat(result.path().resolve("src/Main.java")).exists();
        assertThat(result.path().resolve("src/main/java")).doesNotExist();
    }

    /**
     * Every {@code jk new} refreshes the catalog clone before it scaffolds, so a template in the
     * clone is read only between refreshes: a scaffold waits out one in flight instead of rendering
     * a tree the refresh is rewriting.
     */
    @Test
    @ExtendWith(SysProps.class)
    void a_template_in_a_catalog_clone_is_read_only_between_refreshes(@TempDir Path temp) throws Exception {
        System.setProperty("jk.env.JK_STORE_DIR", temp.resolve("store").toString());
        String key = "example.com_acme_templates";
        Path g8 = JkDirs.templates().resolve(key).resolve("java/app.g8");
        String src = "src/main/g8/src/main/java";
        Files.createDirectories(g8.resolve(src));
        Files.writeString(g8.resolve("default.properties"), "name=demo\n");
        Files.writeString(g8.resolve("src/main/g8/jk.toml"), "name = \"$name$\"\n");
        Files.writeString(g8.resolve(src + "/Main.java"), "class Main {}\n");
        Path parent = Files.createDirectories(temp.resolve("apps"));
        var request = new NewProjectOps.Request(
                "widget",
                parent.toString(),
                "com.acme",
                "java",
                null,
                g8.toAbsolutePath().toString());
        Path lock = OfficialTemplatesFreshen.lockFile(JkDirs.templates(), key);
        CountDownLatch held = new CountDownLatch(1);
        CountDownLatch release = new CountDownLatch(1);
        ExecutorService pool = Executors.newFixedThreadPool(2);
        try {
            Future<?> refresh = pool.submit(() -> {
                FileLocks.withLock(lock, () -> {
                    held.countDown();
                    try {
                        release.await();
                    } catch (InterruptedException e) {
                        Thread.currentThread().interrupt();
                    }
                });
                return null;
            });
            assertThat(held.await(30, TimeUnit.SECONDS))
                    .as("the refresh holds the clone")
                    .isTrue();
            Future<NewProjectOps.Result> created = pool.submit(() -> NewProjectOps.create(request));
            assertThatThrownBy(() -> created.get(300, TimeUnit.MILLISECONDS))
                    .as("the scaffold waits for the refresh")
                    .isInstanceOf(TimeoutException.class);
            release.countDown();
            refresh.get(30, TimeUnit.SECONDS);
            assertThat(created.get(30, TimeUnit.SECONDS).path().resolve("src/main/java/Main.java"))
                    .isRegularFile();
        } finally {
            pool.shutdownNow();
        }
    }

    @Test
    void layout_simple_refused_when_template_metadata_omits_it(@TempDir Path temp) throws Exception {
        Path templates = temp.resolve("templates");
        Path g8 = templates.resolve("java").resolve("acme-trad-only.g8");
        Files.createDirectories(g8.resolve("src/main/g8"));
        Files.writeString(g8.resolve(".jk-template.toml"), """
                language = "java"
                name = "acme-trad-only"
                description = "demo"
                layouts = ["traditional"]
                """);
        Files.writeString(g8.resolve("default.properties"), "name=demo\n");
        Files.writeString(g8.resolve("src/main/g8/jk.toml"), "name = \"$name$\"\n");
        Path parent = temp.resolve("apps");
        Files.createDirectories(parent);

        assertThatThrownBy(() -> NewProjectOps.create(new NewProjectOps.Request(
                        "widget", parent.toString(), "com.acme", "java", "simple", "acme-trad-only")))
                .hasMessageContaining("does not support --layout simple")
                .hasMessageContaining("traditional");
        assertThat(parent.resolve("widget")).doesNotExist();
    }

    /**
     * The miss names where a user template goes with its placeholders as text: on Windows they are
     * not legal path characters, and a hint built as a Path threw "Illegal char <<> at index 0:
     * <lang>" instead of saying the template was not found.
     */
    @Test
    void a_catalog_miss_says_where_a_template_would_go_on_every_os() {
        String windows = NewProjectOps.notFound(
                "java/quarkus/hello", false, "C:\\Users\\me\\.jk\\store\\templates", "https://example.test/t");
        assertThat(windows)
                .startsWith("template not found: java/quarkus/hello")
                .contains("C:\\Users\\me\\.jk\\store\\templates\\<lang>\\<framework>\\java/quarkus/hello.g8");
        String posix = NewProjectOps.notFound("quarkus/hello", true, "/home/me/.jk/store/templates", "u");
        assertThat(posix).contains("/home/me/.jk/store/templates/<lang>/<framework>/hello.g8");
    }

    @Test
    void resolve_template_finds_dogfood_short_name(@TempDir Path temp) throws Exception {
        // Unique short name so the official cache cannot steal the hit.
        Path templates = temp.resolve("templates");
        Path g8 = templates.resolve("java").resolve("acme-demo.g8");
        Files.createDirectories(g8.resolve("src/main/g8"));
        Files.writeString(g8.resolve(".jk-template.toml"), """
                language = "java"
                name = "acme-demo"
                description = "demo"
                layouts = ["traditional"]
                """);
        Files.writeString(g8.resolve("default.properties"), "name=demo\n");
        Files.writeString(g8.resolve("src/main/g8/jk.toml"), "name=demo\n");
        Path parent = temp.resolve("apps");
        Files.createDirectories(parent);
        Path resolved = NewProjectOps.resolveTemplate("acme-demo", parent);
        assertThat(resolved).isEqualTo(g8.toAbsolutePath().normalize());
    }

    @Test
    void a_relative_template_path_resolves_against_the_request_s_cwd_for_the_form_and_the_scaffold(@TempDir Path temp)
            throws Exception {
        Path work = Files.createDirectories(temp.resolve("work"));
        javaTemplate(work.resolve("mine.g8"));
        Path parent = Files.createDirectories(temp.resolve("apps"));

        NewProjectOps.TemplateForm form = NewProjectOps.templateForm("./mine.g8", null, work);
        assertThat(form.id()).isEqualTo(work.resolve("mine.g8").toString());

        Path root = NewProjectOps.create(request(parent, "widget", "mine.g8", true, Map.of(), work.toString()))
                .path();
        assertThat(root.resolve("jk.toml")).content().contains("name = \"widget\"");

        // The project's parent is not the base: there the same ref names nothing.
        assertThatThrownBy(() -> NewProjectOps.create(request(parent, "other", "./mine.g8", true, Map.of(), null)))
                .hasMessageContaining("unknown template ref: ./mine.g8");
        // Without a cwd the base is parentDir.
        javaTemplate(parent.resolve("theirs.g8"));
        assertThat(NewProjectOps.create(request(parent, "third", "theirs.g8", true, Map.of(), null))
                        .path()
                        .resolve("jk.toml"))
                .exists();
    }

    @Test
    void a_template_directory_under_cwd_wins_over_the_catalogue_name_it_shares(@TempDir Path temp) throws Exception {
        Path work = Files.createDirectories(temp.resolve("work"));
        javaTemplate(work.resolve("app"));
        Files.createDirectories(work.resolve("library/src"));

        assertThat(NewProjectOps.templateForm("app", null, work).id())
                .isEqualTo(work.resolve("app").toString());
        // A directory without a template in it leaves the name to the catalogue.
        assertThat(NewProjectOps.templateForm("library", null, work).id()).isEqualTo("java/library");
    }

    @Test
    void a_directory_counts_as_a_template_when_it_holds_a_descriptor_properties_or_a_giter8_tree(@TempDir Path cwd)
            throws IOException {
        Files.createDirectories(cwd.resolve("g8/src/main/g8"));
        Files.createDirectories(cwd.resolve("described"));
        Files.writeString(cwd.resolve("described/.jk-template.toml"), "name = \"described\"\n");
        Files.createDirectories(cwd.resolve("props"));
        Files.writeString(cwd.resolve("props/default.properties"), "name=props\n");
        Files.createDirectories(cwd.resolve("app/src"));

        assertThat(NewProjectOps.isTemplateRoot(cwd.resolve("described"))).isTrue();
        assertThat(NewProjectOps.localTemplate("./g8", cwd)).contains(cwd.resolve("g8"));
        assertThat(NewProjectOps.localTemplate("described", cwd)).contains(cwd.resolve("described"));
        assertThat(NewProjectOps.localTemplate("props", cwd)).contains(cwd.resolve("props"));
        assertThat(NewProjectOps.localTemplate(cwd.resolve("props").toString(), Path.of("/")))
                .contains(cwd.resolve("props"));
        // Not a template, or not there: the catalogue, a remote or an error decides.
        assertThat(NewProjectOps.localTemplate("app", cwd)).isEmpty();
        assertThat(NewProjectOps.localTemplate("spring-boot/hello", cwd)).isEmpty();
        assertThat(NewProjectOps.localTemplate("https://github.com/acme/t.g8", cwd))
                .isEmpty();
    }

    @Test
    void a_standalone_project_targets_the_default_jdk_s_major_unless_java_is_answered(@TempDir Path temp)
            throws Exception {
        Path g8 = javaTemplate(temp.resolve("leveled.g8"));
        Path parent = Files.createDirectories(temp.resolve("apps"));
        JdkInventory inventory = new JdkInventory(temp.resolve("jdks"), temp.resolve("jk-jdks.toml"));
        inventory.setDefault(new InstalledJdk("temurin-21.0.7", temp.resolve("jdks/temurin-21.0.7")));
        NewProjectJava.inventory(() -> inventory);
        try {
            Path standalone = NewProjectOps.create(request(parent, "solo", g8.toString(), true, Map.of(), null))
                    .path();
            assertThat(standalone.resolve("jk.toml")).content().contains("version = 21");

            Path answered = NewProjectOps.create(
                            request(parent, "pinned", g8.toString(), true, Map.of("java", "17"), null))
                    .path();
            assertThat(answered.resolve("jk.toml")).content().contains("version = 17");

            // A module keeps what its caller sent, else the template's own: no workspace names a level here.
            Path module = NewProjectOps.create(request(parent, "member", g8.toString(), false, Map.of(), null))
                    .path();
            assertThat(module.resolve("jk.toml")).content().contains("version = 25");
            Path sent = NewProjectOps.create(request(parent, "sent", g8.toString(), false, Map.of("java", "17"), null))
                    .path();
            assertThat(sent.resolve("jk.toml")).content().contains("version = 17");
        } finally {
            NewProjectJava.inventory(null);
        }

        NewProjectJava.inventory(() -> new JdkInventory(temp.resolve("none"), temp.resolve("none.toml")));
        try {
            Path plain = NewProjectOps.create(request(parent, "plain", g8.toString(), true, Map.of(), null))
                    .path();
            assertThat(plain.resolve("jk.toml")).content().contains("version = 25");
        } finally {
            NewProjectJava.inventory(null);
        }
    }

    /** A Giter8 template at {@code g8} whose {@code jk.toml} carries its name and Java level (25 by default). */
    private static Path javaTemplate(Path g8) throws IOException {
        Files.createDirectories(g8.resolve("src/main/g8"));
        Files.writeString(g8.resolve("default.properties"), "name=demo\njava=25\n");
        Files.writeString(g8.resolve("src/main/g8/jk.toml"), """
                name = "$name$"

                [java]
                version = $java$
                """);
        return g8;
    }

    private static NewProjectOps.Request request(
            Path parent,
            String name,
            String template,
            boolean standalone,
            Map<String, String> params,
            @Nullable String cwd) {
        return new NewProjectOps.Request(
                name, parent.toString(), "com.acme", null, null, template, standalone, params, false, null, cwd);
    }

    /**
     * The shipped library template rendered as a module of a workspace whose root owns test suites:
     * the member takes the member form (no inherited identity, no suite, format or rules file of its
     * own), keeps what the template adds, and the workspace loads it, where the standalone form was
     * refused at the next build for setting a root suite's tags.
     */
    @Test
    void a_template_rendered_as_a_workspace_module_writes_the_member_form_the_workspace_loads(@TempDir Path temp)
            throws Exception {
        Path library = shipped("java/library");
        Path ws = Files.createDirectories(temp.resolve("ws"));
        Files.writeString(ws.resolve("jk.toml"), """
                name = "ws"
                version = "0.1.0"

                [java]
                group = "com.acme"
                version = 25

                [workspace]
                members = ["api"]

                [test.suites.network]
                tags = ["network"]
                """);

        Path api = NewProjectOps.create(new NewProjectOps.Request(
                        "api",
                        ws.toString(),
                        "com.acme",
                        null,
                        null,
                        library.toString(),
                        false,
                        Map.of(),
                        false,
                        null,
                        ws.toString()))
                .path();

        String manifest = Files.readString(api.resolve("jk.toml"));
        assertThat(manifest)
                .contains("name = \"api\"", "[java.nullness]", "[java.build-info]")
                .doesNotContain("group =", "version =", "[java]", "[test.suites", "[format]", "tags =");
        assertThat(api.resolve("jk-guards.toml")).doesNotExist();
        // As the Java pack reads a workspace: each manifest through ManifestTranslation.
        Map<Path, String> flat = new HashMap<>();
        for (Path toml : List.of(ws.resolve("jk.toml"), api.resolve("jk.toml"))) {
            flat.put(toml, ManifestTranslation.toFlat(Files.readString(toml), true));
        }
        String rootFlat = ManifestTranslation.toFlat(Files.readString(ws.resolve("jk.toml")), true);
        assertThat(ManifestOverlay.reading(
                        flat,
                        () -> WorkspaceLoader.loadModules(
                                ws, JkBuildParser.parseLocal(rootFlat, ws.resolve("jk.toml")))))
                .as("the workspace loads the module it scaffolded")
                .containsKey(api);
    }

    /**
     * {@code jk new} at Java 21, 25 and 27 scaffolds an image whose base runs that level: the
     * templates write no base, so {@code jk image} takes the default, a JRE of the project's own
     * {@code java}: a project at 27 never gets a JRE 25 it cannot start on, nor one at 21 a JRE
     * above its level.
     */
    @Test
    void a_new_project_s_image_base_runs_the_java_it_was_created_at(@TempDir Path temp) throws Exception {
        // The templates the engine ships; the catalogue's cli and the framework templates are their
        // own repositories' to check.
        Map<String, Path> templates = Map.of("java/app", shipped("java/app"), "kotlin/app", shipped("kotlin/app"));
        Path parent = Files.createDirectories(temp.resolve("apps"));
        for (var template : templates.entrySet()) {
            for (int level : new int[] {21, 25, 27}) {
                String name = template.getKey().replace('/', '-') + "-" + level;
                Path project = NewProjectOps.create(request(
                                parent,
                                name,
                                template.getValue().toString(),
                                true,
                                Map.of("java", String.valueOf(level)),
                                null))
                        .path();
                Path toml = project.resolve("jk.toml");
                var build = JkBuildParser.parseLocal(ManifestTranslation.toFlat(Files.readString(toml), false), toml);
                assertThat(build.project().javaRelease()).as(name).isEqualTo(level);
                assertThat(build.image()).as("%s has an [image]", name).isNotEqualTo(ImageTable.EMPTY);
                String base = ImageBaseJava.resolve(
                        build.image().base(), build.project().javaRelease());
                assertThat(ImageBaseJava.javaMajor(base))
                        .as("%s's image base %s", name, base)
                        .hasValue(level);
                assertThat(ImageBaseJava.tooOld(base, level)).as(name).isNull();
            }
        }
    }

    @Test
    void member_manifest_keeps_a_kept_tables_comment_and_drops_a_dropped_ones() {
        String member = MemberScaffold.memberManifest("""
                name = "a"
                version = "1"

                [java]
                group = "x"
                version = 25

                # Formatting.
                [format]
                enforce = true

                # The app.
                [java.application]
                main = "x.Main"

                [java.image]
                base = "docker.io/bellsoft/liberica-runtime-container:jre-25-slim-glibc"
                aot-cache = true

                [test.suites.slow]
                tags = ["slow"]
                """);
        assertThat(member).isEqualTo("""
                name = "a"

                # The app.
                [java.application]
                main = "x.Main"

                [java.image]
                aot-cache = true
                """);
    }

    /**
     * A ref under a framework jk knows names one of its templates, never a GitHub owner: a miss
     * says so and lists that framework's templates rather than cloning {@code github.com/<framework>/<name>}.
     */
    @Test
    void a_missing_template_under_a_known_framework_lists_its_templates_and_clones_nothing(@TempDir Path temp) {
        for (String ref : new String[] {"helidon/no-such-template", "java/helidon/no-such-template"}) {
            assertThatThrownBy(() -> NewProjectOps.resolveTemplate(ref, temp))
                    .isInstanceOf(IllegalArgumentException.class)
                    .hasMessageStartingWith("template not found: " + ref + "; ")
                    .hasMessageNotContaining("git clone");
        }
        assertThat(NewProjectOps.frameworkOf("helidon/quickstart")).isEqualTo("helidon");
        assertThat(NewProjectOps.frameworkOf("java/helidon/quickstart")).isEqualTo("helidon");
        assertThat(NewProjectOps.frameworkOf("java/app")).isNull();
        assertThat(NewProjectOps.frameworkOf("app")).isNull();
    }

    /**
     * A framework's templates ship in its plugin, which a machine holds only once some project
     * declared the plugin's table: a ref under a first-party framework this machine has no plugin
     * for fetches the plugin, as a project declaring its table would, and resolves its template.
     */
    @Test
    void a_template_of_a_first_party_plugin_this_machine_lacks_fetches_the_plugin(@TempDir Path temp) throws Exception {
        // A machine without the plugin's jar: whatever this test JVM was handed is put back after.
        var before = PluginTableRegistry.byIdOrTable("helidon");
        Path beforeArchive = PluginTableRegistry.archive("helidon");
        if (before != null) PluginTableRegistry.restoreBuiltIn(before, null);
        Path root = RepoRoot.find(NewProjectOpsTest.class);
        Path jar = temp.resolve("jk-helidon.jar");
        try (var out = new ZipOutputStream(Files.newOutputStream(jar))) {
            zip(out, "jk-plugin.toml", Files.readAllBytes(root.resolve("plugins/helidon/jk-plugin.toml")));
            // The plugin's template, as its jar carries it: the plugin's sources stayed with the
            // Java-only jk, so the shipped app tree, named as Helidon's quickstart, stands in for it.
            Path tree = shipped("java/app");
            List<Path> files = new ArrayList<>();
            PathUtil.forEachRegularFile(tree, (f, a) -> files.add(f));
            for (Path f : files) {
                String name = tree.relativize(f).toString().replace('\\', '/');
                byte[] bytes = Files.readAllBytes(f);
                if (name.equals(".jk-template.toml")) {
                    bytes = Files.readString(f)
                            .replace("name = \"app\"", "framework = \"helidon\"\nname = \"quickstart\"")
                            .getBytes(StandardCharsets.UTF_8);
                }
                zip(out, "templates/java/helidon/quickstart.g8/" + name, bytes);
            }
        }
        List<String> asked = new ArrayList<>();
        PluginTableRegistry.missingBuiltInFetcher(table -> {
            asked.add(table);
            PluginTableRegistry.installFromJar(jar);
            return null;
        });
        Giter8TemplateIndex.invalidate();
        try {
            NewProjectOps.TemplateForm form = NewProjectOps.templateForm("helidon/quickstart", null, temp);
            assertThat(asked).containsExactly("helidon");
            assertThat(form.id()).isEqualTo("java/helidon/quickstart");
        } finally {
            PluginTableRegistry.missingBuiltInFetcher(null);
            if (before != null) PluginTableRegistry.restoreBuiltIn(before, beforeArchive);
            Giter8TemplateIndex.invalidate();
        }
    }

    /** A template tree the engine jar ships, in the checkout ({@code java/app}, {@code kotlin/library}, …). */
    private static Path shipped(String id) {
        return RepoRoot.dir(NewProjectOpsTest.class, ShippedTemplates.TREE + "/" + id + ".g8");
    }

    private static void zip(ZipOutputStream out, String name, byte[] bytes) throws IOException {
        out.putNextEntry(new ZipEntry(name));
        out.write(bytes);
        out.closeEntry();
    }

    @Test
    void a_template_default_of_simple_renders_the_simple_tree(@TempDir Path temp) throws Exception {
        assertThat(scaffoldDual(temp, "simple", null, Map.of())).isEqualTo("src/Main.java");
    }

    @Test
    void auto_leaves_the_layout_to_the_template(@TempDir Path temp) throws Exception {
        assertThat(scaffoldDual(temp, "simple", "auto", Map.of())).isEqualTo("src/Main.java");
    }

    @Test
    void a_template_without_a_default_renders_the_traditional_tree(@TempDir Path temp) throws Exception {
        assertThat(scaffoldDual(temp, null, null, Map.of())).isEqualTo("src/main/java/Main.java");
    }

    @Test
    void an_explicit_layout_overrides_the_template_default(@TempDir Path temp) throws Exception {
        assertThat(scaffoldDual(temp, "simple", "traditional", Map.of())).isEqualTo("src/main/java/Main.java");
    }

    @Test
    void a_jk_layout_parameter_overrides_the_template_default(@TempDir Path temp) throws Exception {
        assertThat(scaffoldDual(temp, "simple", null, Map.of("jk_layout", "traditional")))
                .isEqualTo("src/main/java/Main.java");
    }

    @Test
    void an_explicit_layout_overrides_a_jk_layout_parameter(@TempDir Path temp) throws Exception {
        assertThat(scaffoldDual(temp, "traditional", "simple", Map.of("jk_layout", "traditional")))
                .isEqualTo("src/Main.java");
    }

    @Test
    void an_unknown_jk_layout_parameter_is_refused(@TempDir Path temp) {
        assertThatThrownBy(() -> scaffoldDual(temp, null, null, Map.of("jk_layout", "sideways")))
                .isInstanceOf(IllegalArgumentException.class);
    }

    @Test
    void a_template_that_fails_lint_is_refused_naming_the_property(@TempDir Path temp) throws Exception {
        Path g8 = askingTemplate(temp, "name=demo\nflavour=sweet\n");
        Path parent = Files.createDirectories(temp.resolve("apps"));

        assertThatThrownBy(() -> create(parent, "widget", g8, Map.of()))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("'flavour'")
                .hasMessageContaining("internal");
        assertThat(parent.resolve("widget")).doesNotExist();
    }

    @Test
    void template_answers_reach_the_giter8_bindings(@TempDir Path temp) throws Exception {
        Path g8 = askingTemplate(temp, "name=demo\n");
        Path parent = Files.createDirectories(temp.resolve("apps"));

        Path defaults = create(parent, "widget", g8, Map.of());
        assertThat(defaults.resolve("jk.toml")).content().isEqualTo("name = \"widget\"\ndb = \"none\"\n");

        Path answered = create(parent, "widget2", g8, Map.of("database", "postgres", "native", "yes"));
        assertThat(answered.resolve("jk.toml"))
                .content()
                .isEqualTo("name = \"widget2\"\ndb = \"postgres\"\npostgresql = \"42\"\n[native]\n");

        assertThatThrownBy(() -> create(parent, "widget3", g8, Map.of("database", "oracle")))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("database must be one of none, postgres")
                .hasMessageContaining("-p database=none|postgres");
    }

    /** A catalogue-shaped template with two asks whose jk.toml shows the bindings it got. */
    private static Path askingTemplate(Path temp, String defaultProperties) throws IOException {
        Path g8 = temp.resolve("templates/java/asking.g8");
        Files.createDirectories(g8.resolve("src/main/g8"));
        Files.writeString(g8.resolve(".jk-template.toml"), """
                language = "java"
                name = "asking"
                layouts = ["traditional"]

                [[ask]]
                key = "database"
                label = "Database"
                kind = "choice"
                options = ["none", "postgres"]
                default = "none"

                [[ask]]
                key = "native"
                label = "Native binary"
                kind = "bool"
                default = false
                """);
        Files.writeString(g8.resolve("default.properties"), defaultProperties);
        Files.writeString(g8.resolve("src/main/g8/jk.toml"), """
                name = "$name$"
                db = "$database$"
                $if(database_postgres.truthy)$
                postgresql = "42"
                $endif$
                $if(native.truthy)$
                [native]
                $endif$
                """);
        return g8;
    }

    private static Path create(Path parent, String name, Path template, Map<String, String> params) throws IOException {
        return NewProjectOps.create(new NewProjectOps.Request(
                        name,
                        parent.toString(),
                        "com.acme",
                        "java",
                        "traditional",
                        template.toAbsolutePath().toString(),
                        false,
                        params,
                        false,
                        null,
                        null))
                .path();
    }

    /**
     * Scaffolds a template that renders either layout, with {@code templateDefault} as its
     * {@code jk_layout} default; returns where its {@code Main.java} landed.
     */
    private static String scaffoldDual(
            Path temp, @Nullable String templateDefault, @Nullable String layout, Map<String, String> params)
            throws Exception {
        Path g8 = temp.resolve("dual.g8");
        String src = "src/main/g8/src/$if(simple.truthy)$.$else$main$endif$/$if(simple.truthy)$.$else$java$endif$";
        Files.createDirectories(g8.resolve(src));
        Files.writeString(
                g8.resolve("default.properties"),
                "name=demo\n" + (templateDefault == null ? "" : "jk_layout=" + templateDefault + "\n"));
        Files.writeString(g8.resolve("src/main/g8/jk.toml"), "name = \"$name$\"\n");
        Files.writeString(g8.resolve(src + "/Main.java"), "class Main {}\n");
        Path parent = Files.createDirectories(temp.resolve("apps"));
        Path root = NewProjectOps.create(new NewProjectOps.Request(
                        "widget",
                        parent.toString(),
                        "com.acme",
                        "java",
                        layout,
                        g8.toAbsolutePath().toString(),
                        false,
                        params,
                        false,
                        null,
                        null))
                .path();
        try (var files = Files.walk(root)) {
            return files.filter(f -> f.getFileName().toString().equals("Main.java"))
                    .map(f -> root.relativize(f).toString().replace('\\', '/'))
                    .findFirst()
                    .orElseThrow();
        }
    }
}
