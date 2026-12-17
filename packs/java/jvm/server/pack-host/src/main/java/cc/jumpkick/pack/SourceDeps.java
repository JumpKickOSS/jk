// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.GitRefSpec;
import cc.jumpkick.model.GitSource;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PathSource;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * Dependencies a member builds from source: {@code lib = { path = "../lib" }}, another jk project
 * outside the workspace, or {@code lib = { git = "<url>", tag = "v1.0.0" }}, one in a git
 * repository (jkd fetches it with the system git, pins the reference to a commit in the lock and
 * includes that commit's tree; {@code path} names the project's directory in the repository). The pack never builds one itself: member/read names its directory in
 * {@code includes}, jkd loads it as an included member of the workspace ({@code @lib}), and the
 * member read again finds it in {@code workspace} and depends on it as on a sibling. From there it
 * is one: its classes compile through the same actions and cache as any member's, keyed on its
 * sources; its non-optional dependencies join this member's solve, so a version conflict between
 * the two is the solver's error, never a silent pick; its {@code group:artifact} is served by it
 * wherever a published POM asks for it; and it has its own section in the workspace's lock.
 */
final class SourceDeps {

    private SourceDeps() {}

    /**
     * {@code local} and {@code build} (the member's model as written and as inherited) with every
     * path dependency onto an included member turned into a workspace edge onto it; the
     * directories still to include ({@code includes}, member/read's), and the refusals.
     */
    record Read(JkBuild local, JkBuild build, List<Object> includes, List<Object> diags, List<Object> reads) {}

    /** One workspace member as member/read lists it. */
    private record Listed(String id, @Nullable String name, boolean included) {}

    static Read apply(String id, Map<String, Object> p, Path dir, JkBuild local, JkBuild build) {
        Map<Path, Listed> byDir = new LinkedHashMap<>();
        for (Map<String, Object> w : J.maps(p, "workspace")) {
            String d = J.str(w, "dir");
            if (d == null) continue;
            byDir.put(
                    Path.of(d).toAbsolutePath().normalize(),
                    new Listed(J.str(w, "member", ""), J.str(w, "name"), J.bool(w, "included")));
        }
        List<Object> includes = new ArrayList<>();
        List<Object> diags = new ArrayList<>();
        // What the answer depends on beyond the manifests: each target's jk.toml, there or not
        // (jkd's plan cache stamps an absent file too), so a project moved away is read again.
        List<Object> reads = new ArrayList<>();
        // The edge each path dependency becomes (null: none yet, or refused), by its key.
        Map<String, @Nullable Dependency> edges = new LinkedHashMap<>();
        Map<String, Listed> byId = new LinkedHashMap<>();
        for (Listed l : byDir.values()) byId.put(l.id(), l);
        for (Map.Entry<Scope, List<Dependency>> e :
                local.dependencies().byScope().entrySet()) {
            for (Dependency d : e.getValue()) {
                GitSource git = d.gitSource();
                if (git != null) {
                    String key = e.getKey().tomlSection() + "." + d.library();
                    Listed at = byId.get("@" + d.library());
                    if (git.verifySignature()) {
                        edges.put(d.library(), null);
                        diags.add(refusal(
                                d.library() + ": verify-signed is not built: jk checks no commit signature;"
                                        + " pin a rev you trust instead",
                                key));
                    } else if (at != null && at.included() && at.name() != null) {
                        edges.put(d.library(), asWorkspaceEdge(d, at.name()));
                    } else if (at != null && at.included()) {
                        edges.put(d.library(), null);
                        diags.add(refusal(
                                d.library() + ": the project in " + git.originalUrl() + " writes no name in its "
                                        + ManifestNames.MANIFEST,
                                key));
                    } else {
                        edges.put(d.library(), null);
                        includes.add(J.obj(
                                "name", d.library(),
                                "git", git.originalUrl(),
                                "ref", ref(git.ref()),
                                "path", git.path() == null || git.path().isBlank() ? null : git.path()));
                    }
                    continue;
                }
                PathSource src = d.pathSource();
                if (src == null) continue;
                String key = e.getKey().tomlSection() + "." + d.library();
                String written = d.library() + " = { path = " + Members.tomlScalar(src.rawPath()) + " }";
                Path target = src.dir(dir).toAbsolutePath().normalize();
                String manifest = target.resolve(ManifestNames.MANIFEST).toString();
                if (!reads.contains(manifest)) reads.add(manifest);
                Listed at = byDir.get(target);
                if (at != null && !at.included()) {
                    edges.put(d.library(), null);
                    diags.add(refusal(
                            written + " names " + (at.id().equals(id) ? "this member" : "member " + at.id())
                                    + " of this workspace: write " + d.library() + ".workspace = true",
                            key));
                } else if (at != null) {
                    if (at.name() == null) {
                        edges.put(d.library(), null);
                        diags.add(refusal(
                                written + ": the project at " + target + " writes no name in its "
                                        + ManifestNames.MANIFEST + "; give it one",
                                key));
                    } else {
                        edges.put(d.library(), asWorkspaceEdge(d, at.name()));
                    }
                } else if (!Files.isDirectory(target)) {
                    edges.put(d.library(), null);
                    diags.add(refusal(
                            written + ": " + target + " is no directory (a path dependency is another jk"
                                    + " project's directory, relative to this " + ManifestNames.MANIFEST
                                    + "); put the project there or correct the path",
                            key));
                } else if (!Files.isRegularFile(target.resolve(ManifestNames.MANIFEST))) {
                    edges.put(d.library(), null);
                    diags.add(refusal(
                            written + ": " + target + " holds no " + ManifestNames.MANIFEST
                                    + " (a path dependency is a jk project; `jk import` there makes one of a"
                                    + " Maven or Gradle build)",
                            key));
                } else {
                    edges.put(d.library(), null);
                    if (includes.stream()
                            .noneMatch(i -> i instanceof Map<?, ?> m
                                    && target.toString().equals(m.get("dir"))))
                        includes.add(J.obj("name", d.library(), "dir", target.toString()));
                }
            }
        }
        if (edges.isEmpty()) return new Read(local, build, List.of(), List.of(), List.of());
        return new Read(rewrite(local, edges), rewrite(build, edges), includes, diags, reads);
    }

    /** {@code b} with each path dependency replaced by its edge, or left out while it has none. */
    private static JkBuild rewrite(JkBuild b, Map<String, @Nullable Dependency> edges) {
        Map<Scope, List<Dependency>> out = new LinkedHashMap<>();
        for (Map.Entry<Scope, List<Dependency>> e : b.dependencies().byScope().entrySet()) {
            List<Dependency> ds = new ArrayList<>();
            for (Dependency d : e.getValue()) {
                if (!d.isPath() && !d.isGit()) {
                    ds.add(d);
                    continue;
                }
                Dependency edge = edges.get(d.library());
                if (edge != null) ds.add(edge);
            }
            out.put(e.getKey(), ds);
        }
        return b.withDependencyScopes(out);
    }

    /**
     * {@code d} as a workspace edge onto the included member named {@code name}: its key, options,
     * features and exclusions kept.
     */
    static Dependency asWorkspaceEdge(Dependency d, String name) {
        return new Dependency(
                d.library(),
                Dependency.workspaceRef(name),
                new VersionSelector.Latest("workspace"),
                null,
                null,
                false,
                d.optional(),
                null,
                d.requestedFeatures(),
                d.defaultFeatures(),
                d.kind(),
                d.fixtures(),
                d.classifier(),
                d.exclusions(),
                d.impliedBy());
    }

    /**
     * The id {@code id} has in its own project: an included member's ({@code @lib}, {@code
     * @platform/core}) without the include's name ({@code .}, {@code core}); any other unchanged.
     */
    static String ownId(String id) {
        if (!id.startsWith("@")) return id;
        int slash = id.indexOf('/');
        return slash < 0 ? "." : id.substring(slash + 1);
    }

    /** A git reference as jkd's include names it: {@code tag:<name>}, {@code branch:<name>}, {@code rev:<commit>}. */
    static String ref(GitRefSpec r) {
        return switch (r) {
            case GitRefSpec.Tag t -> "tag:" + t.name();
            case GitRefSpec.Branch b -> "branch:" + b.name();
            case GitRefSpec.Rev v -> "rev:" + v.sha();
        };
    }

    private static Map<String, Object> refusal(String message, String key) {
        return J.obj("severity", "error", "code", "java:source-dependency", "message", message, "manifestKey", key);
    }
}
