// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.IoLedger;
import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.ManifestOverlay;
import cc.jumpkick.config.ManifestTranslation;
import cc.jumpkick.config.Request;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.time.Clock;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicLong;
import org.jspecify.annotations.Nullable;
import org.tomlj.Toml;
import org.tomlj.TomlArray;
import org.tomlj.TomlParseResult;

/**
 * Every jk.toml of one workspace (a {@link Workspaces.Workspace}'s), read through {@link
 * ManifestTranslation}: each of its requests runs with a {@link ManifestOverlay} bound that maps
 * each file to its flat text, so jk's engine code reads jkd's format without knowing it. One host
 * serves many workspaces; each has its own, so an edit in one invalidates nothing of another and a
 * request reads and stamps its own workspace's files alone.
 *
 * <p>The files are learned from member/read (the workspace root it names, the member's directory,
 * and every member jkd lists); each translation is kept while its file keeps its {@link
 * FileStamp}, which a same-size edit with the modification time put back does not keep, and only
 * from a stamp that was not racy.
 */
final class Manifests {

    /** A file's translation at a stamp; {@code flat} is null when the file did not translate. */
    private record Entry(String stamp, @Nullable String flat) {}

    /** Numbers each call's request: jk's model keeps request facts only for a job (an id above 0). */
    private static final AtomicLong CALLS = new AtomicLong();

    /** jk.toml → the root of the workspace it belongs to. */
    private final Map<Path, Path> files = new ConcurrentHashMap<>();

    private final Map<Path, Entry> cache = new ConcurrentHashMap<>();

    /** Whose {@link Clock#millis} the racy check reads as now. */
    private final Clock clock;

    Manifests() {
        this(Clock.SYSTEM);
    }

    /** As {@link #Manifests()}, judging a stamp racy against {@code clock}'s now. */
    Manifests(Clock clock) {
        this.clock = clock;
    }

    /** Learns the manifests of a member/read: the member's, its root's and every listed member's. */
    void learn(Map<String, Object> p) {
        String dirText = J.str(p, "dir");
        String rootText = J.str(p, "root");
        if (dirText == null || rootText == null) return;
        Path dir = Path.of(dirText).toAbsolutePath().normalize();
        Path root = Path.of(rootText).toAbsolutePath().normalize();
        files.put(root.resolve(ManifestNames.MANIFEST), root);
        files.put(dir.resolve(ManifestNames.MANIFEST), root);
        for (Map<String, Object> w : J.maps(p, "workspace")) {
            String d = J.str(w, "dir");
            if (d != null) files.put(Path.of(d).toAbsolutePath().normalize().resolve(ManifestNames.MANIFEST), root);
        }
    }

    /**
     * What reading a member depends on, as a stamp: the {@link FileStamp} of every known manifest
     * and of each root's {@code jk-lock.toml}. Equal stamps, equal readings. Empty, which vouches
     * for nothing, while one of them is racy.
     */
    String stamp() {
        long now = clock.millis();
        StringBuilder b = new StringBuilder();
        Set<Path> roots = new TreeSet<>();
        List<Path> all = new ArrayList<>(files.keySet());
        all.sort(null);
        boolean racy = false;
        for (Path f : all) {
            racy |= stamp(b, f, now);
            roots.add(files.get(f));
        }
        for (Path r : roots) racy |= stamp(b, r.resolve(ManifestNames.LOCK), now);
        return racy ? "" : b.toString();
    }

    /** Appends {@code f}'s stamp; true when it is racy at {@code now}. */
    private static boolean stamp(StringBuilder b, Path f, long now) {
        try {
            FileStamp s = FileStamp.of(f, now);
            b.append(f).append(' ').append(s.text()).append('\n');
            return s.racy();
        } catch (IOException e) {
            b.append(f).append(" -\n");
            return false;
        }
    }

    /**
     * {@code body} with every known manifest read as its flat text, as one request of jk's model:
     * what jk's engine derives once per job and keeps for it ({@code RequestScope}: a workspace's
     * member index and units, a module's resolved model, source listings) is derived once for this
     * call, not once for each member it reads.
     */
    <T> T reading(ManifestOverlay.Body<T> body) throws Exception {
        Map<Path, String> texts = texts();
        Request request = Request.of(CALLS.incrementAndGet(), new IoLedger());
        if (texts.isEmpty()) return request.call(body::run);
        return request.call(() -> ManifestOverlay.reading(texts, body));
    }

    /**
     * As {@link #reading}, with {@code root}'s manifest read as a jk workspace's: its {@code
     * [workspace] members} as jk's {@code modules}, for jk's own code that walks a workspace from
     * its root ({@code WorkspaceLoader}: the export generators).
     */
    <T> T readingAsWorkspace(Path root, ManifestOverlay.Body<T> body) throws Exception {
        Map<Path, String> texts = texts();
        Path toml = root.resolve(ManifestNames.MANIFEST);
        if (Files.isRegularFile(toml)) {
            texts.put(toml, ManifestTranslation.toFlat(Files.readString(toml, StandardCharsets.UTF_8), true));
        }
        Request request = Request.of(CALLS.incrementAndGet(), new IoLedger());
        return request.call(() -> ManifestOverlay.reading(texts, body));
    }

    /** The flat text of every known manifest that exists and translates. */
    Map<Path, String> texts() {
        Map<Path, String> out = new LinkedHashMap<>();
        for (Path f : files.keySet()) {
            String flat = flat(f);
            if (flat != null) out.put(f, flat);
        }
        return out;
    }

    /** The flat text of {@code file}, or null when it is absent, unreadable or does not translate. */
    private @Nullable String flat(Path file) {
        long now = clock.millis();
        FileStamp s;
        try {
            s = FileStamp.of(file, now);
        } catch (IOException e) {
            cache.remove(file);
            return null;
        }
        Entry e = cache.get(file);
        if (e != null && e.stamp().equals(s.text())) return e.flat();
        String flat;
        try {
            flat = ManifestTranslation.toFlat(Files.readString(file, StandardCharsets.UTF_8), false);
        } catch (IOException | RuntimeException ex) {
            flat = null; // member/read translates it again and reports why
        }
        if (s.racy()) cache.remove(file);
        else cache.put(file, new Entry(s.text(), flat));
        return flat;
    }

    /**
     * The flat text of {@code toml} as the request reads it: the bound overlay's, else translated
     * from the file now (an error in the translation is thrown, located in {@code toml}).
     */
    static String flatText(Path toml) throws IOException {
        String overlaid = ManifestOverlay.text(toml);
        if (overlaid != null) return overlaid;
        try {
            return ManifestTranslation.toFlat(Files.readString(toml, StandardCharsets.UTF_8), false);
        } catch (JkBuildParseException e) {
            throw e.locatedIn(toml); // a refused key of the root's, read for a member, names the root's file
        }
    }

    /**
     * Whether the workspace root lists itself ({@code "."} in {@code [workspace] members}): a JVM
     * module with a front-end member beside it, which jk's model would read as a nested workspace.
     * Its member {@code "."} is parsed as the module it is.
     */
    static boolean listsItself(Path root) {
        try {
            TomlParseResult doc = Toml.parse(Files.readString(root.resolve(ManifestNames.MANIFEST)));
            TomlArray members = doc.getArray("workspace.members");
            if (members == null) return false;
            for (int i = 0; i < members.size(); i++) {
                if (members.get(i) instanceof String s && (s.equals(".") || s.equals("./"))) return true;
            }
            return false;
        } catch (IOException | RuntimeException e) {
            return false;
        }
    }
}
