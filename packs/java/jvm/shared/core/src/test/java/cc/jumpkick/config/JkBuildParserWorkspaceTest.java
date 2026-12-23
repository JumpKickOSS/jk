// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static cc.jumpkick.config.JkBuildParserFixtures.PROJECT;
import static cc.jumpkick.config.JkBuildParserFixtures.TEST_CATALOG;
import static cc.jumpkick.config.JkBuildParserFixtures.workspaceOf;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.ProjectInherit;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class JkBuildParserWorkspaceTest {

    @Test
    void missing_version_on_standalone_marks_workspace_inherit() {
        // Non-root omit of version is inheritance (member-shaped); not a hard parse error.
        JkBuild parsed = JkBuildParser.parse("""
                name     = "widget"

                [java]
                group    = "com.example"
                """);
        assertThat(parsed.project().inheritsVersionFromWorkspace()).isTrue();
        assertThat(parsed.project().requiresWorkspaceRoot()).isTrue();
    }

    @Test
    void a_shared_workspace_dependency_refuses_an_unknown_key_by_name() {
        assertThatThrownBy(() -> JkBuildParser.parse("""
                        name     = "root"
                        version  = "1.0.0"

                        [java]
                        group    = "com.example"

                        [workspace]
                        members = ["app"]

                        [workspace.java.dependencies]
                        guava = { group = "com.google.guava", name = "guava", version = "33.0.0-jre", optional = true }
                        """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("workspace.java.dependencies.guava unknown key `optional`")
                .hasMessageContaining("expected one of:");
    }

    @Test
    void workspace_root_still_requires_concrete_version() {
        assertThatThrownBy(() -> JkBuildParser.parse("""
                name     = "root"

                [java]
                group    = "com.example"

                [workspace]
                members = ["lib"]
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("version");
    }

    @Test
    void module_shaped_only_name_is_valid_parse() {
        JkBuild parsed = JkBuildParser.parse("""
                name = "foo"
                """);
        assertThat(parsed.project().name()).isEqualTo("foo");
        assertThat(parsed.project().inherits(ProjectInherit.GROUP)).isTrue();
        assertThat(parsed.project().inherits(ProjectInherit.VERSION)).isTrue();
        assertThat(parsed.project().inherits(ProjectInherit.JAVA)).isTrue();
        assertThat(parsed.project().inherits(ProjectInherit.DESCRIPTION)).isFalse();
        assertThat(parsed.project().description()).isNull();
    }

    @Test
    void version_workspace_true_parses_as_inheritance_sentinel() {
        // Dotted key form (Cargo-style).
        JkBuild dotted = JkBuildParser.parse("""
                name    = "mod"
                version.workspace = true

                [java]
                group   = "com.example"
                jdk     = { version = "25" }
                version = 25
                """);
        assertThat(dotted.project().inheritsVersionFromWorkspace()).isTrue();
        assertThat(dotted.project().version()).isEqualTo(Project.VERSION_FROM_WORKSPACE);

        // Inline table form.
        JkBuild inline = JkBuildParser.parse("""
                name    = "mod"
                version = { workspace = true }

                [java]
                group   = "com.example"
                jdk     = { version = "25" }
                version = 25
                """);
        assertThat(inline.project().inheritsVersionFromWorkspace()).isTrue();
    }

    @Test
    void project_field_workspace_inheritance_parses_multiple_fields() {
        JkBuild parsed = JkBuildParser.parse("""
                name    = "mod"
                version.workspace = true
                description.workspace = true

                [java]
                group.workspace = true
                version.workspace = true
                jdk.workspace = true
                """);
        var p = parsed.project();
        assertThat(p.inheritsFromWorkspace()).isTrue();
        assertThat(p.inherits(ProjectInherit.GROUP)).isTrue();
        assertThat(p.inherits(ProjectInherit.VERSION)).isTrue();
        assertThat(p.inherits(ProjectInherit.JAVA)).isTrue();
        assertThat(p.inherits(ProjectInherit.JDK)).isTrue();
        assertThat(p.inherits(ProjectInherit.DESCRIPTION)).isTrue();
        assertThat(p.name()).isEqualTo("mod");
    }

    @Test
    void name_workspace_inheritance_rejected() {
        assertThatThrownBy(() -> JkBuildParser.parse("""
                name.workspace = true
                version = "1.0.0"

                [java]
                group   = "com.example"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("name")
                .hasMessageContaining("workspace");
    }

    @Test
    void version_workspace_true_rejected_on_workspace_root() {
        assertThatThrownBy(() -> JkBuildParser.parse("""
                name    = "root"
                version.workspace = true

                [java]
                group   = "com.example"

                [workspace]
                members = ["lib"]
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("workspace root");
    }

    @Test
    void version_workspace_must_be_true() {
        assertThatThrownBy(() -> JkBuildParser.parse("""
                name    = "mod"
                version = { workspace = false }

                [java]
                group   = "com.example"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("workspace");
    }

    @Test
    void parses_workspace_dependencies_block() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [workspace]
                members = ["a", "b"]

                [workspace.java.dependencies]
                junit-jupiter = { group = "org.junit.jupiter", name = "junit-jupiter", version = "6.1.3" }
                assertj-core  = { group = "org.assertj",       name = "assertj-core",  version = "3.27.7" }
                """);
        assertThat(workspaceOf(parsed).dependencies()).hasSize(2).containsKey("junit-jupiter");
        var jj = Objects.requireNonNull(workspaceOf(parsed).dependencies().get("junit-jupiter"));
        assertThat(jj.group()).isEqualTo("org.junit.jupiter");
        assertThat(jj.artifact()).isEqualTo("junit-jupiter");
        assertThat(jj.module()).isEqualTo("org.junit.jupiter:junit-jupiter");
        assertThat(jj.version()).isInstanceOf(VersionSelector.Exact.class);
    }

    /** A shared entry's own {@code exclude} list, which every member edge to it carries. */
    @Test
    void a_shared_entry_takes_an_exclude_list() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [workspace]
                members = ["a"]

                [workspace.java.dependencies]
                guava = { group = "com.google.guava", version = "33.4.8-jre", exclude = ["com.google.guava:listenablefuture", "com.google.errorprone:*"] }
                """);
        var guava = Objects.requireNonNull(workspaceOf(parsed).dependencies().get("guava"));
        assertThat(guava.exclusions()).containsExactly("com.google.guava:listenablefuture", "com.google.errorprone:*");
    }

    @Test
    void a_shared_git_entry_refuses_exclude() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                        [workspace]
                        members = ["a"]

                        [workspace.java.dependencies]
                        lib = { group = "com.acme", git = "https://example.com/lib.git", exclude = ["com.acme:noise"] }
                        """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("workspace.java.dependencies.lib.exclude")
                .hasMessageContaining("Maven coordinate");
    }

    @Test
    void workspace_dependencies_gav_string_is_a_maven_coordinate() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [workspace]
                members = ["a"]

                [workspace.java.dependencies]
                jupiter = "org.junit.jupiter:junit-jupiter:6.1.0"
                """);
        var jj = Objects.requireNonNull(workspaceOf(parsed).dependencies().get("jupiter"));
        assertThat(jj.module()).isEqualTo("org.junit.jupiter:junit-jupiter");
        assertThat(jj.version()).isEqualTo(new VersionSelector.Exact("6.1.0", "6.1.0"));
    }

    @Test
    void workspace_dependencies_gav_string_needs_a_version() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                [workspace]
                members = ["a"]

                [workspace.java.dependencies]
                jupiter = "org.junit.jupiter:junit-jupiter"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("no version");
    }

    @Test
    void workspace_dependencies_artifact_defaults_to_key() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [workspace]
                members = ["a"]

                [workspace.java.dependencies]
                picocli = { group = "info.picocli", version = "4.7.7" }
                """);
        var pico = Objects.requireNonNull(workspaceOf(parsed).dependencies().get("picocli"));
        assertThat(pico.artifact()).isEqualTo("picocli");
    }

    @Test
    void workspace_dependencies_string_shorthand_resolves_through_catalog() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [workspace]
                members = ["a"]

                [workspace.java.dependencies]
                jackson-databind = "2.18.2"
                """, TEST_CATALOG);
        var jd = Objects.requireNonNull(workspaceOf(parsed).dependencies().get("jackson-databind"));
        assertThat(jd.module()).isEqualTo("tools.jackson.core:jackson-databind");
        assertThat(jd.version()).isInstanceOf(VersionSelector.Exact.class);
    }

    @Test
    void workspace_dependencies_table_without_group_resolves_through_catalog() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [workspace]
                members = ["a"]

                [workspace.java.dependencies]
                picocli = { version = "4.7.7" }
                """, TEST_CATALOG);
        var pico = Objects.requireNonNull(workspaceOf(parsed).dependencies().get("picocli"));
        assertThat(pico.module()).isEqualTo("info.picocli:picocli");
    }

    @Test
    void workspace_dependencies_unknown_shorthand_is_rejected() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                [workspace]
                members = ["a"]

                [workspace.java.dependencies]
                some-unknown-thing = "1.0.0"
                """, TEST_CATALOG))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("unknown library");
    }

    @Test
    void workspace_dependencies_string_shorthand_rejects_git_url() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                [workspace]
                members = ["a"]

                [workspace.java.dependencies]
                shared = "https://github.com/acme/shared"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("write a git source as `{ git = \"...\" }`");
    }

    @Test
    void workspace_dependencies_rejects_path_source() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                [workspace]
                members = ["a"]

                [workspace.java.dependencies]
                shared-lib = { group = "com.acme", path = "../shared" }
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[workspace] members");
    }

    @Test
    void workspace_true_resolves_against_workspace_dependencies() {
        // A workspace = true dep with a matching [workspace.java.dependencies]
        // entry materializes that entry's coord directly during parse.
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [workspace]
                members = []

                [workspace.java.dependencies]
                junit-jupiter = { group = "org.junit.jupiter", name = "junit-jupiter", version = "6.1.3" }

                [java.test-dependencies]
                junit-jupiter.workspace = true
                """);
        var dep = parsed.dependencies().of(Scope.TEST).getFirst();
        assertThat(dep.library()).isEqualTo("junit-jupiter");
        assertThat(dep.module()).isEqualTo("org.junit.jupiter:junit-jupiter");
        assertThat(dep.version()).isInstanceOf(VersionSelector.Exact.class);
    }

    @Test
    void workspace_true_without_match_emits_placeholder_for_merge() {
        // Without a [workspace.java.dependencies] match the parser emits a
        // placeholder that WorkspaceMerge resolves against the sibling
        // list. The single-file parser cannot fail here because it does
        // not own the sibling roster.
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.dependencies]
                jk-core.workspace = true
                """);
        var dep = parsed.dependencies().of(Scope.MAIN).getFirst();
        assertThat(dep.library()).isEqualTo("jk-core");
        assertThat(dep.module()).startsWith("workspace:");
    }

    @Test
    void workspace_true_cannot_combine_with_version() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                [java.dependencies]
                bad = { workspace = true, version = "1.0" }
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("more than one");
    }

    /** The key is the sibling's name; `group` picks one of two members carrying it. */
    @Test
    void workspace_true_with_group_is_a_qualified_edge() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.dependencies]
                edqs = { workspace = true, group = "com.example.common" }
                """);
        Dependency edge = parsed.dependencies().of(Scope.MAIN).getFirst();
        assertThat(edge.isWorkspace()).isTrue();
        assertThat(edge.workspaceName()).isEqualTo("edqs");
        assertThat(edge.workspaceGroup()).isEqualTo("com.example.common");
        assertThat(Dependency.workspaceCoordinate(edge.module())).isEqualTo("com.example.common:edqs");
    }

    /**
     * The key of a workspace edge is its handle; {@code name} names the sibling when the two differ,
     * so one manifest can hold a sibling's jar and its test classes as two rows a {@code [java.features]}
     * list can name apart.
     */
    @Test
    void a_workspace_edge_s_name_picks_the_sibling_and_the_key_stays_the_handle() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.test-dependencies]
                common = { workspace = true, optional = true }
                common-tests = { workspace = true, name = "common", kind = "tests", optional = true }
                edqs-tests = { workspace = true, name = "edqs", group = "com.example.common", kind = "tests" }
                """);
        assertThat(parsed.dependencies().of(Scope.TEST))
                .extracting(Dependency::library, Dependency::workspaceName, Dependency::isTestsKind)
                .containsExactly(
                        tuple("common", "common", false),
                        tuple("common-tests", "common", true),
                        tuple("edqs-tests", "edqs", true));
        assertThat(parsed.dependencies().of(Scope.TEST).get(2).workspaceGroup()).isEqualTo("com.example.common");
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                        [java.dependencies]
                        bad = { workspace = true, name = " " }
                        """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("name must not be blank");
    }

    @Test
    void workspace_false_is_rejected() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                [java.dependencies]
                bad = { workspace = false }
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("can only be `true`");
    }

    @Test
    void parses_workspace_block() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [workspace]
                members = ["core", "io"]
                """);
        assertThat(parsed.isWorkspaceRoot()).isTrue();
        assertThat(workspaceOf(parsed).modules()).containsExactly("core", "io");
        assertThat(workspaceOf(parsed).dependencies()).isEmpty();
    }

    @Test
    void parses_profiles_block() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [profiles.dev.java]
                javac = ["-g", "-parameters"]
                jvm-args = ["-Xshare:auto"]

                [profiles.ci]
                inherits = "dev"

                [profiles.ci.java]
                javac = ["-Werror"]
                """);
        assertThat(parsed.profiles().byName()).containsKeys("dev", "ci");
        assertThat(Objects.requireNonNull(parsed.profiles().byName().get("dev")).javacArgs())
                .contains("-g");
        assertThat(Objects.requireNonNull(parsed.profiles().byName().get("ci")).inherits())
                .isEqualTo("dev");
    }

    /** A profile the root declares applies in a member that does not declare it. */
    @Test
    void a_member_carries_the_workspace_roots_profiles(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name    = "root"
                version = "1.0.0"

                [java]
                group   = "com.example"

                [workspace]
                members = ["lib"]

                [profiles.integration]
                env = { MODE = "integration" }
                """);
        Path lib = Files.createDirectories(dir.resolve("lib"));
        Files.writeString(lib.resolve("jk.toml"), """
                name = "lib"
                """);

        var member = JkBuildParser.parse(lib.resolve("jk.toml"));
        assertThat(member.profiles().byName().keySet()).contains("integration");
        assertThat(member.profiles().resolve("integration").env()).containsEntry("MODE", "integration");
    }

    /**
     * A profile means one thing in a workspace: where a member declares one of the root's names, the
     * root wins every key but the member-additive {@code env} and {@code jvm-args}, which a member
     * extends without changing what the root sets.
     */
    @Test
    void a_members_same_named_profile_adds_env_and_jvm_args_and_the_root_wins_the_rest(@TempDir Path dir)
            throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name    = "root"
                version = "1.0.0"

                [java]
                group   = "com.example"

                [workspace]
                members = ["lib"]

                [profiles.integration]
                env = { SHARED = "root", ROOT_ONLY = "1" }

                [profiles.integration.java]
                jvm-args = ["-Dshared=root"]
                javac = ["-Werror"]

                [profiles.slow.java]
                jvm-args = ["-Xmx2g"]
                """);
        Path lib = Files.createDirectories(dir.resolve("lib"));
        Files.writeString(lib.resolve("jk.toml"), """
                name = "lib"

                [profiles.integration]
                env = { SHARED = "member", LIB_DB = "jdbc:h2:mem:lib" }

                [profiles.integration.java]
                jvm-args = ["-Dshared=member", "-Dlib=1"]
                javac = ["-Xlint:all"]

                [profiles.lib-only.java]
                javac = ["-parameters"]
                """);

        var member = JkBuildParser.parse(lib.resolve("jk.toml"));
        var integration = member.profiles().resolve("integration");
        assertThat(integration.env())
                .as("a member adds variables; the root's value wins one both set")
                .containsExactlyInAnyOrderEntriesOf(
                        Map.of("SHARED", "root", "ROOT_ONLY", "1", "LIB_DB", "jdbc:h2:mem:lib"));
        assertThat(integration.jvmArgs())
                .as("a member adds flags; the root's come last, so it wins a flag both set")
                .containsExactly("-Dshared=member", "-Dlib=1", "-Dshared=root");
        assertThat(integration.javacArgs()).as("the root's compiler flags").containsExactly("-Werror");
        assertThat(member.profiles().contains("slow"))
                .as("the root's others still arrive")
                .isTrue();
        assertThat(member.profiles().resolve("lib-only").javacArgs())
                .as("a profile only the member declares is its own")
                .containsExactly("-parameters");
    }

    /** A key the root's profile leaves out is the member's: {@code javac} and {@code inherits}. */
    @Test
    void a_key_the_roots_profile_leaves_out_is_the_members(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name    = "root"
                version = "1.0.0"

                [java]
                group   = "com.example"

                [workspace]
                members = ["lib"]

                [profiles.ci.java]
                jvm-args = ["-Dci=1"]
                """);
        Path lib = Files.createDirectories(dir.resolve("lib"));
        Files.writeString(lib.resolve("jk.toml"), """
                name = "lib"

                [profiles.strict.java]
                javac = ["-Xlint:all"]

                [profiles.ci]
                inherits = "strict"

                [profiles.ci.java]
                javac = ["-Werror"]
                """);

        var ci = JkBuildParser.parse(lib.resolve("jk.toml")).profiles().resolve("ci");
        assertThat(ci.javacArgs()).containsExactly("-Xlint:all", "-Werror");
        assertThat(ci.jvmArgs()).containsExactly("-Dci=1");
    }
}
