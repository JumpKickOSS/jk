// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.JavaTable;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.DependencyKind;
import cc.jumpkick.model.GitRefSpec;
import cc.jumpkick.model.GitSource;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PathSource;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.util.MinimalToml;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.tomlj.Toml;
import org.tomlj.TomlParseResult;

/**
 * Dependencies a member builds from source: {@code lib = { path = "../lib" }}, another jk project
 * outside the workspace; {@code lib = { git = "<url>", tag = "v1.0.0" }}, one in a git repository
 * (jkd fetches it with the system git, pins the reference to a commit in the lock and includes that
 * commit's tree; {@code path} names the project's directory in the repository); and the members of
 * a workspace {@code [java.includes]} names (a composite build), each built in place of its
 * published {@code group:artifact} wherever this member names that coordinate. The pack never
 * builds one itself: member/read names it in {@code includes}, jkd loads it as an included member
 * of the workspace ({@code @lib}, {@code @platform/core}), and the member read again finds it in
 * {@code workspace} and depends on it as on a sibling. From there it is one: its classes compile
 * through the same actions and cache as any member's, keyed on its sources; its non-optional
 * dependencies join this member's solve, so a version conflict between the two is the solver's
 * error, never a silent pick; its {@code group:artifact} is served by it wherever a published POM
 * asks for it; and it has its own section in the workspace's lock.
 */
final class SourceDeps {

    private SourceDeps() {}

    /**
     * {@code local} and {@code build} (the member's model as written and as inherited) with every
     * path dependency onto an included member turned into a workspace edge onto it; the
     * directories still to include ({@code includes}, member/read's), and the refusals.
     */
    record Read(
            JkBuild local,
            JkBuild build,
            List<Object> includes,
            List<Object> diags,
            List<Object> reads,
            Map<String, Provider> provides) {}

    /**
     * An included member of a workspace {@code [java.includes]} names, as the coordinate it stands
     * in for: {@code ga} wherever the member's resolved graph reaches it, not only where the member
     * names it ({@link Resolutions}).
     */
    record Provider(
            String ga, String member, String name, @Nullable String version) {}

    /** One workspace member as member/read lists it. */
    private record Listed(String id, @Nullable String name, boolean included, Path dir) {}

    /** An included member's coordinate and version, as its manifest and its project's root write them. */
    private record Served(String ga, @Nullable String version, Listed member) {}

    static Read apply(String id, Map<String, Object> p, Path dir, JkBuild local, JkBuild build) {
        Map<Path, Listed> byDir = new LinkedHashMap<>();
        for (Map<String, Object> w : J.maps(p, "workspace")) {
            String d = J.str(w, "dir");
            if (d == null) continue;
            byDir.put(
                    Path.of(d).toAbsolutePath().normalize(),
                    new Listed(
                            J.str(w, "member", ""),
                            J.str(w, "name"),
                            J.bool(w, "included"),
                            Path.of(d).toAbsolutePath().normalize()));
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
        Map<String, Served> served = composite(id, p, dir, byDir, byId, includes, diags, reads);
        for (Map.Entry<Scope, List<Dependency>> e :
                local.dependencies().byScope().entrySet()) {
            for (Dependency d : e.getValue()) {
                GitSource git = d.gitSource();
                if (git != null) {
                    String key = e.getKey().tomlTable() + "." + d.library();
                    Listed at = byId.get("@" + d.library());
                    String problem = urlProblem(git.originalUrl());
                    if (problem != null) {
                        edges.put(d.library(), null);
                        diags.add(refusal(d.library() + ": " + problem, key));
                    } else if (git.verifySignature()) {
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
                String key = e.getKey().tomlTable() + "." + d.library();
                String written = d.library() + " = { path = " + MinimalToml.quote(src.rawPath()) + " }";
                Path target = src.dir(dir).toAbsolutePath().normalize();
                String manifest = target.resolve(ManifestNames.MANIFEST).toString();
                if (!reads.contains(manifest)) reads.add(manifest);
                Listed at = byDir.get(target);
                if (at != null && !at.included() && id.startsWith("@") && at.name() != null) {
                    // An included project's path onto a member of the workspace that includes it:
                    // that member, as an edge; jkd refuses the cycle it closes, naming it.
                    edges.put(d.library(), asWorkspaceEdge(d, at.name()));
                } else if (at != null && !at.included()) {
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
        // A coordinate an included workspace's member serves: built from its source instead.
        for (Map.Entry<Scope, List<Dependency>> e :
                local.dependencies().byScope().entrySet()) {
            for (Dependency d : e.getValue()) {
                if (d.isPath() || d.isGit() || d.isWorkspace() || d.isFile()) continue;
                Served by = served.get(d.module());
                if (by == null || by.member().name() == null) continue;
                edges.put(d.library(), asWorkspaceEdge(d, by.member().name()));
                String want = d.version() == null ? "" : d.version().raw();
                if (by.version() != null && !want.isEmpty() && !want.equals(by.version())) {
                    diags.add(J.obj(
                            "severity",
                            "warning",
                            "code",
                            "java:source-dependency",
                            "message",
                            d.module() + " " + want + " is built from source by "
                                    + by.member().id()
                                    + ", which is version " + by.version()
                                    + " ([java.includes]); the version written here is not used",
                            "manifestKey",
                            e.getKey().tomlTable() + "." + d.library()));
                }
            }
        }
        Map<String, Provider> provides = new LinkedHashMap<>();
        for (Served sv : served.values()) {
            if (sv.member().name() != null)
                provides.put(
                        sv.ga(),
                        new Provider(sv.ga(), sv.member().id(), sv.member().name(), sv.version()));
        }
        if (edges.isEmpty()) return new Read(local, build, includes, diags, reads, provides);
        return new Read(rewrite(local, edges), rewrite(build, edges), includes, diags, reads, provides);
    }

    /**
     * {@code b} with each path or git dependency, and each coordinate an included workspace serves,
     * replaced by its edge, or left out while it has none.
     */
    private static JkBuild rewrite(JkBuild b, Map<String, @Nullable Dependency> edges) {
        Map<Scope, List<Dependency>> out = new LinkedHashMap<>();
        for (Map.Entry<Scope, List<Dependency>> e : b.dependencies().byScope().entrySet()) {
            List<Dependency> ds = new ArrayList<>();
            for (Dependency d : e.getValue()) {
                if (!d.isPath() && !d.isGit() && !edges.containsKey(d.library())) {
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

    /** A main or test workspace edge onto the member named {@code name}, nothing else set. */
    static Dependency workspaceEdge(String name) {
        return new Dependency(
                name,
                Dependency.workspaceRef(name),
                new VersionSelector.Latest("workspace"),
                null,
                null,
                false,
                false,
                null,
                List.of(),
                true,
                DependencyKind.MAIN,
                false,
                null,
                List.of(),
                null);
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

    /**
     * What is wrong with a git URL for jk, without repeating it, or null: a path (git would read a
     * relative one against jkd's directory), a file:// URL that is not absolute, a query or
     * fragment (where a token travels), a password, or any user of an HTTP URL (a token as the
     * user name). An SSH URL's user ({@code ssh://git@host/…}, {@code git@host:…}) is a login name.
     */
    static @Nullable String urlProblem(String url) {
        if (url.startsWith("-")) return "a git URL does not start with '-'";
        if (url.indexOf('?') >= 0 || url.indexOf('#') >= 0) {
            return "the git URL has a query or fragment ('?' or '#'), where a token travels: jk.toml holds"
                    + " none; write the repository's URL alone";
        }
        int sep = url.indexOf("://");
        if (sep < 0) {
            int colon = url.indexOf(':');
            String host = colon < 0 ? url : url.substring(0, colon);
            if (colon < 0
                    || host.indexOf('/') >= 0
                    || host.indexOf('\\') >= 0
                    || host.length() == 1
                    || host.equalsIgnoreCase("file")) {
                return "the git URL is a path, not a URL, and jkd would read it against its own directory: a"
                        + " project beside this one is a path dependency (lib = { path = \"../lib\" }), and a"
                        + " local repository is an absolute file:// URL (file:///…)";
            }
            return null;
        }
        String scheme = url.substring(0, sep).toLowerCase(Locale.ROOT);
        String rest = url.substring(sep + 3);
        if (scheme.equals("file")) {
            return rest.startsWith("/")
                    ? null
                    : "a local repository is an absolute file:// URL (file:///…), not a relative one";
        }
        int slash = rest.indexOf('/');
        String host = slash < 0 ? rest : rest.substring(0, slash);
        int at = host.lastIndexOf('@');
        if (at < 0) return null;
        if (host.substring(0, at).contains(":") || scheme.startsWith("http")) {
            return "the git URL carries a credential (a user or password before '@'): jk.toml holds none;"
                    + " remove it and let git's credential source supply it (an SSH agent, ~/.ssh or ~/.netrc)";
        }
        return null;
    }

    /** A git reference as jkd's include names it: {@code tag:<name>}, {@code branch:<name>}, {@code rev:<commit>}. */
    static String ref(GitRefSpec r) {
        return switch (r) {
            case GitRefSpec.Tag t -> "tag:" + t.name();
            case GitRefSpec.Branch b -> "branch:" + b.name();
            case GitRefSpec.Rev v -> "rev:" + v.sha();
        };
    }

    /**
     * The workspaces {@code [java.includes]} names (the member's own table, then its root's), each
     * asked for as an include until it is one, and the coordinates their members serve once they
     * are, by {@code group:artifact}. A path is relative to the manifest that writes it.
     */
    private static Map<String, Served> composite(
            String id,
            Map<String, Object> p,
            Path dir,
            Map<Path, Listed> byDir,
            Map<String, Listed> byId,
            List<Object> includes,
            List<Object> diags,
            List<Object> reads) {
        Map<String, Path> named = new LinkedHashMap<>();
        Map<String, Path> base = new LinkedHashMap<>();
        String root = J.str(p, "root");
        for (boolean ofRoot : new boolean[] {false, true}) {
            Map<String, Object> pack = Members.packTable(p, ofRoot ? "rootTables" : "tables");
            Path from = ofRoot && root != null ? Path.of(root) : dir;
            for (Map.Entry<String, Object> e : J.map(pack, JavaTable.INCLUDES).entrySet()) {
                if (named.containsKey(e.getKey())) continue;
                if (!(e.getValue() instanceof String path)) {
                    diags.add(refusal(
                            JavaTable.key(JavaTable.INCLUDES) + "." + e.getKey()
                                    + " is a path to a jk workspace, as a string",
                            JavaTable.key(JavaTable.INCLUDES) + "." + e.getKey()));
                    continue;
                }
                named.put(e.getKey(), from.resolve(path).toAbsolutePath().normalize());
                base.put(e.getKey(), from);
            }
        }
        Map<String, Served> served = new LinkedHashMap<>();
        for (Map.Entry<String, Path> e : named.entrySet()) {
            String name = e.getKey();
            Path target = e.getValue();
            String key = JavaTable.key(JavaTable.INCLUDES) + "." + name;
            String manifest = target.resolve(ManifestNames.MANIFEST).toString();
            if (!reads.contains(manifest)) reads.add(manifest);
            Listed at = byDir.get(target);
            String prefix = "@" + name;
            // An included workspace whose root is no member of its own lists only its members.
            boolean included = byId.keySet().stream().anyMatch(m -> m.equals(prefix) || m.startsWith(prefix + "/"));
            if (at != null && !at.included()) {
                diags.add(refusal(
                        key + " names " + (at.id().equals(id) ? "this member" : "member " + at.id())
                                + " of this workspace; a workspace includes other workspaces",
                        key));
            } else if (included) {
                for (Listed m : byId.values()) {
                    if (!m.included() || !(m.id().equals(prefix) || m.id().startsWith(prefix + "/"))) continue;
                    Served s = coordinate(m, target);
                    if (s == null) continue;
                    Served other = served.putIfAbsent(s.ga(), s);
                    if (other != null && !other.member().id().equals(m.id())) {
                        diags.add(refusal(
                                s.ga() + " is served by two included members, "
                                        + other.member().id() + " and " + m.id() + "; include one of their workspaces",
                                key));
                    }
                }
            } else if (!Files.isDirectory(target)) {
                diags.add(refusal(
                        key + " = "
                                + MinimalToml.quote(
                                        base.get(name).relativize(target).toString()) + ": " + target
                                + " is no directory (an include is another jk workspace's directory, relative"
                                + " to this " + ManifestNames.MANIFEST + "); put it there or correct the path",
                        key));
            } else if (!Files.isRegularFile(target.resolve(ManifestNames.MANIFEST))) {
                diags.add(refusal(key + ": " + target + " holds no " + ManifestNames.MANIFEST, key));
            } else if (includes.stream()
                    .noneMatch(
                            i -> i instanceof Map<?, ?> m && target.toString().equals(m.get("dir")))) {
                includes.add(J.obj("name", name, "dir", target.toString()));
            }
        }
        return served;
    }

    /**
     * The {@code group:artifact} and version included member {@code m} publishes as: its manifest's
     * {@code name}, {@code version} and {@code [java] group}, each inherited from its project's root
     * ({@code rootDir}) when it writes none; null when it names no group.
     */
    private static @Nullable Served coordinate(Listed m, Path rootDir) {
        if (m.name() == null) return null;
        TomlParseResult own = toml(m.dir());
        TomlParseResult root = m.dir().equals(rootDir) ? own : toml(rootDir);
        String group = str(own, "java.group");
        if (group == null) group = str(root, "java.group");
        if (group == null) return null;
        String version = str(own, "version");
        if (version == null) version = str(root, "version");
        return new Served(group + ":" + m.name(), version, m);
    }

    private static @Nullable TomlParseResult toml(Path dir) {
        try {
            TomlParseResult r = Toml.parse(Files.readString(dir.resolve(ManifestNames.MANIFEST)));
            return r.hasErrors() ? null : r;
        } catch (IOException | RuntimeException e) {
            return null;
        }
    }

    private static @Nullable String str(@Nullable TomlParseResult t, String dotted) {
        if (t == null) return null;
        Object v = t.get(dotted);
        return v instanceof String s && !s.isBlank() ? s : null;
    }

    private static Map<String, Object> refusal(String message, String key) {
        return J.obj("severity", "error", "code", "java:source-dependency", "message", message, "manifestKey", key);
    }
}
