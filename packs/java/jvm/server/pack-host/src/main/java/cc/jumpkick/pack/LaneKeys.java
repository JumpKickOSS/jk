// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.guard.eval.EvalContext;
import cc.jumpkick.guard.eval.TreeCorpus;
import cc.jumpkick.guard.extract.FactsIndexing;
import cc.jumpkick.guard.extract.WorkspaceFacts;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.rules.LoadResult;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.jsonl.MiniJson;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.NavigableSet;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * What each lane of a guard run is judged over, as one digest a lane, so that an edit judges again
 * only the lanes that read what it changed:
 *
 * <ul>
 *   <li>every lane: the code that judges ({@code code} of the spec, this pack's own), the request,
 *       the rules and baseline, every manifest's text and the lock, the environment, and the files
 *       a rule names by path (its fixture, a jar an {@code api} rule compares with);
 *   <li>the model lane: no more;
 *   <li>a module's lane: its facts, its classes, classpath and generated sources, the names of the
 *       files in it (a site is placed in one; none is read), and which module holds each class of
 *       the workspace (an allow entry is stale only where nothing else it names lives);
 *   <li>the workspace lane: every module's of those;
 *   <li>the tree lane: those and the corpus by stat (size and time), as jk's lane keys stamp
 *       sources, and the directories the walk entered, so a file added there judges again.
 * </ul>
 */
final class LaneKeys {

    private final Path root;
    private final Map<String, FactsIndexing.Ensured> facts;
    /** One input of the action: its role, and what the lanes that read it are keyed by. */
    private record Input(String role, String text) {}

    private final PackWorkerMain.Exec x;
    private final List<Input> inputs = new ArrayList<>();
    /** The corpus's files, a directory's beside each other. */
    private final NavigableSet<Path> names;

    private final TreeCorpus.Scan tree;
    private final WorkspaceFacts workspace;
    private final List<Path> modules;
    private final String common;
    private @Nullable String classModules;

    LaneKeys(
            Path root,
            Map<String, Object> spec,
            LoadResult load,
            Map<String, FactsIndexing.Ensured> facts,
            PackWorkerMain.Exec x,
            TreeCorpus.Scan tree,
            WorkspaceFacts workspace,
            List<Path> modules)
            throws IOException {
        this.root = root.toAbsolutePath().normalize();
        this.facts = new TreeMap<>(facts);
        this.x = x;
        this.tree = tree;
        this.workspace = workspace;
        this.modules = modules;
        this.names = new TreeSet<>(tree.files().keySet());
        for (Map<String, Object> in : J.maps(x.params, "inputs")) {
            String role = J.str(in, "role", "");
            inputs.add(new Input(role, "input:" + role + ":" + J.str(in, "name", "") + ":" + J.str(in, "digest", "")));
        }
        this.common = common(spec, load);
    }

    /** The key of the lane {@code ctx} is the context of. */
    String of(EvalContext ctx) {
        return switch (ctx.lane()) {
            case MODEL -> digest(feed -> {});
            case MODULE -> module(ctx.module());
            case WORKSPACE ->
                digest(feed -> {
                    everyModule(feed);
                    tree.files().keySet().forEach(f -> feed.accept("name:" + root.relativize(f)));
                });
            default ->
                digest(feed -> {
                    everyModule(feed);
                    tree.files().forEach((f, a) -> feed.accept(stat(f, a)));
                    tree.dirs().forEach((d, skipped) -> feed.accept("dir:" + root.relativize(d) + ":" + skipped));
                });
        };
    }

    private String module(String name) {
        String rel = name.isEmpty() ? "." : name;
        String elsewhere = classModules();
        Path dir = root.resolve(name).normalize();
        return digest(feed -> {
            FactsIndexing.Ensured own = facts.get(rel);
            feed.accept("facts:" + (own == null ? "-" : own.bodyDigest()));
            inputs(feed, ":" + rel);
            feed.accept("classes:" + elsewhere);
            for (Path f : names.tailSet(dir)) {
                if (!f.startsWith(dir)) break;
                feed.accept("name:" + f);
            }
        });
    }

    private void everyModule(Consumer<String> feed) {
        facts.forEach((k, v) -> feed.accept("facts:" + k + ":" + v.bodyDigest()));
        inputs(feed, "");
    }

    /** The action's inputs whose role ends in {@code of} (every one for the empty string). */
    private void inputs(Consumer<String> feed, String of) {
        for (Input in : inputs) {
            if (in.role().endsWith(of)) feed.accept(in.text());
        }
    }

    /** Which module holds each class of the workspace, as one digest. */
    private synchronized String classModules() {
        String known = classModules;
        if (known != null) return known;
        MessageDigest md = Hashing.newSha256();
        Consumer<String> feed = feeding(md);
        new TreeMap<>(workspace.classModuleDirs(modules)).forEach((c, dir) -> {
            feed.accept(c);
            feed.accept(dir.toString());
        });
        String digest = Hashing.hex(md.digest());
        classModules = digest;
        return digest;
    }

    private String common(Map<String, Object> spec, LoadResult load) throws IOException {
        MessageDigest md = Hashing.newSha256();
        Consumer<String> feed = feeding(md);
        feed.accept("code:" + J.str(spec, "code", ""));
        feed.accept(String.valueOf(J.map(spec, "guard")));
        feed.accept("release:" + J.bool(spec, "release"));
        new TreeMap<>(x.env()).forEach((k, v) -> feed.accept("env:" + k + "=" + v));
        new TreeMap<>(load.rules().sourceDigests()).forEach((k, v) -> feed.accept("rules:" + k + ":" + v));
        Path baseline = GuardsPresence.baselineFile(root);
        feed.accept("baseline:" + (Files.isRegularFile(baseline) ? Hashing.sha256Hex(baseline) : "-"));
        new TreeMap<>(J.map(spec, "manifests")).forEach((k, v) -> feed.accept("manifest:" + k + ":" + v));
        feed.accept("lock:" + MiniJson.write(J.map(spec, "lock")));
        List<Path> fixtures = load.rules().rules().values().stream()
                .map(Rule::fixture)
                .filter(f -> f != null && !f.isBlank())
                .distinct()
                .map(f -> root.resolve(f).normalize())
                .toList();
        tree.files().forEach((f, a) -> {
            if (f.toString().endsWith(".jar") || fixtures.stream().anyMatch(f::startsWith)) feed.accept(stat(f, a));
        });
        return Hashing.hex(md.digest());
    }

    private String stat(Path file, BasicFileAttributes a) {
        return "file:" + root.relativize(file) + ":" + a.size() + ":"
                + a.lastModifiedTime().toMillis();
    }

    private String digest(Consumer<Consumer<String>> more) {
        MessageDigest md = Hashing.newSha256();
        Consumer<String> feed = feeding(md);
        feed.accept(common);
        more.accept(feed);
        return Hashing.hex(md.digest());
    }

    private static Consumer<String> feeding(MessageDigest md) {
        return v -> {
            md.update(v.getBytes(StandardCharsets.UTF_8));
            md.update((byte) 0);
        };
    }
}
