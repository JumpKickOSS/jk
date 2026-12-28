// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.GroupClaims.Claim;
import cc.jumpkick.model.RepositorySpec.Permission;
import cc.jumpkick.model.RepositorySpec.Refusal;
import java.net.URI;
import java.util.AbstractCollection;
import java.util.Collection;
import java.util.EnumMap;
import java.util.HashMap;
import java.util.Iterator;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.stream.Collectors;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.EnumSource;

class WorkspaceMergeTest {

    private static final int USER = WorkspaceMerge.Declares.USER;

    private static WorkspaceMerge.Declares at(String where, int rank, RepositorySpec... repositories) {
        return new WorkspaceMerge.Declares(
                where,
                rank,
                Stream.of(repositories)
                        .map(r -> r.withClaims(Claim.of(r.groups(), Math.max(rank, 0))))
                        .toList());
    }

    private static RepositorySpec corp(String url, String... groups) {
        return new RepositorySpec("corp", URI.create(url)).withClaims(Claim.of(List.of(groups), 0));
    }

    /** One name at one URL is one repository: claims add up at their own ranks, and blocked stays. */
    @Test
    void a_repository_declared_twice_unites_its_claims_and_keeps_blocked() {
        List<RepositorySpec> joined = WorkspaceMerge.joinRepositories(List.of(
                at("com.example:app", 2, corp("https://corp.example/m2", "com.acme", "com.lib")),
                at(
                        "config.toml",
                        USER,
                        corp("https://corp.example/m2/", "com.acme").withBlocked())));

        assertThat(joined).singleElement().satisfies(r -> {
            assertThat(r.blocked()).isTrue();
            assertThat(r.claims()).contains(new Claim("com.acme", 0), new Claim("com.lib", 2));
        });
    }

    /** One name at two URLs is refused naming both places, a login in a URL left out. */
    @Test
    void a_name_at_two_urls_is_refused_naming_both_places() {
        assertThatThrownBy(() -> WorkspaceMerge.joinRepositories(List.of(
                        at("com.example:app", 0, corp("https://me:s3cret@one.example/m2")),
                        at("config.toml", USER, corp("https://two.example/m2")))))
                .isInstanceOf(IllegalStateException.class)
                .hasMessage("[java.repositories] corp is https://one.example/m2 in com.example:app and"
                        + " https://two.example/m2 in config.toml; use one URL or two names");
    }

    /** Central spelled at its own address says no more than leaving it out: the user's replacement holds, either order. */
    @Test
    void a_built_in_at_its_own_address_yields_to_a_replacement() {
        RepositorySpec own = RepositorySpec.MAVEN_CENTRAL.withClaims(Claim.of(List.of("org.x"), 0));
        RepositorySpec replaced = new RepositorySpec("central", URI.create("https://proxy.example/central"));
        for (List<WorkspaceMerge.Declares> order : List.of(
                List.of(at("app", 0, own), at("config.toml", USER, replaced)),
                List.of(at("config.toml", USER, replaced), at("app", 0, own)))) {
            assertThat(WorkspaceMerge.joinRepositories(order)).singleElement().satisfies(r -> {
                assertThat(r.url()).isEqualTo(replaced.url());
                assertThat(r.groups()).containsExactly("org.x");
            });
        }
    }

    /**
     * A built-in's own address, claimed or blocked, yields only to a place at least as strong: a
     * weaker one would take the claim to a URL of its own. One that says nothing yields to any.
     */
    @Test
    void a_built_in_claimed_at_its_own_address_yields_only_to_a_place_as_strong() {
        URI proxy = URI.create("https://proxy.example/m2");
        for (RepositorySpec builtIn :
                List.of(RepositorySpec.MAVEN_CENTRAL, RepositorySpec.GOOGLE_MAVEN, RepositorySpec.JUMPKICK)) {
            RepositorySpec silent = new RepositorySpec(builtIn.name(), builtIn.url());
            RepositorySpec claimed = silent.withClaims(Claim.of(List.of("com.secret"), 0));
            RepositorySpec moved = new RepositorySpec(builtIn.name(), proxy);
            for (int own : new int[] {USER, 0, 1, 2}) {
                for (int other : new int[] {USER, 0, 1, 2}) {
                    for (RepositorySpec said : List.of(claimed, silent.withBlocked(), silent.withPolicy(true, false))) {
                        List<WorkspaceMerge.Declares> places = List.of(at("own", own, said), at("other", other, moved));
                        for (List<WorkspaceMerge.Declares> order : List.of(places, places.reversed())) {
                            if (own < other) {
                                assertThatThrownBy(() -> WorkspaceMerge.joinRepositories(order))
                                        .hasMessageContaining(builtIn.url() + " in own")
                                        .hasMessageContaining(proxy + " in other")
                                        .hasMessageContaining("use one URL or two names");
                                continue;
                            }
                            RepositorySpec joined =
                                    WorkspaceMerge.joinRepositories(order).getFirst();
                            assertThat(joined.url()).isEqualTo(proxy);
                            assertThat(joined.groups()).isEqualTo(said.groups());
                            assertThat(joined.blocked()).isEqualTo(said.blocked());
                            assertThat(joined.snapshots()).isEqualTo(said.snapshots());
                        }
                    }
                    assertThat(WorkspaceMerge.joinRepositories(
                                    List.of(at("own", own, silent), at("other", other, moved))))
                            .containsExactly(moved);
                }
            }
        }
    }

    /** What a built-in's own address may do or log in with stays with that address. */
    @Test
    void a_built_ins_permissions_and_login_do_not_move_with_its_name() {
        RepositorySpec google = new RepositorySpec(
                "google",
                RepositorySpec.GOOGLE_MAVEN.url(),
                new RepoCredential.Bearer("t"),
                null,
                List.of(),
                false,
                true);
        RepositorySpec joined = WorkspaceMerge.joinRepositories(List.of(
                        at("root", 0, new RepositorySpec("google", URI.create("https://proxy.example/m2"))),
                        at("member", 2, google)))
                .getFirst();

        assertThat(joined.allowUnverified()).isFalse();
        assertThat(joined.credentialOpt()).isEmpty();
    }

    private static RepositorySpec login(String url, String... groups) {
        return new RepositorySpec("corp", URI.create(url), new RepoCredential.Bearer("t"), null, List.of(groups));
    }

    /**
     * A table of the user's that protects nothing is no second declaration at another path of the
     * project's origin, a login in it or not; what it permits is not the project's.
     */
    @Test
    void a_users_table_that_protects_nothing_leaves_the_projects_url_on_its_origin() {
        for (String origin : List.of("https://corp.example", "http://127.0.0.1:8081", "http://corp.example")) {
            RepositorySpec project = corp(origin + "/two");
            RepositorySpec bare = corp(origin + "/one");
            RepositorySpec permissive = new RepositorySpec(
                            "corp", bare.url(), new RepoCredential.Bearer("t"), null, List.of(), true, true)
                    .withOptional();
            for (RepositorySpec users : List.of(bare, login(origin + "/one"), permissive)) {
                assertThat(WorkspaceMerge.joinRepositories(
                                List.of(at("jk.toml", 0, project), at("config.toml", USER, users))))
                        .containsExactly(project);
                // Nobody else declares it: it is a repository.
                assertThat(WorkspaceMerge.joinRepositories(List.of(at("config.toml", USER, users))))
                        .containsExactly(users);
            }
            for (RepositorySpec refused : List.of(
                    login("https://other.example/one"),
                    login("https://corp.example:9/one"),
                    login(origin + "/one", "com.acme"),
                    bare.withBlocked(),
                    bare.withPolicy(true, false),
                    bare.withPolicy(false, true),
                    permits(origin + "/one", false, null))) {
                assertThatThrownBy(() -> WorkspaceMerge.joinRepositories(
                                List.of(at("jk.toml", 0, project), at("config.toml", USER, refused))))
                        .as(refused.toString())
                        .hasMessageEndingWith("; use one URL or two names");
            }
        }
        // A manifest's table is a declaration, whatever it says.
        assertThatThrownBy(() -> WorkspaceMerge.joinRepositories(List.of(
                        at("jk.toml", 0, corp("https://corp.example/two")),
                        at("lib/jk.toml", 2, login("https://corp.example/one")))))
                .hasMessageEndingWith("; use one URL or two names");
    }

    /** Only the exact https address is a built-in's own: any other spelling is another URL. */
    @Test
    void a_weaker_place_cannot_spell_a_claimed_built_ins_address_its_own_way() {
        for (var c : Map.of(
                        RepositorySpec.GOOGLE_MAVEN,
                        List.of(
                                "http://maven.google.com/",
                                "https://maven.google.com:8443/",
                                "https://maven.google.com/x/",
                                "http://dl.google.com/dl/android/maven2/"),
                        RepositorySpec.MAVEN_CENTRAL,
                        List.of(
                                "https://repo1.maven.org:8443/x/",
                                "https://repo1.maven.org/x/",
                                "http://repo1.maven.org/maven2/",
                                "http://repo.maven.apache.org/maven2/"),
                        RepositorySpec.JUMPKICK,
                        List.of("http://jumpkick.build/repo/", "https://jumpkick.build:8443/repo/"))
                .entrySet()) {
            RepositorySpec claimed =
                    new RepositorySpec(c.getKey().name(), c.getKey().url()).withClaims(Claim.of(List.of("com.x"), 0));
            for (String spelled : c.getValue()) {
                RepositorySpec weaker =
                        new RepositorySpec(claimed.name(), URI.create(spelled), null, null, List.of(), true, false);
                for (int strong : new int[] {USER, 0}) {
                    List<WorkspaceMerge.Declares> places =
                            List.of(at("weak", 2, weaker), at("strong", strong, claimed));
                    for (List<WorkspaceMerge.Declares> order : List.of(places, places.reversed())) {
                        assertThatThrownBy(() -> WorkspaceMerge.joinRepositories(order))
                                .as(spelled)
                                .hasMessageContaining("use one URL or two names");
                    }
                }
            }
        }
        // The other host each is served from is the same repository.
        for (RepositorySpec alias : List.of(
                new RepositorySpec("central", URI.create("https://repo1.maven.org/maven2")),
                new RepositorySpec("google", URI.create("https://maven.google.com")))) {
            RepositorySpec own =
                    alias.name().equals("google") ? RepositorySpec.GOOGLE_MAVEN : RepositorySpec.MAVEN_CENTRAL;
            assertThat(WorkspaceMerge.joinRepositories(List.of(
                            at("jk.toml", 0, alias),
                            at("config.toml", USER, own.withClaims(Claim.of(List.of("com.x"), 0))))))
                    .singleElement()
                    .satisfies(r -> assertThat(r.groups()).containsExactly("com.x"));
        }
    }

    @Test
    void two_proxies_for_a_built_in_are_pointed_at_a_mirror() {
        assertThatThrownBy(() -> WorkspaceMerge.joinRepositories(List.of(
                        at("jk.toml", 0, new RepositorySpec("central", URI.create("https://one.example/m2"))),
                        at("config.toml", USER, new RepositorySpec("central", URI.create("https://two.example/m2"))))))
                .hasMessageEndingWith("this machine's proxy for central is a mirror-of table in config.toml");
    }

    private static RepositorySpec permits(@Nullable Boolean unverified, @Nullable Boolean optional) {
        return permits("https://corp.example/m2", unverified, optional);
    }

    private static RepositorySpec permits(String url, @Nullable Boolean unverified, @Nullable Boolean optional) {
        Map<Permission, Refusal> withheld = new HashMap<>();
        if (Boolean.FALSE.equals(unverified)) withheld.put(Permission.ALLOW_UNVERIFIED, Refusal.explicit(""));
        if (Boolean.FALSE.equals(optional)) withheld.put(Permission.OPTIONAL, Refusal.explicit(""));
        return new RepositorySpec(
                "corp",
                URI.create(url),
                null,
                null,
                List.of(),
                false,
                Boolean.TRUE.equals(unverified),
                true,
                true,
                false,
                Boolean.TRUE.equals(optional),
                null,
                withheld);
    }

    /**
     * Silence withholds a permission from nobody but a member whose root declares the repository; an
     * explicit false withholds it from all, and is named.
     */
    @Test
    void a_permission_is_withheld_by_an_explicit_false_or_the_roots_silence_over_a_member() {
        RepositorySpec yes = permits(true, true);
        RepositorySpec silent = permits(null, null);
        RepositorySpec no = permits(false, false);
        record Case(
                int first,
                RepositorySpec one,
                int second,
                RepositorySpec other,
                @Nullable String withheldIn) {}
        for (Case c : List.of(
                new Case(0, yes, USER, silent, null),
                new Case(2, yes, USER, silent, null),
                new Case(0, silent, USER, yes, null),
                new Case(0, yes, USER, no, "second"),
                new Case(0, no, USER, yes, "first"),
                new Case(0, yes, 2, silent, null),
                new Case(2, yes, 2, silent, null),
                new Case(0, yes, 2, no, "second"),
                new Case(0, silent, 2, yes, "first"),
                new Case(1, silent, 2, yes, "first"))) {
            RepositorySpec joined = WorkspaceMerge.joinRepositories(
                            List.of(at("first", c.first(), c.one()), at("second", c.second(), c.other())))
                    .getFirst();
            String withheldIn = c.withheldIn();
            assertThat(joined.allowUnverified()).as(c.toString()).isEqualTo(withheldIn == null);
            assertThat(joined.optional()).as(c.toString()).isEqualTo(withheldIn == null);
            assertThat(joined.withheld().values())
                    .as(c.toString())
                    .extracting(Refusal::where)
                    .containsExactlyElementsOf(withheldIn == null ? List.of() : List.of(withheldIn, withheldIn));
        }
    }

    /** The project's tables are joined first and the user's to the result: only an explicit false refuses the user. */
    @Test
    void the_users_grant_holds_whatever_a_member_grants() {
        RepositorySpec yes = permits(true, true);
        for (RepositorySpec root : List.of(permits(null, null), permits(false, false))) {
            RepositorySpec project = WorkspaceMerge.joinRepositories(List.of(at("root", 0, root), at("member", 2, yes)))
                    .getFirst();
            assertThat(project.allowUnverified()).isFalse();
            RepositorySpec joined = WorkspaceMerge.joinRepositories(
                            List.of(at("project", 0, project), at("config.toml", USER, yes)))
                    .getFirst();
            boolean explicit = !root.withheld().isEmpty();
            assertThat(joined.allowUnverified()).isEqualTo(!explicit);
            assertThat(joined.optional()).isEqualTo(!explicit);
            assertThat(joined.withheld().isEmpty()).isEqualTo(!explicit);
        }
    }

    @Test
    void a_login_in_the_url_does_not_make_another_repository() {
        RepositorySpec joined = WorkspaceMerge.joinRepositories(List.of(
                        at("jk.toml", 0, corp("https://me@corp.example/m2")),
                        at("config.toml", USER, corp("https://corp.example/m2/"))))
                .getFirst();
        assertThat(joined.url().getHost()).isEqualTo("corp.example");
    }

    @Test
    void releases_alone_and_snapshots_alone_are_refused_naming_both_manifests() {
        RepositorySpec corp = corp("https://corp.example/m2");
        assertThatThrownBy(() -> WorkspaceMerge.joinRepositories(List.of(
                        at("ws/jk.toml", 0, corp.withPolicy(true, false)),
                        at("ws/lib/jk.toml", 2, corp.withPolicy(false, true)))))
                .hasMessage("[java.repositories] corp is for releases alone in ws/jk.toml and for snapshots alone in"
                        + " ws/lib/jk.toml; use two names");
    }

    @Test
    void merge_combines_module_deps_into_root() {
        JkBuild root = newProject("root", Map.of(Scope.MAIN, List.of(dep("a", "com.foo:a", "1.0"))));
        JkBuild moduleA = newProject("a", Map.of(Scope.MAIN, List.of(dep("b", "com.foo:b", "2.0"))));
        JkBuild moduleB = newProject(
                "b", Map.of(Scope.TEST, List.of(dep("junit-jupiter", "org.junit.jupiter:junit-jupiter", "6.1.0"))));

        JkBuild merged = WorkspaceMerge.merge(root, List.of(moduleA, moduleB));

        assertThat(merged.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactlyInAnyOrder("com.foo:a", "com.foo:b");
        assertThat(merged.dependencies().of(Scope.TEST))
                .extracting(Dependency::module)
                .containsExactly("org.junit.jupiter:junit-jupiter");
    }

    @Test
    void root_declaration_wins_on_module_conflict() {
        JkBuild root = newProject("root", Map.of(Scope.MAIN, List.of(dep("bar", "com.foo:bar", "3.0"))));
        JkBuild module = newProject("module", Map.of(Scope.MAIN, List.of(dep("bar", "com.foo:bar", "1.0"))));

        JkBuild merged = WorkspaceMerge.merge(root, List.of(module));
        Dependency surviving = merged.dependencies().of(Scope.MAIN).getFirst();
        assertThat(surviving.version().raw()).isEqualTo("3.0");
    }

    @Test
    void merge_carries_the_roots_resolve_policies() {
        JkBuild root =
                workspaceRoot("jk", List.of("a")).withBuild(BuildBlock.EMPTY.withPlatformPolicy(PlatformPolicy.FLOOR));
        JkBuild module = newProject("a", Map.of(Scope.MAIN, List.of(dep("b", "com.foo:b", "2.0"))));

        JkBuild merged = WorkspaceMerge.merge(root, List.of(module));

        assertThat(merged.build().platformPolicy()).isEqualTo(PlatformPolicy.FLOOR);
    }

    @Test
    void empty_modules_returns_root_unchanged() {
        JkBuild root = newProject("root", Map.of());
        assertThat(WorkspaceMerge.merge(root, List.of())).isSameAs(root);
    }

    @Test
    void workspace_dep_resolves_against_sibling_artifact() {
        // Module dep `jk-core.workspace = true` materializes as a placeholder
        // module `workspace:jk-core`; the merge step rewrites it to the
        // sibling's actual coord (and then dedupes since it's internal).
        JkBuild root = workspaceRoot("jk", List.of("jk-core", "jk-cli"));
        JkBuild core = newProject("jk-core", Map.of());
        JkBuild cli = newProject("jk-cli", Map.of(Scope.MAIN, List.of(workspacePlaceholder("jk-core"))));

        JkBuild merged = WorkspaceMerge.merge(root, List.of(core, cli));

        // The placeholder gets rewritten to cc.jumpkick:jk-core, which is
        // then dropped as workspace-internal.
        assertThat(merged.dependencies().of(Scope.MAIN)).isEmpty();
    }

    /**
     * A member folded with no sibling still takes the root's catalog pin: jkd plans {@code jk build
     * -m guava} with guava alone, and its {@code error_prone_annotations.workspace = true} was left a
     * {@code workspace:} reference no repository has.
     */
    @Test
    void a_module_alone_takes_the_catalogs_pin() {
        Workspace.WorkspaceDependency annotations = new Workspace.WorkspaceDependency(
                "com.google.errorprone", "error_prone_annotations", VersionSelector.parse("2.41.0"), null, List.of());
        JkBuild root = JkBuild.builder(new Project("com.google.guava", "guava-parent", "1", 0))
                .workspace(new Workspace(List.of("guava"), Map.of("error_prone_annotations", annotations)))
                .build();
        JkBuild guava =
                newProject("guava", Map.of(Scope.MAIN, List.of(workspacePlaceholder("error_prone_annotations"))));

        Dependency pinned = WorkspaceMerge.applyToModule(root, guava, List.of())
                .dependencies()
                .of(Scope.MAIN)
                .getFirst();
        assertThat(pinned.module()).isEqualTo("com.google.errorprone:error_prone_annotations");
        assertThat(pinned.version().raw()).isEqualTo("2.41.0");
    }

    /** The shared entry's exclusions come first, the edge's own after, each once. */
    @Test
    void a_shared_dependencys_own_exclusions_join_the_edges() {
        Workspace.WorkspaceDependency guavaDep = new Workspace.WorkspaceDependency(
                "com.google.guava",
                "guava",
                VersionSelector.parse("33.4.8-jre"),
                null,
                List.of("com.google.errorprone:*", "com.google.guava:listenablefuture"));
        JkBuild root = JkBuild.builder(new Project("cc.jumpkick", "jk", "0.1.0", 0))
                .workspace(new Workspace(List.of("jk-cli"), Map.of("guava", guavaDep)))
                .build();
        JkBuild cli = newProject(
                "jk-cli",
                Map.of(
                        Scope.MAIN,
                        List.of(workspacePlaceholder("guava")
                                .withExclusions(
                                        List.of("com.google.guava:listenablefuture", "org.checkerframework:*")))));
        JkBuild merged = WorkspaceMerge.merge(root, List.of(cli));

        Dependency guava = merged.dependencies().of(Scope.MAIN).getFirst();
        assertThat(guava.exclusions())
                .containsExactly(
                        "com.google.errorprone:*", "com.google.guava:listenablefuture", "org.checkerframework:*");
    }

    @Test
    void a_workspace_edge_keeps_its_exclusions_when_it_resolves_to_a_shared_dependency() {
        Workspace.WorkspaceDependency guavaDep = new Workspace.WorkspaceDependency(
                "com.google.guava", "guava", VersionSelector.parse("33.4.8-jre"), null);
        JkBuild root = JkBuild.builder(new Project("cc.jumpkick", "jk", "0.1.0", 0))
                .workspace(new Workspace(List.of("jk-cli"), Map.of("guava", guavaDep)))
                .build();
        JkBuild cli = newProject(
                "jk-cli",
                Map.of(
                        Scope.MAIN,
                        List.of(workspacePlaceholder("guava")
                                .withExclusions(List.of("com.google.guava:listenablefuture")))));
        JkBuild merged = WorkspaceMerge.merge(root, List.of(cli));

        Dependency guava = merged.dependencies().of(Scope.MAIN).getFirst();
        assertThat(guava.module()).isEqualTo("com.google.guava:guava");
        assertThat(guava.exclusions()).containsExactly("com.google.guava:listenablefuture");
    }

    @Test
    void workspace_dep_resolves_against_workspace_dependencies_when_no_sibling() {
        Workspace.WorkspaceDependency wsDep = new Workspace.WorkspaceDependency(
                "org.junit.jupiter", "junit-jupiter", VersionSelector.parse("6.1.0"), null);
        JkBuild root = JkBuild.builder(new Project("cc.jumpkick", "jk", "0.1.0", 0))
                .workspace(new Workspace(List.of("core"), Map.of("junit-jupiter", wsDep)))
                .build();

        JkBuild core = newProject("jk-core", Map.of(Scope.TEST, List.of(workspacePlaceholder("junit-jupiter"))));

        JkBuild merged = WorkspaceMerge.merge(root, List.of(core));

        var testDeps = merged.dependencies().of(Scope.TEST);
        assertThat(testDeps).hasSize(1);
        assertThat(testDeps.getFirst().library()).isEqualTo("junit-jupiter");
        assertThat(testDeps.getFirst().module()).isEqualTo("org.junit.jupiter:junit-jupiter");
    }

    /** Two siblings named `edqs`; the edge's group picks one, and the other's externals stay out. */
    @Test
    void group_qualified_workspace_dep_resolves_to_the_member_with_that_group() {
        JkBuild root = workspaceRoot("tb", List.of("common/edqs", "edqs", "application"));
        JkBuild commonEdqs = new JkBuild(
                new Project("cc.jumpkick.common", "edqs", "0.1.0", 0),
                new JkBuild.Dependencies(new EnumMap<>(Map.of(Scope.MAIN, List.of(dep("a", "com.foo:a", "1.0"))))));
        JkBuild edqs = newProject("edqs", Map.of(Scope.MAIN, List.of(dep("b", "com.foo:b", "2.0"))));
        JkBuild application = newProject(
                "application", Map.of(Scope.MAIN, List.of(Dependency.workspace("edqs", "cc.jumpkick.common"))));

        JkBuild resolved = WorkspaceMerge.resolveSiblingCoordinates(root, application, List.of(commonEdqs, edqs));
        assertThat(resolved.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactly("cc.jumpkick.common:edqs");

        JkBuild folded = WorkspaceMerge.applyToModule(root, application, List.of(commonEdqs, edqs));
        assertThat(folded.dependencies().of(Scope.MAIN))
                .as("only the chosen member's externals fold in")
                .extracting(Dependency::module)
                .containsExactly("com.foo:a");

        JkBuild merged = WorkspaceMerge.merge(root, List.of(commonEdqs, edqs, application));
        assertThat(merged.dependencies().of(Scope.MAIN))
                .as("the one-manifest lock fold resolves the qualified edge too")
                .extracting(Dependency::module)
                .containsExactlyInAnyOrder("com.foo:a", "com.foo:b");
    }

    @Test
    void group_qualified_workspace_dep_to_an_absent_group_throws() {
        JkBuild root = workspaceRoot("tb", List.of("edqs", "application"));
        JkBuild edqs = newProject("edqs", Map.of());
        JkBuild application =
                newProject("application", Map.of(Scope.MAIN, List.of(Dependency.workspace("edqs", "org.elsewhere"))));

        assertThatThrownBy(() -> WorkspaceMerge.merge(root, List.of(edqs, application)))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("org.elsewhere:edqs");
    }

    @Test
    void unresolved_workspace_dep_throws() {
        JkBuild root = workspaceRoot("jk", List.of("core"));
        JkBuild core = newProject("jk-core", Map.of(Scope.MAIN, List.of(workspacePlaceholder("does-not-exist"))));

        assertThatThrownBy(() -> WorkspaceMerge.merge(root, List.of(core)))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("does-not-exist");
    }

    @Test
    void merge_keeps_jar_and_test_jar_of_same_ga_as_distinct_rows() {
        // LockOrchestrator roots per packageKey(): the main jar and the test-jar of one GA
        // are different packages. The workspace union feeding it
        // must not collapse them to first-seen-wins on bare GA.
        Dependency plain = dep("helpers", "com.acme:helpers", "1.2.3");
        Dependency testsKind = dep("helpers-tests", "com.acme:helpers", "1.2.3").withKind(DependencyKind.TESTS);
        JkBuild root = newProject("root", Map.of());
        JkBuild moduleA = newProject("a", Map.of(Scope.TEST, List.of(plain)));
        JkBuild moduleB = newProject("b", Map.of(Scope.TEST, List.of(testsKind)));

        JkBuild merged = WorkspaceMerge.merge(root, List.of(moduleA, moduleB));

        assertThat(merged.dependencies().of(Scope.TEST))
                .extracting(Dependency::packageKey)
                .containsExactlyInAnyOrder("com.acme:helpers:jar:", "com.acme:helpers:jar:tests");
    }

    @Test
    void merge_still_dedupes_same_package_across_modules() {
        Dependency inA = dep("helpers", "com.acme:helpers", "1.2.3").withKind(DependencyKind.TESTS);
        Dependency inB = dep("helpers", "com.acme:helpers", "1.2.3").withKind(DependencyKind.TESTS);
        JkBuild root = newProject("root", Map.of());
        JkBuild moduleA = newProject("a", Map.of(Scope.TEST, List.of(inA)));
        JkBuild moduleB = newProject("b", Map.of(Scope.TEST, List.of(inB)));

        JkBuild merged = WorkspaceMerge.merge(root, List.of(moduleA, moduleB));

        assertThat(merged.dependencies().of(Scope.TEST)).hasSize(1);
    }

    @Test
    void resolve_sibling_coordinates_preserves_tests_kind() {
        // applyToModule drops sibling edges (lock path). resolveSiblingCoordinates keeps them
        // (publish/POM path) and must retain kind so test-jar edges survive rewrite.
        JkBuild root = workspaceRoot("jk", List.of("lib", "app"));
        JkBuild lib = newProject("lib", Map.of());
        Dependency testsEdge = workspacePlaceholder("lib").withKind(DependencyKind.TESTS);
        JkBuild app = newProject(
                "app",
                Map.of(
                        Scope.MAIN, List.of(workspacePlaceholder("lib")),
                        Scope.TEST, List.of(testsEdge)));

        JkBuild rewritten = WorkspaceMerge.resolveSiblingCoordinates(root, app, List.of(lib, app));
        assertThat(rewritten.dependencies().of(Scope.TEST))
                .anyMatch(d -> d.isTestsKind() && d.module().equals("cc.jumpkick:lib"));
        assertThat(rewritten.dependencies().of(Scope.MAIN))
                .filteredOn(d -> d.module().equals("cc.jumpkick:lib"))
                .allMatch(d -> d.kind() == DependencyKind.MAIN);
    }

    @Test
    void resolve_sibling_coordinates_reads_no_sibling_for_a_module_naming_none() {
        JkBuild root = workspaceRoot("jk", List.of("lib", "app"));
        JkBuild app = newProject("app", Map.of(Scope.MAIN, List.of(dep("a", "com.foo:a", "1.0"))));
        Collection<JkBuild> unreadable = new AbstractCollection<>() {
            @Override
            public Iterator<JkBuild> iterator() {
                throw new AssertionError("the sibling list was indexed");
            }

            @Override
            public int size() {
                throw new AssertionError("the sibling list was indexed");
            }
        };

        assertThat(WorkspaceMerge.resolveSiblingCoordinates(root, app, unreadable))
                .isSameAs(app);
    }

    @Test
    void resolve_sibling_coordinates_preserves_fixtures_flag() {
        JkBuild root = workspaceRoot("jk", List.of("lib", "app"));
        JkBuild lib = newProject("lib", Map.of());
        Dependency fixturesEdge = workspacePlaceholder("lib").withFixtures(true);
        JkBuild app = newProject(
                "app",
                Map.of(
                        Scope.MAIN, List.of(workspacePlaceholder("lib")),
                        Scope.TEST, List.of(fixturesEdge)));

        JkBuild rewritten = WorkspaceMerge.resolveSiblingCoordinates(root, app, List.of(lib, app));
        assertThat(rewritten.dependencies().of(Scope.TEST))
                .anyMatch(d -> d.isFixtures() && d.module().equals("cc.jumpkick:lib"));
    }

    /**
     * An optional workspace edge stays optional once the sibling is resolved to its coordinate:
     * a {@code [java.features]} list that names its handle still finds an optional dependency to
     * activate, in the tree as in the member's own solve.
     */
    @Test
    void resolve_sibling_coordinates_preserves_the_optional_flag() {
        JkBuild root = workspaceRoot("jk", List.of("lib", "app"));
        JkBuild lib = newProject("lib", Map.of());
        Dependency gated = workspacePlaceholder("lib").withOptional(true);
        Dependency gatedTests = workspacePlaceholder("lib")
                .withLibrary("lib-tests")
                .withKind(DependencyKind.TESTS)
                .withOptional(true);
        JkBuild app = newProject("app", Map.of(Scope.TEST, List.of(gated, gatedTests)));

        JkBuild rewritten = WorkspaceMerge.resolveSiblingCoordinates(root, app, List.of(lib, app));
        assertThat(rewritten.dependencies().of(Scope.TEST))
                .extracting(Dependency::library, Dependency::module, Dependency::optional, Dependency::isTestsKind)
                .containsExactly(
                        tuple("lib", "cc.jumpkick:lib", true, false),
                        tuple("lib-tests", "cc.jumpkick:lib", true, true));
    }

    @Test
    void variants_survive_apply_to_module_and_union_into_lock_scopes() {
        // A flavored module: its [java.variants] block must ride through the merge (the finding-5
        // class of bug), and lock scopes must see the UNION of every value's dep overlays —
        // the module's own AND its siblings' (variant-only externals fold transitively).
        Variants variants = new Variants(List.of(new Variants.Dimension(
                "contentType",
                null,
                Map.of(
                        "demo",
                                new Variants.Value(
                                        List.of("src/demo/java"),
                                        Map.of(Scope.MAIN, List.of(dep("demo-only", "com.foo:demo-only", "1.0"))),
                                        Map.of()),
                        "prod",
                                new Variants.Value(
                                        List.of(),
                                        Map.of(Scope.MAIN, List.of(dep("prod-only", "com.foo:prod-only", "1.0"))),
                                        Map.of())))));
        JkBuild root = workspaceRoot("jk", List.of("app", "network"));
        JkBuild network = JkBuild.builder(new Project("cc.jumpkick", "network", "0.1.0", 0))
                .variants(variants)
                .build();
        JkBuild app = newProject("app", Map.of(Scope.MAIN, List.of(workspacePlaceholder("network"))));

        JkBuild networkScope = WorkspaceMerge.applyToModule(root, network, List.of(app, network));
        assertThat(networkScope.variants().dimension("contentType")).isPresent();
        assertThat(networkScope.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactlyInAnyOrder("com.foo:demo-only", "com.foo:prod-only");

        // The app's lock scope folds the sibling's variant-only externals transitively.
        JkBuild appScope = WorkspaceMerge.applyToModule(root, app, List.of(app, network));
        assertThat(appScope.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .contains("com.foo:demo-only", "com.foo:prod-only");

        // The merged-root lock (PRD §13.2) sees the union too.
        JkBuild merged = WorkspaceMerge.merge(root, List.of(app, network));
        assertThat(merged.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactlyInAnyOrder("com.foo:demo-only", "com.foo:prod-only");
    }

    // --- helpers -----------------------------------------------------------

    @Test
    void a_members_repositories_join_the_workspaces_keyed_by_id() {
        RepositorySpec central = new RepositorySpec("central", URI.create("https://repo.example/central/"));
        RepositorySpec jitpack = new RepositorySpec("jitpack", URI.create("https://jitpack.example/"));
        RepositorySpec confluent =
                new RepositorySpec("confluent", URI.create("https://packages.confluent.example/maven/"));
        JkBuild root = JkBuild.builder(new Project("cc.jumpkick", "root", "0.1.0", 0))
                .workspace(new Workspace(List.of("a", "b")))
                .repositories(List.of(central))
                .build();
        JkBuild a = JkBuild.builder(new Project("cc.jumpkick", "a", "0.1.0", 0))
                .repositories(List.of(jitpack, central))
                .build();
        JkBuild b = JkBuild.builder(new Project("cc.jumpkick", "b", "0.1.0", 0))
                .repositories(List.of(confluent, jitpack))
                .build();

        JkBuild merged = WorkspaceMerge.merge(root, List.of(a, b));

        assertThat(merged.repositories()).containsExactly(central, jitpack, confluent);
    }

    /** Scheme and host case and an explicit default port do not make a second repository of one origin. */
    @Test
    void one_repository_spelled_with_host_case_or_its_default_port_is_one_repository() {
        RepositorySpec plain = new RepositorySpec("confluent", URI.create("https://packages.confluent.example/maven/"));
        RepositorySpec loud =
                new RepositorySpec("confluent", URI.create("HTTPS://Packages.Confluent.example:443/maven"));
        JkBuild root = JkBuild.builder(new Project("cc.jumpkick", "root", "0.1.0", 0))
                .workspace(new Workspace(List.of("a", "b")))
                .build();
        JkBuild a = JkBuild.builder(new Project("cc.jumpkick", "a", "0.1.0", 0))
                .repositories(List.of(plain))
                .build();
        JkBuild b = JkBuild.builder(new Project("cc.jumpkick", "b", "0.1.0", 0))
                .repositories(List.of(loud))
                .build();

        assertThat(WorkspaceMerge.merge(root, List.of(a, b)).repositories()).containsExactly(plain);
    }

    @Test
    void one_repository_spelled_with_and_without_its_trailing_slash_is_one_repository() {
        RepositorySpec bare = new RepositorySpec("confluent", URI.create("https://packages.confluent.example/maven"));
        RepositorySpec slashed =
                new RepositorySpec("confluent", URI.create("https://packages.confluent.example/maven/"));
        JkBuild root = JkBuild.builder(new Project("cc.jumpkick", "root", "0.1.0", 0))
                .workspace(new Workspace(List.of("a", "b")))
                .build();
        JkBuild a = JkBuild.builder(new Project("cc.jumpkick", "a", "0.1.0", 0))
                .repositories(List.of(bare))
                .build();
        JkBuild b = JkBuild.builder(new Project("cc.jumpkick", "b", "0.1.0", 0))
                .repositories(List.of(slashed))
                .build();

        JkBuild merged = WorkspaceMerge.merge(root, List.of(a, b));

        assertThat(merged.repositories())
                .as("the first spelling stands for both")
                .containsExactly(bare);
    }

    @Test
    void one_repository_id_at_two_urls_is_refused_naming_both_modules() {
        JkBuild root = JkBuild.builder(new Project("cc.jumpkick", "root", "0.1.0", 0))
                .workspace(new Workspace(List.of("a", "b")))
                .build();
        JkBuild a = JkBuild.builder(new Project("cc.jumpkick", "a", "0.1.0", 0))
                .repositories(List.of(new RepositorySpec("mirror", URI.create("https://one.example/m2/"))))
                .build();
        JkBuild b = JkBuild.builder(new Project("cc.jumpkick", "b", "0.1.0", 0))
                .repositories(List.of(new RepositorySpec("mirror", URI.create("https://two.example/m2/"))))
                .build();

        assertThatThrownBy(() -> WorkspaceMerge.merge(root, List.of(a, b)))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("[java.repositories] mirror")
                .hasMessageContaining("cc.jumpkick:a")
                .hasMessageContaining("https://one.example/m2/")
                .hasMessageContaining("cc.jumpkick:b")
                .hasMessageContaining("https://two.example/m2/");
    }

    /**
     * A sibling's {@code optional = true} dependency is the sibling's own, as a published POM's
     * optional edge is: the consumer's lock manifest folds the sibling's other main dependencies
     * and leaves that one out.
     */
    @Test
    void a_siblings_optional_dependency_does_not_fold_into_its_consumer() {
        JkBuild root = workspaceRoot("ws", List.of("lib", "app"));
        JkBuild lib = newProject(
                "lib",
                Map.of(
                        Scope.MAIN,
                        List.of(
                                dep("core", "com.foo:core", "1.0"),
                                dep("mysql", "com.foo:mysql", "1.0").withOptional(true))));
        JkBuild app = newProject("app", Map.of(Scope.MAIN, List.of(workspacePlaceholder("lib"))));

        JkBuild scope = WorkspaceMerge.applyToModule(root, app, List.of(lib, app));

        assertThat(scope.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactly("com.foo:core");
    }

    /**
     * The merged manifest carries a member's optional dependency the way the member reads it: one
     * no feature of the member names is the member's own root; one a feature names rides only when
     * the member's default features activate it, and arrives as a plain root either way.
     */
    @Test
    void a_members_optional_dependency_joins_the_merge_as_the_member_reads_it() {
        JkBuild root = workspaceRoot("ws", List.of("plain", "gated", "on"));
        Dependency mysql = dep("mysql", "com.foo:mysql", "1.0").withOptional(true);
        JkBuild plain = newProject("plain", Map.of(Scope.MAIN, List.of(mysql)));
        Dependency pg = dep("pg", "com.foo:pg", "1.0").withOptional(true);
        JkBuild gated = JkBuild.builder(new Project("cc.jumpkick", "gated", "0.1.0", 0))
                .dependencies(new JkBuild.Dependencies(Map.of(Scope.MAIN, List.of(pg))))
                .features(new Features(Map.of("db", new Feature("db", List.of("pg"), List.of())), List.of()))
                .build();
        Dependency redis = dep("redis", "com.foo:redis", "1.0").withOptional(true);
        JkBuild on = JkBuild.builder(new Project("cc.jumpkick", "on", "0.1.0", 0))
                .dependencies(new JkBuild.Dependencies(Map.of(Scope.MAIN, List.of(redis))))
                .features(new Features(
                        Map.of("cache", new Feature("cache", List.of("redis"), List.of())), List.of("cache")))
                .build();

        JkBuild merged = WorkspaceMerge.merge(root, List.of(plain, gated, on));

        assertThat(merged.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module, Dependency::optional)
                .containsExactly(tuple("com.foo:mysql", false), tuple("com.foo:redis", false));
    }

    /**
     * A feature selection reaches each member whose {@code [java.features]} declares the name: its
     * dependencies join the merge, the defaults it turns off leave it, and a member that lacks the
     * name is read as it was.
     */
    @Test
    void a_requested_feature_joins_the_merge_for_the_members_that_declare_it() {
        JkBuild root = workspaceRoot("ws", List.of("gated", "on"));
        Dependency pg = dep("pg", "com.foo:pg", "1.0").withOptional(true);
        JkBuild gated = JkBuild.builder(new Project("cc.jumpkick", "gated", "0.1.0", 0))
                .dependencies(new JkBuild.Dependencies(Map.of(Scope.MAIN, List.of(pg))))
                .features(new Features(Map.of("db", new Feature("db", List.of("pg"), List.of())), List.of()))
                .build();
        Dependency redis = dep("redis", "com.foo:redis", "1.0").withOptional(true);
        JkBuild on = JkBuild.builder(new Project("cc.jumpkick", "on", "0.1.0", 0))
                .dependencies(new JkBuild.Dependencies(Map.of(Scope.MAIN, List.of(redis))))
                .features(new Features(
                        Map.of("cache", new Feature("cache", List.of("redis"), List.of())), List.of("cache")))
                .build();

        JkBuild withDb = WorkspaceMerge.merge(root, List.of(gated, on), new FeatureSelection(List.of("db"), true));
        assertThat(withDb.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactly("com.foo:pg", "com.foo:redis");

        JkBuild noDefaults = WorkspaceMerge.merge(root, List.of(gated, on), new FeatureSelection(List.of(), false));
        assertThat(noDefaults.dependencies().of(Scope.MAIN)).isEmpty();
    }

    /**
     * The BOMs a member's lock folds from the root and from the siblings it depends on arrive as
     * coordinates: a sibling's {@code workspace = true} BOM reads the root's {@code
     * [workspace.java.dependencies]} entry, and a root BOM entry naming a member is no BOM and is left
     * out, as the merged manifest leaves it out.
     */
    @Test
    void a_members_platform_table_reads_workspace_boms_as_coordinates() {
        Workspace.WorkspaceDependency bom =
                new Workspace.WorkspaceDependency("org.example", "the-bom", VersionSelector.parse("1.0"), null);
        JkBuild root = JkBuild.builder(new Project("cc.jumpkick", "ws", "0.1.0", 0))
                .dependencies(new JkBuild.Dependencies(
                        new EnumMap<>(Map.of(Scope.PLATFORM, List.of(workspacePlaceholder("versions"))))))
                .workspace(new Workspace(List.of("versions", "lib", "app"), Map.of("the-bom", bom)))
                .build();
        JkBuild versions = newProject("versions", Map.of());
        JkBuild lib = newProject("lib", Map.of(Scope.PLATFORM, List.of(workspacePlaceholder("the-bom"))));
        JkBuild app = newProject("app", Map.of(Scope.MAIN, List.of(workspacePlaceholder("lib"))));

        JkBuild scope = WorkspaceMerge.applyToModule(root, app, List.of(versions, lib, app));

        assertThat(scope.dependencies().of(Scope.PLATFORM))
                .extracting(Dependency::module)
                .containsExactly("org.example:the-bom");
    }

    /**
     * A sibling only the member's tests depend on folds into the member's test scope, and so does a
     * sibling that one exports or depends on: none of it is on the member's main graph.
     */
    @Test
    void a_sibling_only_tests_reach_folds_into_the_test_scope_down_its_export_chain() {
        JkBuild root = workspaceRoot("ws", List.of("base", "fixtures", "app"));
        JkBuild base = newProject("base", Map.of(Scope.MAIN, List.of(dep("xz", "org.tukaani:xz", "1.12"))));
        JkBuild fixtures = newProject(
                "fixtures",
                Map.of(
                        Scope.EXPORT, List.of(workspacePlaceholder("base")),
                        Scope.MAIN, List.of(dep("jgit", "org.eclipse.jgit:org.eclipse.jgit", "7.8.0"))));
        JkBuild app = newProject(
                "app",
                Map.of(
                        Scope.MAIN, List.of(dep("guava", "com.google.guava:guava", "33.0")),
                        Scope.TEST, List.of(workspacePlaceholder("fixtures"))));

        JkBuild scope = WorkspaceMerge.applyToModule(root, app, List.of(base, fixtures, app));

        assertThat(scope.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactly("com.google.guava:guava");
        assertThat(scope.dependencies().of(Scope.TEST))
                .extracting(Dependency::module)
                .containsExactly("org.eclipse.jgit:org.eclipse.jgit", "org.tukaani:xz");
    }

    /**
     * A sibling the tests name directly that main code also reaches, through another sibling, is
     * main's: its dependencies fold into main and nowhere else.
     */
    @Test
    void a_sibling_main_reaches_through_another_sibling_folds_into_main_though_tests_name_it() {
        JkBuild root = workspaceRoot("ws", List.of("util", "core", "app"));
        JkBuild util = newProject("util", Map.of(Scope.MAIN, List.of(dep("xz", "org.tukaani:xz", "1.12"))));
        JkBuild core = newProject("core", Map.of(Scope.MAIN, List.of(workspacePlaceholder("util"))));
        JkBuild app = newProject(
                "app",
                Map.of(
                        Scope.MAIN, List.of(workspacePlaceholder("core")),
                        Scope.TEST, List.of(workspacePlaceholder("util"))));

        JkBuild scope = WorkspaceMerge.applyToModule(root, app, List.of(util, core, app));

        assertThat(scope.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactly("org.tukaani:xz");
        assertThat(scope.dependencies().of(Scope.TEST)).isEmpty();
    }

    /**
     * A test-only sibling's dependency the member already has on its test classpath is not folded
     * again, and one the member declares only in a processor table still folds into test; a sibling
     * a processor table names folds into main, as the processor path reads it off the main rows.
     */
    @Test
    void a_test_only_siblings_dependency_already_on_the_test_classpath_is_not_folded_twice() {
        JkBuild root = workspaceRoot("ws", List.of("fixtures", "proc", "app"));
        JkBuild fixtures = newProject(
                "fixtures",
                Map.of(
                        Scope.MAIN,
                        List.of(
                                dep("guava", "com.google.guava:guava", "33.0"),
                                dep("junit", "org.junit.jupiter:junit-jupiter", "6.0"),
                                dep("xz", "org.tukaani:xz", "1.12"))));
        JkBuild proc =
                newProject("proc", Map.of(Scope.MAIN, List.of(dep("javapoet", "com.squareup:javapoet", "1.13.0"))));
        JkBuild app = newProject(
                "app",
                Map.of(
                        Scope.PROVIDED,
                        List.of(dep("guava", "com.google.guava:guava", "33.0")),
                        Scope.TEST,
                        List.of(
                                workspacePlaceholder("fixtures"),
                                dep("junit", "org.junit.jupiter:junit-jupiter", "6.0")),
                        Scope.PROCESSOR,
                        List.of(workspacePlaceholder("proc"), dep("xz", "org.tukaani:xz", "1.12"))));

        JkBuild scope = WorkspaceMerge.applyToModule(root, app, List.of(fixtures, proc, app));

        assertThat(scope.dependencies().of(Scope.TEST))
                .extracting(Dependency::module)
                .containsExactly("org.junit.jupiter:junit-jupiter", "org.tukaani:xz");
        assertThat(scope.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactly("com.squareup:javapoet");
    }

    /**
     * A sibling's dependencies reach the member that depends on it by scope, as Maven folds them:
     * main and export on the member's main, runtime on its runtime (never its compile), a sibling
     * reached only through a runtime edge wholly on its runtime, all of them on the test classpath of
     * a member whose tests alone reach the sibling; a sibling's provided, optional, test and dev
     * dependencies stay its own. hotel-reservations' rest lost service's PostgreSQL driver here.
     */
    @Test
    void a_siblings_dependencies_reach_the_member_by_scope() {
        JkBuild root = workspaceRoot("ws", List.of("service", "store", "rest", "probe"));
        JkBuild store = newProject("store", Map.of(Scope.MAIN, List.of(dep("pool", "com.zaxxer:HikariCP", "7.0.2"))));
        JkBuild service = newProject(
                "service",
                Map.of(
                        Scope.MAIN, List.of(dep("jooq", "org.jooq:jooq", "3.21.9")),
                        Scope.EXPORT, List.of(dep("api", "com.foo:api", "1.0")),
                        Scope.RUNTIME,
                                List.of(
                                        dep("postgresql", "org.postgresql:postgresql", "42.7.14"),
                                        workspacePlaceholder("store")),
                        Scope.PROVIDED, List.of(dep("servlet", "jakarta.servlet:jakarta.servlet-api", "6.1.0")),
                        Scope.TEST, List.of(dep("junit", "org.junit.jupiter:junit-jupiter", "6.1.3")),
                        Scope.DEV, List.of(dep("devtools", "org.springframework.boot:spring-boot-devtools", "4.1.2"))));
        service = service.withDependencyScopes(Map.of(
                Scope.MAIN,
                        List.of(
                                dep("jooq", "org.jooq:jooq", "3.21.9"),
                                dep("opt", "com.foo:opt", "1.0").withOptional(true)),
                Scope.EXPORT, service.dependencies().of(Scope.EXPORT),
                Scope.RUNTIME, service.dependencies().of(Scope.RUNTIME),
                Scope.PROVIDED, service.dependencies().of(Scope.PROVIDED),
                Scope.TEST, service.dependencies().of(Scope.TEST),
                Scope.DEV, service.dependencies().of(Scope.DEV)));
        JkBuild rest = newProject("rest", Map.of(Scope.MAIN, List.of(workspacePlaceholder("service"))));
        JkBuild probe = newProject("probe", Map.of(Scope.TEST, List.of(workspacePlaceholder("service"))));
        List<JkBuild> all = List.of(service, store, rest, probe);

        JkBuild r = WorkspaceMerge.applyToModuleCarrying(root, rest, all).manifest();
        assertThat(r.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactlyInAnyOrder("org.jooq:jooq", "com.foo:api");
        assertThat(r.dependencies().of(Scope.RUNTIME))
                .extracting(Dependency::module)
                .containsExactlyInAnyOrder("org.postgresql:postgresql", "com.zaxxer:HikariCP");
        assertThat(r.dependencies().of(Scope.TEST)).isEmpty();
        assertThat(r.dependencies().of(Scope.PROVIDED)).isEmpty();
        assertThat(r.dependencies().of(Scope.DEV)).isEmpty();

        JkBuild p = WorkspaceMerge.applyToModuleCarrying(root, probe, all).manifest();
        assertThat(p.dependencies().of(Scope.TEST))
                .extracting(Dependency::module)
                .containsExactlyInAnyOrder(
                        "org.jooq:jooq", "com.foo:api", "org.postgresql:postgresql", "com.zaxxer:HikariCP");
        assertThat(p.dependencies().of(Scope.MAIN)).isEmpty();
        assertThat(p.dependencies().of(Scope.RUNTIME)).isEmpty();
    }

    /**
     * What a provided sibling brings is provided in the member that names it, its runtime externals
     * too, as Maven folds them, and is not a consumer of that member's at all. A package that also
     * comes through a main sibling is main; one a runtime edge brings as well is in both scopes,
     * since neither class path holds the other's.
     */
    @Test
    void a_provided_siblings_dependencies_are_provided_and_stay_with_the_member() {
        JkBuild root = workspaceRoot("ws", List.of("lib", "base", "both", "late", "mid", "app"));
        JkBuild base = newProject("base", Map.of(Scope.MAIN, List.of(dep("asm", "org.ow2.asm:asm", "9.9"))));
        JkBuild lib = newProject(
                "lib",
                Map.of(
                        Scope.MAIN,
                                List.of(
                                        dep("slf4j", "org.slf4j:slf4j-api", "2.0.18"),
                                        dep("shared", "com.foo:shared", "1.0"),
                                        workspacePlaceholder("base")),
                        Scope.RUNTIME, List.of(dep("driver", "com.foo:driver", "1.0"))));
        JkBuild both = newProject("both", Map.of(Scope.MAIN, List.of(dep("shared", "com.foo:shared", "1.0"))));
        JkBuild mid = newProject(
                "mid",
                Map.of(
                        Scope.PROVIDED, List.of(workspacePlaceholder("lib")),
                        Scope.MAIN, List.of(workspacePlaceholder("both"))));
        JkBuild late = newProject(
                "late",
                Map.of(
                        Scope.PROVIDED, List.of(workspacePlaceholder("base")),
                        Scope.RUNTIME, List.of(workspacePlaceholder("base"))));
        JkBuild app = newProject("app", Map.of(Scope.MAIN, List.of(workspacePlaceholder("mid"))));
        List<JkBuild> all = List.of(lib, base, both, late, mid, app);

        JkBuild m = WorkspaceMerge.applyToModule(root, mid, all);
        assertThat(m.dependencies().of(Scope.PROVIDED))
                .extracting(Dependency::module)
                .containsExactlyInAnyOrder("org.slf4j:slf4j-api", "org.ow2.asm:asm", "com.foo:driver");
        assertThat(m.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactly("com.foo:shared");
        assertThat(m.dependencies().of(Scope.RUNTIME)).isEmpty();

        JkBuild a = WorkspaceMerge.applyToModule(root, app, all);
        assertThat(a.dependencies().byScope().values().stream().flatMap(List::stream))
                .extracting(Dependency::module)
                .containsExactly("com.foo:shared");

        JkBuild l = WorkspaceMerge.applyToModule(root, late, all);
        for (Scope scope : List.of(Scope.PROVIDED, Scope.RUNTIME)) {
            assertThat(l.dependencies().of(scope))
                    .as(scope.toString())
                    .extracting(Dependency::module)
                    .containsExactly("org.ow2.asm:asm");
        }
    }

    /**
     * What a sibling of a table brings is locked in that table's scope, its runtime externals too, and
     * a development or test sibling's is no consumer's. One that main brings as well is main's alone.
     */
    @ParameterizedTest
    @EnumSource(
            value = Scope.class,
            names = {"RUNTIME", "DEV", "TEST_DEV", "TEST"})
    void a_siblings_dependencies_are_in_the_scope_that_names_it(Scope scope) {
        JkBuild root = workspaceRoot("ws", List.of("base", "lib", "main", "mid", "app"));
        JkBuild base = newProject("base", Map.of(Scope.MAIN, List.of(dep("asm", "org.ow2.asm:asm", "9.9"))));
        JkBuild lib = newProject(
                "lib",
                Map.of(
                        Scope.MAIN, List.of(dep("shared", "com.foo:shared", "1.0"), workspacePlaceholder("base")),
                        Scope.RUNTIME, List.of(dep("driver", "com.foo:driver", "1.0"))));
        JkBuild main = newProject("main", Map.of(Scope.MAIN, List.of(dep("shared", "com.foo:shared", "1.0"))));
        JkBuild mid = newProject(
                "mid",
                Map.of(scope, List.of(workspacePlaceholder("lib")), Scope.MAIN, List.of(workspacePlaceholder("main"))));
        JkBuild app = newProject("app", Map.of(Scope.MAIN, List.of(workspacePlaceholder("mid"))));
        List<JkBuild> all = List.of(base, lib, main, mid, app);

        assertThat(modules(WorkspaceMerge.applyToModule(root, mid, all)))
                .isEqualTo(Map.of(
                        Scope.MAIN, Set.of("com.foo:shared"), scope, Set.of("org.ow2.asm:asm", "com.foo:driver")));
        assertThat(modules(WorkspaceMerge.applyToModule(root, app, all)))
                .isEqualTo(
                        scope == Scope.RUNTIME
                                ? Map.of(
                                        Scope.MAIN,
                                        Set.of("com.foo:shared"),
                                        scope,
                                        Set.of("org.ow2.asm:asm", "com.foo:driver"))
                                : Map.of(Scope.MAIN, Set.of("com.foo:shared")));
    }

    /**
     * What an edge onto a sibling excludes is in nothing that comes through it: not among the
     * sibling's own packages or its siblings', nor below one that does come. Another member's edge
     * without the list has it all, as has a package the member declares itself.
     */
    @Test
    void what_an_edge_onto_a_sibling_excludes_does_not_come_through_it() {
        JkBuild root = workspaceRoot("ws", List.of("base", "server", "kit", "own", "plain"));
        JkBuild base = newProject(
                "base",
                Map.of(
                        Scope.MAIN, List.of(dep("http", "org.jetty:http", "1.0"), dep("asm", "org.ow2.asm:asm", "9.9")),
                        Scope.RUNTIME, List.of(dep("log", "com.foo:log", "1.0"))));
        JkBuild server = newProject(
                "server",
                Map.of(
                        Scope.MAIN,
                        List.of(
                                dep("jetty", "org.jetty:server", "1.0"),
                                dep("web", "com.foo:web", "1.0").withExclusions(List.of("a:b")),
                                workspacePlaceholder("base"))));
        List<String> exclude = List.of("org.jetty:*", "*:log");
        Dependency edge = workspacePlaceholder("server").withExclusions(exclude);
        JkBuild kit = newProject("kit", Map.of(Scope.MAIN, List.of(edge)));
        JkBuild own = newProject("own", Map.of(Scope.TEST, List.of(edge, dep("jetty", "org.jetty:server", "1.0"))));
        JkBuild plain = newProject("plain", Map.of(Scope.MAIN, List.of(workspacePlaceholder("server"))));
        List<JkBuild> all = List.of(base, server, kit, own, plain);

        JkBuild k = WorkspaceMerge.applyToModule(root, kit, all);
        assertThat(modules(k)).isEqualTo(Map.of(Scope.MAIN, Set.of("com.foo:web", "org.ow2.asm:asm")));
        assertThat(k.dependencies().of(Scope.MAIN))
                .extracting(Dependency::exclusions)
                .containsExactly(List.of("a:b", "org.jetty:*", "*:log"), exclude);
        assertThat(modules(WorkspaceMerge.applyToModule(root, own, all)))
                .isEqualTo(Map.of(Scope.TEST, Set.of("com.foo:web", "org.ow2.asm:asm", "org.jetty:server")));
        assertThat(modules(WorkspaceMerge.applyToModule(root, plain, all)))
                .isEqualTo(Map.of(
                        Scope.MAIN,
                        Set.of("com.foo:web", "org.ow2.asm:asm", "org.jetty:server", "org.jetty:http"),
                        Scope.RUNTIME,
                        Set.of("com.foo:log")));
    }

    /** The packages of {@code build} by scope, the scopes with none left out. */
    private static Map<Scope, Set<String>> modules(JkBuild build) {
        Map<Scope, Set<String>> out = new EnumMap<>(Scope.class);
        build.dependencies().byScope().forEach((scope, deps) -> {
            if (!deps.isEmpty())
                out.put(scope, deps.stream().map(Dependency::module).collect(Collectors.toSet()));
        });
        return out;
    }

    private static JkBuild newProject(String artifact, Map<Scope, List<Dependency>> depsByScope) {
        EnumMap<Scope, List<Dependency>> by = new EnumMap<>(Scope.class);
        depsByScope.forEach(by::put);
        return new JkBuild(new Project("cc.jumpkick", artifact, "0.1.0", 0), new JkBuild.Dependencies(by));
    }

    private static JkBuild workspaceRoot(String artifact, List<String> modules) {
        return JkBuild.builder(new Project("cc.jumpkick", artifact, "0.1.0", 0))
                .workspace(new Workspace(modules))
                .build();
    }

    private static Dependency dep(String name, String module, String version) {
        return Dependency.of(name, module, VersionSelector.parse(version));
    }

    /**
     * Mirrors what {@code JkBuildParser} emits for {@code <name>.workspace = true} when there is no
     * matching [workspace.java.dependencies] entry at parse time.
     */
    private static Dependency workspacePlaceholder(String name) {
        return new Dependency(name, "workspace:" + name, new VersionSelector.Latest("workspace"), null, null, false);
    }
}
