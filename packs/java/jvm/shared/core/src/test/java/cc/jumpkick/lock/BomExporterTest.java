// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import java.util.List;
import org.junit.jupiter.api.Test;

class BomExporterTest {

    @Test
    void renders_dependency_management_for_main_scope() {
        JkBuild project = JkBuild.of(new Project("com.example", "demo", "1.2.3", 25));
        Lockfile lock = new Lockfile(List.of(
                new Lockfile.Artifact(
                        "com.foo:widget:jar:",
                        "1.0",
                        "central+",
                        "sha256:aa",
                        "widget-1.0.jar",
                        List.of(Scope.MAIN),
                        List.of()),
                new Lockfile.Artifact(
                        "com.foo:testonly:jar:",
                        "2.0",
                        "central+",
                        "sha256:bb",
                        "testonly-2.0.jar",
                        List.of(Scope.TEST),
                        List.of())));
        String xml = BomExporter.render(project, lock, LockView.MAIN);
        assertThat(xml).contains("<artifactId>demo-bom</artifactId>");
        assertThat(xml).contains("<groupId>com.example</groupId>");
        assertThat(xml).contains("<version>1.2.3</version>");
        assertThat(xml).contains("<artifactId>widget</artifactId>");
        assertThat(xml).contains("<version>1.0</version>");
        assertThat(xml).doesNotContain("testonly");
    }

    @Test
    void test_scope_includes_test_artifacts() {
        JkBuild project = JkBuild.of(new Project("com.example", "demo", "1.0.0", 25));
        Lockfile lock = new Lockfile(List.of(new Lockfile.Artifact(
                "org.junit.jupiter:junit-jupiter:jar:",
                "5.10.0",
                "central+",
                null,
                null,
                List.of(Scope.TEST),
                List.of())));
        String xml = BomExporter.render(project, lock, BomExporter.TEST_SCOPES);
        assertThat(xml).contains("junit-jupiter");
        assertThat(xml).contains("5.10.0");
    }

    /**
     * A coordinate a member partitions has two rows; which one a BOM freezes is the
     * reader's to say: the workspace's root's, or the member's.
     */
    @Test
    void a_members_partition_row_does_not_reach_the_workspaces_bom() {
        JkBuild project = JkBuild.of(new Project("com.example", "ws", "1.0.0", 25));
        Lockfile.Artifact workspace = new Lockfile.Artifact(
                "com.foo:widget:jar:",
                "1.0",
                "central+",
                "sha256:aa",
                "widget-1.0.jar",
                List.of(Scope.MAIN),
                List.of());
        Lockfile.Artifact partition = new Lockfile.Artifact(
                        "com.foo:widget:jar:",
                        "2.0",
                        "central+",
                        "sha256:bb",
                        "widget-2.0.jar",
                        List.of(Scope.MAIN),
                        List.of())
                .withMembers(List.of("lib"));
        Lockfile lock = new Lockfile(List.of(workspace, partition));

        assertThatThrownBy(() -> BomExporter.render(project, lock, LockView.MAIN))
                .hasMessageContaining("name the member");
        String whole = BomExporter.render(project, lock.forMember(""), LockView.MAIN);
        assertThat(whole).contains("<version>1.0</version>").doesNotContain("<version>2.0</version>");

        String lib = BomExporter.render(project, lock.forMember("lib"), LockView.MAIN);
        assertThat(lib).contains("<version>2.0</version>").doesNotContain("<version>1.0</version>");
    }

    /** Each scope's BOM freezes one class path; {@code all} freezes main's version where a processor has another. */
    @Test
    void a_processors_row_never_outranks_a_class_paths() {
        JkBuild project = JkBuild.of(new Project("com.example", "demo", "1.2.3", 25));
        for (Scope declared : List.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME, Scope.PROVIDED)) {
            List<Lockfile.Artifact> rows = List.of(
                    row("com.foo:widget", "1.0", declared),
                    row("com.foo:widget", "3.0", Scope.PROCESSOR),
                    row("com.foo:widget", "2.0", Scope.TEST),
                    row("com.foo:check", "1.1", Scope.TEST),
                    row("com.foo:check", "3.1", Scope.TEST_PROCESSOR),
                    row("com.foo:proc", "5.0", Scope.PROCESSOR));
            for (List<Lockfile.Artifact> order : List.of(rows, rows.reversed())) {
                Lockfile lock = new Lockfile(order);
                String main = BomExporter.render(project, lock, BomExporter.scopesFor("main"));
                assertThat(main).contains("<version>1.0</version>").doesNotContain("check", "proc", "3.0", "2.0");
                String test = BomExporter.render(project, lock, BomExporter.scopesFor("test"));
                assertThat(test)
                        .as("the version the tests run with is main's")
                        .contains("<version>1.1</version>")
                        .doesNotContain("proc", "3.0", "2.0", "3.1");
                String all = BomExporter.render(project, lock, BomExporter.scopesFor("all"));
                assertThat(all)
                        .contains("<version>1.0</version>", "<version>1.1</version>", "<version>5.0</version>")
                        .doesNotContain("3.0", "2.0", "3.1");
            }
        }
    }

    private static Lockfile.Artifact row(String ga, String version, Scope scope) {
        return new Lockfile.Artifact(ga + ":jar:", version, "central+", "sha256:aa", null, List.of(scope), List.of());
    }
}
