// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.config.ReleaseVerb;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.guard.baseline.Observation;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.guard.rules.GuardRules;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.rules.LoadResult;
import cc.jumpkick.guard.schema.Lane;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.LockfileWriter;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.GuardsConfig;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class DependEvaluatorTest {

    private static void workspace(Path root) throws IOException {
        Files.writeString(root.resolve(ManifestPaths.MANIFEST), """
                name = "ws"
                version = "1.0.0"

                [java]
                group = "acme"
                jdk = { version = "25" }
                [workspace]
                members = ["app", "lib"]
                """);
        Files.createDirectories(root.resolve("app"));
        Files.writeString(root.resolve("app/" + ManifestPaths.MANIFEST), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "acme"

                [java.dependencies]
                junit = { group = "junit", name = "junit", version = "=4.13.2" }
                lombok = { group = "org.projectlombok", name = "lombok", version = "=1.18.36" }
                guava = { group = "com.google.guava", name = "guava", version = "^33.0.0-jre" }

                [java.processor-dependencies]
                lombok-ap = { group = "org.projectlombok", name = "lombok", version = "=1.18.36" }
                """);
        Files.createDirectories(root.resolve("lib"));
        Files.writeString(root.resolve("lib/" + ManifestPaths.MANIFEST), """
                name = "lib"
                version = "1.0.0"

                [java]
                group = "acme"

                [java.dependencies]
                log4j = { group = "org.apache.logging.log4j", name = "log4j-core", version = "=2.14.1" }
                """);
        Lockfile lock = new Lockfile(
                Lockfile.CURRENT_VERSION,
                "test",
                Lockfile.RESOLUTION_ALGORITHM,
                null,
                null,
                null,
                null,
                List.of(
                        artifact("junit:junit:jar:", "4.13.2", Scope.MAIN),
                        artifact("org.projectlombok:lombok:jar:", "1.18.36", Scope.MAIN),
                        artifact("com.google.guava:guava:jar:", "33.4.0-jre", Scope.MAIN),
                        artifact("org.apache.logging.log4j:log4j-core:jar:", "2.14.1", Scope.MAIN),
                        artifact("org.apache.logging.log4j:log4j-api:jar:", "2.14.1", Scope.MAIN),
                        artifact("org.slf4j:slf4j-api:jar:", "1.7.36", Scope.MAIN),
                        artifact("org.slf4j:slf4j-api:jar:", "2.0.16", Scope.TEST),
                        artifact("acme:internal:jar:", "1.0-SNAPSHOT", Scope.MAIN)),
                List.of(),
                List.of(),
                List.of(),
                null,
                null,
                null,
                null,
                null,
                null,
                List.of(),
                List.of(),
                null);
        LockfileWriter.write(lock, root.resolve(ManifestPaths.LOCK));
    }

    private static Lockfile.Artifact artifact(String name, String version, Scope scope) {
        return new Lockfile.Artifact(
                name, version, "central+https://repo.example/", null, null, List.of(scope), List.of(), null);
    }

    /** The same workspace, its lock holding the rows given. */
    private static void workspace(Path root, Lockfile.Artifact... artifacts) throws IOException {
        workspace(root);
        Lockfile lock = LockfileReader.read(root.resolve(ManifestPaths.LOCK));
        LockfileWriter.write(lock.withArtifacts(List.of(artifacts)), root.resolve(ManifestPaths.LOCK));
    }

    private static Map<String, Evaluation> run(Path root, String rules) throws Exception {
        workspace(root);
        return evaluate(root, rules);
    }

    private static Map<String, Evaluation> evaluate(Path root, String rules) throws Exception {
        Files.writeString(root.resolve(GuardsPresence.RULES_FILE), rules);
        LoadResult load = GuardRules.load(root, GuardsConfig.ABSENT);
        assertThat(load.hasErrors()).as(load.problems().toString()).isFalse();
        EvalContext ctx = new EvalContext(
                Lane.MODEL,
                root,
                "",
                null,
                List.of(root.resolve("app"), root.resolve("lib")),
                () -> FactsIndex.EMPTY,
                () -> null,
                List::of);
        return LaneRun.evaluate(LaneRun.rulesFor(Lane.MODEL, load.rules(), ""), ctx);
    }

    /**
     * The licences the lock records from each POM: a row is refused only when every licence it
     * offers is forbidden, a row with none recorded is not judged, and a lock that records none at
     * all is not evaluated rather than clean.
     */
    @Test
    void licenses_forbid_the_rows_whose_every_licence_matches(@TempDir Path root) throws Exception {
        String rules = """
                [guards.no-copyleft]
                kind     = "depend"
                licenses = { forbid = ["GPL-*", "AGPL-*"] }
                why      = "w"
                """;
        workspace(
                root,
                artifact("com.acme:gpl-only:jar:", "1.0", Scope.MAIN).withLicenses(List.of("GPL-3.0-only")),
                artifact("com.acme:dual:jar:", "1.0", Scope.MAIN).withLicenses(List.of("GPL-2.0-only", "MIT")),
                artifact("com.acme:apache:jar:", "1.0", Scope.MAIN).withLicenses(List.of("Apache-2.0")),
                artifact("com.acme:silent:jar:", "1.0", Scope.MAIN).withLicenses(List.of()),
                artifact("com.acme:unrecorded:jar:", "1.0", Scope.MAIN));
        assertThat(ev(evaluate(root, rules), "no-copyleft").observations())
                .singleElement()
                .satisfies(o -> assertThat(o.detail()).contains("com.acme:gpl-only 1.0 is licensed GPL-3.0-only"));

        workspace(root, artifact("com.acme:gpl-only:jar:", "1.0", Scope.MAIN));
        assertThat(ev(evaluate(root, rules), "no-copyleft").note()).contains("records no licences");
    }

    private static Evaluation ev(Map<String, Evaluation> r, String id) {
        return Objects.requireNonNull(r.get(id), id);
    }

    @Test
    void ban_sees_declared_and_resolved_coordinates(@TempDir Path root) throws Exception {
        Map<String, Evaluation> r = run(root, """
                [guards.no-junit4]
                kind = "depend"
                ban = ["junit:junit", "org.apache.logging.log4j:*"]
                instead = "junit-jupiter"
                why = "w"
                """);
        Evaluation e = ev(r, "no-junit4");
        assertThat(e.outcome()).isEqualTo(Outcome.VIOLATIONS);
        assertThat(e.observations())
                .extracting(Observation::key)
                .contains(
                        "app [java.dependencies] junit:junit",
                        "lock junit:junit",
                        "lib [java.dependencies] org.apache.logging.log4j:log4j-core",
                        "lock org.apache.logging.log4j:log4j-api");
        assertThat(e.population()).containsEntry("declared", 5L).containsEntry("artifacts", 8L);
    }

    @Test
    void scope_placement_floors_convergence_dynamic_and_snapshot(@TempDir Path root) throws Exception {
        Map<String, Evaluation> r = run(root, """
                [guards.lombok-scope]
                kind = "depend"
                coordinate = "org.projectlombok:lombok"
                only-in = ["processor-dependencies", "provided-dependencies"]
                instead = "jk add --scope processor lombok"
                why = "w"
                [guards.floors]
                kind = "depend"
                require = { "org.apache.logging.log4j:*" = ">=2.17.1", "com.google.guava:*" = ">=33" }
                convergence = true
                no-dynamic = true
                no-snapshot = true
                why = "w"
                """);
        Observation misplaced = ev(r, "lombok-scope").observations().getFirst();
        assertThat(ev(r, "lombok-scope").observations()).hasSize(1);
        assertThat(misplaced.key()).isEqualTo("app [java.dependencies] org.projectlombok:lombok");
        // The finding points at the declaration, so the editor jumps to the line to move.
        assertThat(misplaced.file()).isEqualTo("app/" + ManifestPaths.MANIFEST);
        assertThat(misplaced.line()).isEqualTo(9);
        Evaluation floors = ev(r, "floors");
        assertThat(floors.observations())
                .extracting(Observation::key)
                .containsExactlyInAnyOrder(
                        "floor org.apache.logging.log4j:log4j-core",
                        "floor org.apache.logging.log4j:log4j-api",
                        "convergence org.slf4j:slf4j-api",
                        "dynamic app [java.dependencies] com.google.guava:guava",
                        "snapshot lock acme:internal");
        assertThat(floors.observations())
                .filteredOn(o -> o.key().startsWith("dynamic "))
                .singleElement()
                .extracting(Observation::line)
                .isEqualTo(10);
    }

    /**
     * A member's own row beside the workspace's is one classpath's version and another's, not two
     * on one: convergence judges the workspace's rows and each member's view of the lock on their
     * own, and a member whose own rows carry one artifact at two versions is the one divergence.
     */
    @Test
    void a_members_own_row_is_not_divergence_from_the_workspaces(@TempDir Path root) throws Exception {
        workspace(
                root,
                artifact("net.bytebuddy:byte-buddy:jar:", "1.18.0", Scope.MAIN),
                artifact("net.bytebuddy:byte-buddy:jar:", "1.17.5", Scope.MAIN).withMembers(List.of("app")),
                artifact("org.junit.platform:junit-platform-engine:jar:", "6.1.3", Scope.TEST),
                artifact("org.junit.platform:junit-platform-engine:jar:", "6.0.3", Scope.TEST)
                        .withMembers(List.of("app")),
                artifact("com.acme:native:jar:", "2.0", Scope.MAIN),
                artifact("com.acme:native:jar:linux-x64", "1.0", Scope.MAIN).withMembers(List.of("lib")));
        Map<String, Evaluation> r = evaluate(root, """
                [guards.converge]
                kind = "depend"
                convergence = true
                why = "w"
                """);

        Evaluation e = ev(r, "converge");
        assertThat(e.observations())
                .extracting(Observation::key, Observation::detail)
                .containsExactly(tuple(
                        "convergence com.acme:native", "com.acme:native resolves to 2 versions for lib: 1.0, 2.0"));
        assertThat(e.population()).containsEntry("artifacts", 6L);
    }

    /**
     * The annotation processors' path is solved apart from the build's classpath: a row there at
     * one version beside the classpath's row at another is two paths, each converged.
     */
    @Test
    void a_processor_path_row_is_not_divergence_from_the_classpaths(@TempDir Path root) throws Exception {
        workspace(
                root,
                artifact("com.google.errorprone:error_prone_annotations:jar:", "2.51.0", Scope.PROCESSOR),
                artifact("com.google.errorprone:error_prone_annotations:jar:", "2.41.0", Scope.TEST),
                artifact("org.checkerframework:checker-qual:jar:", "4.2.3", Scope.PROCESSOR),
                artifact("org.checkerframework:checker-qual:jar:", "3.55.1", Scope.MAIN),
                artifact("com.google.guava:guava:jar:", "33.7.2-jre", Scope.PROCESSOR),
                artifact("com.google.guava:guava:jar:", "32.0.0-jre", Scope.TEST_PROCESSOR));
        Map<String, Evaluation> r = evaluate(root, """
                [guards.converge]
                kind = "depend"
                convergence = true
                why = "w"
                """);

        assertThat(ev(r, "converge").observations())
                .as("two versions on the processor path itself still diverge")
                .extracting(Observation::key)
                .containsExactly("convergence com.google.guava:guava");
    }

    @Test
    void allow_licenses_and_errors(@TempDir Path root) throws Exception {
        Map<String, Evaluation> r = run(root, """
                [guards.allowed]
                kind = "depend"
                ban = ["junit:junit"]
                allow = [{ in = "app", reason = "legacy suite" }, { in = "junit:junit", reason = "the lock row" }]
                instead = "x"
                why = "w"
                [guards.stale]
                kind = "depend"
                ban = ["junit:junit"]
                allow = [{ in = "nowhere", reason = "gone" }]
                instead = "x"
                why = "w"
                [guards.lic]
                kind = "depend"
                licenses = { forbid = ["GPL-*"] }
                why = "w"
                [guards.bad-range]
                kind = "depend"
                require = { "a:b" = "banana" }
                why = "w"
                """);
        assertThat(ev(r, "allowed").outcome()).isEqualTo(Outcome.CLEAN);
        assertThat(ev(r, "stale").outcome()).isEqualTo(Outcome.STALE_ALLOW);
        assertThat(ev(r, "lic").outcome()).isEqualTo(Outcome.NOT_EVALUATED);
        assertThat(ev(r, "bad-range").outcome())
                .as("a bare version is exact, so it parses; nothing matches a:b")
                .isEqualTo(Outcome.CLEAN);
        assertThat(VersionRanges.satisfies("2.17.1", ">=2.17.1")).isTrue();
        assertThat(VersionRanges.satisfies("2.14.1", ">=2.17.1")).isFalse();
        assertThat(VersionRanges.satisfies("3.0.0", ">=2.17, <3")).isFalse();
        assertThat(VersionRanges.valid(">=")).isFalse();
    }

    @Test
    void proposed_manifest_text_is_judged_before_a_write(@TempDir Path root) throws Exception {
        workspace(root);
        Files.writeString(root.resolve(GuardsPresence.RULES_FILE), """
                [guards.no-junit4]
                kind = "depend"
                ban = ["junit:junit"]
                instead = "junit-jupiter"
                why = "w"
                """);
        LoadResult load = GuardRules.load(root, GuardsConfig.ABSENT);
        String proposed = "name = \"m\"\nversion = \"1\"\n\n[java]\ngroup = \"g\"\n\n[java.dependencies]\n"
                + "junit = { group = \"junit\", name = \"junit\", version = \"=4.13.2\" }\n";
        Evaluation e = DependEvaluator.evaluateProposed(
                load.rules().rule("no-junit4").orElseThrow(), "m", root.resolve("m/jk.toml"), proposed, null);
        assertThat(e.outcome()).isEqualTo(Outcome.VIOLATIONS);
        assertThat(e.observations())
                .singleElement()
                .extracting(Observation::key)
                .isEqualTo("m [java.dependencies] junit:junit");
    }

    /**
     * A {@code -SNAPSHOT} this machine's installs served ({@code source = "local-install"}) is the
     * inner loop of a library built and consumed here: a developer's build takes it. A CI build,
     * {@code jk release} and {@code jk publish} refuse it, saying to release or publish it first. A
     * snapshot a repository served is refused everywhere, as before.
     */
    @Test
    void a_snapshot_a_local_install_served_passes_a_developers_build_and_is_refused_where_it_ships(@TempDir Path root)
            throws Exception {
        String rules = """
                [guards.no-snapshot-versions]
                kind        = "depend"
                no-snapshot = true
                why         = "w"
                """;
        workspace(
                root,
                new Lockfile.Artifact(
                        "zz.lib:liba:jar:",
                        "0.1.0-SNAPSHOT",
                        RepositorySpec.LOCAL_INSTALL,
                        "sha256:" + "a".repeat(64),
                        null,
                        List.of(Scope.MAIN),
                        List.of(),
                        null),
                artifact("acme:internal:jar:", "1.0-SNAPSHOT", Scope.MAIN));
        Files.writeString(root.resolve(GuardsPresence.RULES_FILE), rules);
        var rule = GuardRules.load(root, GuardsConfig.ABSENT)
                .rules()
                .rule("no-snapshot-versions")
                .orElseThrow();
        Lockfile lock = LockfileReader.read(root.resolve(ManifestPaths.LOCK));

        assertThat(DependEvaluator.evaluate(rule, List.of(), lock, null).observations())
                .as("a developer's build")
                .extracting(Observation::key, Observation::detail)
                .containsExactly(tuple("snapshot lock acme:internal", "acme:internal@1.0-SNAPSHOT is a snapshot"));
        assertThat(DependEvaluator.evaluate(rule, List.of(), lock, "a CI build").observations())
                .extracting(Observation::key, Observation::detail)
                .containsExactlyInAnyOrder(
                        tuple(
                                "snapshot lock zz.lib:liba",
                                "zz.lib:liba@0.1.0-SNAPSHOT is a snapshot from a local install (jk install on this"
                                        + " machine), which a CI build refuses: no other machine has it; release or"
                                        + " publish zz.lib:liba first and depend on that version"),
                        tuple("snapshot lock acme:internal", "acme:internal@1.0-SNAPSHOT is a snapshot"));
        // The verb is the request's own: jk release's session refuses it whatever the shell says.
        Map<String, Evaluation> released = SessionContext.where(
                SessionContext.current().withReleaseVerb(ReleaseVerb.RELEASE), () -> evaluate(root, rules));
        assertThat(ev(released, "no-snapshot-versions").observations())
                .extracting(Observation::detail)
                .anySatisfy(d ->
                        assertThat(d).startsWith("zz.lib:liba@0.1.0-SNAPSHOT").contains("which jk release refuses"));
    }

    @Test
    void a_scoped_rule_reads_the_scoped_manifests_and_not_the_lock(@TempDir Path root) throws Exception {
        Map<String, Evaluation> r = run(root, """
                [guards.app-only]
                kind = "depend"
                scope = ["app"]
                ban = ["org.apache.logging.log4j:*", "junit:junit"]
                instead = "slf4j"
                why = "w"

                [guards.scoped-floor]
                kind = "depend"
                scope = ["app"]
                require = { "junit:junit" = ">=5" }
                why = "w"
                """);
        Evaluation e = ev(r, "app-only");
        // lib declares log4j and the lock resolves it, but the rule is scoped to app: only app's junit is a site
        assertThat(e.observations())
                .extracting(Observation::key)
                .containsExactly("app [java.dependencies] junit:junit");
        assertThat(e.population()).containsEntry("declared", 4L).containsEntry("artifacts", 0L);
        assertThat(ev(r, "scoped-floor").outcome()).isEqualTo(Outcome.NOT_EVALUATED);
        assertThat(ev(r, "scoped-floor").note()).contains("workspace-wide");
    }

    @Test
    void a_module_outside_the_root_is_keyed_by_its_relative_spelling_not_an_absolute_path(@TempDir Path tmp)
            throws Exception {
        Path root = Files.createDirectories(tmp.resolve("ws"));
        workspace(root);
        Path sibling = Files.createDirectories(tmp.resolve("sib"));
        Files.writeString(sibling.resolve(ManifestPaths.MANIFEST), """
                name = "sib"
                version = "1.0.0"

                [java]
                group = "acme"

                [java.dependencies]
                junit = { group = "junit", name = "junit", version = "=4.13.2" }
                """);
        Files.writeString(root.resolve(GuardsPresence.RULES_FILE), """
                [guards.no-junit4]
                kind = "depend"
                ban = ["junit:junit"]
                instead = "junit-jupiter"
                why = "w"
                """);
        LoadResult load = GuardRules.load(root, GuardsConfig.ABSENT);
        assertThat(load.hasErrors()).as(load.problems().toString()).isFalse();
        EvalContext ctx = new EvalContext(
                Lane.MODEL,
                root,
                "",
                null,
                List.of(root.resolve("app"), root.resolve("lib"), sibling),
                () -> FactsIndex.EMPTY,
                () -> null,
                List::of);
        Evaluation e = ev(LaneRun.evaluate(LaneRun.rulesFor(Lane.MODEL, load.rules(), ""), ctx), "no-junit4");
        assertThat(e.observations())
                .extracting(Observation::key)
                .contains("../sib [java.dependencies] junit:junit")
                .noneMatch(k -> k.contains(tmp.toString()));
    }
}
