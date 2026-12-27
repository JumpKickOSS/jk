// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.model.Scope;
import java.util.ArrayList;
import java.util.Collection;
import java.util.Collections;
import java.util.Comparator;
import java.util.EnumSet;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.function.Consumer;
import java.util.function.Function;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The Java section of {@code jk-lock.toml} as data, the JSON tree jkd stores and hands back: every
 * member's {@link Lockfile} in one.
 *
 * <ul>
 *   <li>{@code artifact}: one row per artifact, shared by the members that resolve it alike, with
 *       {@code members}: each one's id to the scopes it takes the row in. Members whose rows differ
 *       in anything else (an edge, an exclusion, what pinned the version) have a row each, so what a
 *       member reads back is exactly what it locked.
 *   <li>{@code plugin} and {@code tool}: likewise, {@code members} being the list of ids.
 *   <li>{@code platforms}: what the members' rows were resolved for, all of theirs; and {@code
 *       unpublished}, likewise a row per artifact that some of them lack.
 *   <li>{@code members}: a table per locked member, its compilers' versions and its other pins, its
 *       own {@code platforms} where they are fewer, and {@code digest}: over all of that and every
 *       row that names the member, with its scopes.
 *   <li>{@code guards}: the rule packs a guard root extends, which are the workspace's and no member's.
 * </ul>
 *
 * <p>The digest is what makes a shared row safe. A git merge takes one branch's edit of a row and the
 * other's new member of it without a conflict, and so hands the member a version its solve never
 * chose; a hand edit can drop a member or a scope and leave rows that still read. What such a member
 * reads no longer has the digest jk wrote for it, and the section is refused ({@link #members}).
 *
 * <p>Both ways are canonical: rows sorted by name, version and then their own text, sets sorted. Two
 * sections that say the same thing read as equal locks however their rows are ordered (a git merge
 * may have put them anywhere), and equal locks write the same section. Reading is strict: a key this
 * does not know, or a value of another type, is refused ({@link Malformed}).
 */
public final class LockSection {

    /** A section this cannot read: written by another jk, or edited. */
    public static final class Malformed extends IllegalArgumentException {
        private static final long serialVersionUID = 1L;

        Malformed(String message) {
            super(message);
        }
    }

    private static final String ARTIFACT = "artifact";
    private static final String PLUGIN = "plugin";
    private static final String TOOL = "tool";
    private static final String UNPUBLISHED = "unpublished";
    private static final String PLATFORMS = "platforms";
    private static final String MEMBERS = "members";
    private static final String GUARDS = "guards";
    private static final String DIGEST = "digest";

    private LockSection() {}

    /** The section holding {@code members}' locks, by member id. */
    public static Map<String, Object> of(Map<String, Lockfile> members) {
        return Rows.held(members).section();
    }

    /**
     * What of a section reads: each member's lock, by id, in id order; {@code changed}, the members
     * whose rows or settings are not the ones jk wrote for them, whose locks are versions to prefer
     * and nothing to trust; {@code guards}, the rule packs' rows; and {@code problems}, why each part
     * left out did not read.
     */
    public record Held(
            Map<String, Lockfile> members, List<String> changed, List<Object> guards, List<String> problems) {
        /**
         * Whether what did not read leaves no member a version to prefer: no row, and no language's
         * or metadata repository's version. The rule packs' rows are no member's.
         */
        public boolean lost() {
            return !problems.isEmpty()
                    && members.values().stream()
                            .allMatch(l -> l.artifacts().isEmpty()
                                    && l.plugins().isEmpty()
                                    && l.tools().isEmpty()
                                    && l.kotlin() == null
                                    && l.scala() == null
                                    && l.nativeMetadata() == null);
        }
    }

    /** Each member's lock in {@code section}, by id, in id order; empty for an empty section. */
    public static Map<String, Lockfile> members(Map<String, Object> section) {
        Rows rows = Rows.read(section, null);
        List<String> changed = rows.changed();
        if (!changed.isEmpty()) {
            throw new Malformed("the rows of " + String.join(", ", changed)
                    + " are not the ones jk wrote: a merge or an edit changed them");
        }
        return rows.members();
    }

    /**
     * What {@code section} holds, to write it again: every table and row that reads, whatever else
     * does not. A row's holder without a table of its own (a merge that kept one side of the member
     * tables) is a changed member, as is one a part left out was about.
     */
    public static Held held(Map<String, Object> section) {
        List<String> problems = new ArrayList<>();
        Rows rows = Rows.read(section, problems);
        return new Held(rows.members(), rows.changed(), rows.guards, List.copyOf(problems));
    }

    /**
     * {@code lock} as it reads back from the section it is written to. A solve orders its rows and
     * edges as it met them; what is planned or keyed over them must not depend on that.
     */
    public static Lockfile canonical(Lockfile lock) {
        return Objects.requireNonNull(Rows.held(Map.of("", lock)).members().get(""));
    }

    /** The digest of a section {@link #of} made: equal for locks that say the same thing, however ordered. */
    public static String digest(Map<String, Object> section) {
        return Hashing.sha256Hex(MiniJson.write(section));
    }

    /** A row's place: its name, its version, then all of it. */
    private record Key(String name, String version, String text) implements Comparable<Key> {
        private static final Comparator<Key> ORDER =
                Comparator.comparing(Key::name).thenComparing(Key::version).thenComparing(Key::text);

        static Key of(String name, @Nullable String version, Map<String, Object> row) {
            return new Key(name, version == null ? "" : version, MiniJson.write(row));
        }

        @Override
        public int compareTo(Key o) {
            return ORDER.compare(this, o);
        }
    }

    /**
     * One row and who holds it: {@code M} is the holders' ids, with their scopes for an artifact;
     * {@code digest} is over {@code data}.
     */
    private record Shared<T, M>(T row, Map<String, Object> data, String digest, M holders) {
        static <T, M> Shared<T, M> of(Key key, T row, Map<String, Object> data, M holders) {
            return new Shared<>(row, data, Hashing.sha256Hex(key.text()), holders);
        }
    }

    /** The members' rows, each distinct one once. */
    private static final class Rows {
        private final Map<String, Lockfile> facts = new TreeMap<>();
        /** The digest each member's table names, where a section was read. */
        private final Map<String, String> stated = new HashMap<>();
        /** The rule packs' rows as they read, where a section was read. */
        private final List<Object> guards = new ArrayList<>();
        /** Where a section is read to be written again: why each part left out did not read. */
        private @Nullable List<String> problems;

        private final Map<Key, Shared<Lockfile.Artifact, Map<String, EnumSet<Scope>>>> artifacts = new TreeMap<>();
        private final Map<Key, Shared<Lockfile.PluginEntry, Set<String>>> plugins = new TreeMap<>();
        private final Map<Key, Shared<ToolEntry, Set<String>>> tools = new TreeMap<>();
        private final Map<Key, Shared<Lockfile.Unpublished, Set<String>>> unpublished = new TreeMap<>();

        static Rows held(Map<String, Lockfile> members) {
            Rows out = new Rows();
            members.forEach((id, lock) -> {
                out.facts.put(id, lock);
                for (Lockfile.Artifact a : lock.artifacts()) take(out.shared(a), id, a.scopes());
                for (Lockfile.PluginEntry p : lock.plugins()) out.shared(p).add(id);
                for (ToolEntry t : lock.tools()) out.shared(t).add(id);
                for (Lockfile.Unpublished u : lock.unpublished()) out.shared(u).add(id);
            });
            return out;
        }

        /** The rows of {@code section}: all of them, or with {@code problems} those that read. */
        static Rows read(Map<String, Object> section, @Nullable List<String> problems) {
            Rows out = new Rows();
            out.problems = problems;
            out.read(new Table("pack.java", section));
            return out;
        }

        private void read(Table top) {
            List<String> platforms = new ArrayList<>();
            part(() -> platforms.addAll(top.strings(PLATFORMS)));
            part(() -> {
                Table members = top.table(MEMBERS);
                if (members == null) return;
                for (String id : members.keys())
                    part(() -> member(id, Objects.requireNonNull(members.table(id)), platforms));
            });
            rows(top, ARTIFACT, this::artifactRow);
            rows(top, PLUGIN, t -> {
                Lockfile.PluginEntry row = plugin(t);
                List<String> holders = holders(t);
                t.done();
                shared(row).addAll(holders);
            });
            rows(top, TOOL, t -> {
                ToolEntry row = tool(t);
                List<String> holders = holders(t);
                t.done();
                shared(row).addAll(holders);
            });
            rows(top, UNPUBLISHED, t -> {
                Lockfile.Unpublished row = unpublished(t);
                List<String> holders = holders(t);
                t.done();
                shared(row).addAll(holders);
            });
            rows(top, GUARDS, t -> {
                for (String key : List.of("root", "pack", "version")) t.required(key);
                if (!SHA256.matcher(t.required("sha256")).matches())
                    throw new Malformed(t.where + "'s sha256 is no digest");
                t.string("source");
                t.done();
                guards.add(t.values);
            });
            part(top::done);
            part(() -> {
                if (!facts.isEmpty() && !top.has(PLATFORMS))
                    throw new Malformed(top.where + " does not say which platforms it was made for");
            });
        }

        private void rows(Table top, String key, Consumer<Table> read) {
            part(() -> {
                for (Object row : top.list(key)) part(() -> read.accept(top.row(key, row)));
            });
        }

        /**
         * Reads one part, which adds what it holds only once all of it reads. One that does not is
         * refused, or left out where the section is written again ({@link #problems}).
         */
        private void part(Runnable read) {
            try {
                read.run();
            } catch (RuntimeException refused) {
                // Beside Malformed, a row's own checks (a digest that is none, a coordinate that does
                // not parse).
                String why = String.valueOf(refused.getMessage());
                if (problems == null) throw refused instanceof Malformed m ? m : new Malformed(why);
                problems.add(why);
            }
        }

        private void member(String id, Table t, List<String> platforms) {
            String digest = t.string(DIGEST);
            List<String> own = t.strings(PLATFORMS);
            facts.put(id, facts(t).withPlatforms(t.has(PLATFORMS) ? own : platforms, List.of()));
            if (digest != null) stated.put(id, digest);
        }

        private void artifactRow(Table t) {
            Table holders = t.table(MEMBERS);
            if (holders == null || holders.keys().isEmpty()) throw new Malformed(t.where + " names no members");
            Lockfile.Artifact row = artifact(t);
            Map<String, List<Scope>> taken = new TreeMap<>();
            for (String id : holders.keys()) {
                List<Scope> scopes = new ArrayList<>();
                for (String s : holders.strings(id)) scopes.add(Scope.fromCanonical(s));
                if (scopes.isEmpty()) throw new Malformed(holders.where + "." + id + " names no scope");
                taken.put(locked(id, t), scopes);
            }
            t.done();
            Map<String, EnumSet<Scope>> shared = shared(row);
            taken.forEach((id, scopes) -> take(shared, id, scopes));
        }

        private List<String> holders(Table row) {
            List<String> ids = row.strings(MEMBERS);
            if (ids.isEmpty()) throw new Malformed(row.where + " names no members");
            for (String id : ids) locked(id, row);
            return ids;
        }

        /** {@code id}, which has a table; or is given an empty one, no digest over it: a changed member. */
        private String locked(String id, Table row) {
            if (!facts.containsKey(id)) {
                if (problems == null)
                    throw new Malformed(row.where + " names the member " + id + ", which is not locked");
                facts.put(id, Lockfile.EMPTY);
            }
            return id;
        }

        /** The members that hold {@code a} and their scopes, to add to. */
        private Map<String, EnumSet<Scope>> shared(Lockfile.Artifact a) {
            if (a.isPartition()) {
                throw new IllegalArgumentException(a.name() + " is a workspace's partition row, not a member's");
            }
            Map<String, Object> data = data(a);
            return artifacts
                    .computeIfAbsent(Key.of(a.name(), a.version(), data), k -> Shared.of(k, a, data, new TreeMap<>()))
                    .holders();
        }

        private static void take(Map<String, EnumSet<Scope>> row, String member, Collection<Scope> scopes) {
            row.computeIfAbsent(member, k -> EnumSet.noneOf(Scope.class))
                    .addAll(scopes.isEmpty() ? List.of(Scope.MAIN) : scopes);
        }

        private Set<String> shared(Lockfile.PluginEntry p) {
            Map<String, Object> data = data(p);
            return plugins.computeIfAbsent(
                            Key.of(p.coordinate(), p.version(), data), k -> Shared.of(k, p, data, new TreeSet<>()))
                    .holders();
        }

        private Set<String> shared(ToolEntry t) {
            Map<String, Object> data = data(t);
            String name = t.url() != null ? t.url() : t.resolvedBy() != null ? t.resolvedBy() : t.coordinate();
            return tools.computeIfAbsent(
                            Key.of(Objects.requireNonNull(name), t.version(), data),
                            k -> Shared.of(k, t, data, new TreeSet<>()))
                    .holders();
        }

        private Set<String> shared(Lockfile.Unpublished u) {
            Map<String, Object> data = data(u);
            return unpublished
                    .computeIfAbsent(Key.of(u.name(), u.version(), data), k -> Shared.of(k, u, data, new TreeSet<>()))
                    .holders();
        }

        /** The platforms of every member. */
        private List<String> platforms() {
            Set<String> out = new TreeSet<>();
            for (Lockfile lock : facts.values()) out.addAll(lock.platforms());
            return List.copyOf(out);
        }

        /**
         * Each member's digest: over its settings, its platforms among them wherever they are
         * written, and its rows' own digests with its scopes, in order.
         */
        private Map<String, String> digests() {
            Map<String, StringBuilder> views = new HashMap<>();
            facts.forEach((id, lock) -> {
                Map<String, Object> settings = data(lock);
                settings.put(PLATFORMS, lock.platforms());
                views.put(id, new StringBuilder(MiniJson.write(settings)));
            });
            for (var shared : artifacts.values()) {
                shared.holders()
                        .forEach((id, scopes) ->
                                view(views, id, ARTIFACT, shared.digest()).append(scopes));
            }
            for (var shared : plugins.values()) {
                for (String id : shared.holders()) view(views, id, PLUGIN, shared.digest());
            }
            for (var shared : tools.values()) {
                for (String id : shared.holders()) view(views, id, TOOL, shared.digest());
            }
            for (var shared : unpublished.values()) {
                for (String id : shared.holders()) view(views, id, UNPUBLISHED, shared.digest());
            }
            Map<String, String> out = new HashMap<>();
            views.forEach((id, view) -> out.put(id, "sha256:" + Hashing.sha256Hex(view.toString())));
            return out;
        }

        private static StringBuilder view(Map<String, StringBuilder> views, String id, String kind, String digest) {
            return Objects.requireNonNull(views.get(id))
                    .append('\n')
                    .append(kind)
                    .append(' ')
                    .append(digest);
        }

        /** The members whose digest is not the one their table names, in id order. */
        List<String> changed() {
            Map<String, String> digests = digests();
            return facts.keySet().stream()
                    .filter(id -> !Objects.equals(digests.get(id), stated.get(id)))
                    .toList();
        }

        Map<String, Object> section() {
            Map<String, Object> out = new TreeMap<>();
            List<Object> rows = new ArrayList<>();
            for (var shared : artifacts.values()) {
                Map<String, Object> scopes = new TreeMap<>();
                shared.holders()
                        .forEach((id, in) ->
                                scopes.put(id, in.stream().map(Scope::canonical).toList()));
                rows.add(row(shared.data(), scopes));
            }
            if (!rows.isEmpty()) out.put(ARTIFACT, rows);
            List<Object> pluginRows = new ArrayList<>();
            for (var shared : plugins.values()) pluginRows.add(row(shared.data(), List.copyOf(shared.holders())));
            if (!pluginRows.isEmpty()) out.put(PLUGIN, pluginRows);
            List<Object> toolRows = new ArrayList<>();
            for (var shared : tools.values()) toolRows.add(row(shared.data(), List.copyOf(shared.holders())));
            if (!toolRows.isEmpty()) out.put(TOOL, toolRows);
            List<Object> lacking = new ArrayList<>();
            for (var shared : unpublished.values()) lacking.add(row(shared.data(), List.copyOf(shared.holders())));
            if (!lacking.isEmpty()) out.put(UNPUBLISHED, lacking);
            if (!facts.isEmpty()) {
                List<String> platforms = platforms();
                out.put(PLATFORMS, platforms);
                Map<String, Object> members = new TreeMap<>();
                Map<String, String> digests = digests();
                facts.forEach((id, lock) -> {
                    Map<String, Object> table = data(lock);
                    if (!lock.platforms().equals(platforms)) table.put(PLATFORMS, lock.platforms());
                    table.put(DIGEST, digests.get(id));
                    members.put(id, table);
                });
                out.put(MEMBERS, members);
            }
            return out;
        }

        private static Map<String, Object> row(Map<String, Object> row, Object holders) {
            Map<String, Object> out = new TreeMap<>(row);
            out.put(MEMBERS, holders);
            return out;
        }

        Map<String, Lockfile> members() {
            Map<String, List<Lockfile.Artifact>> rows = new HashMap<>();
            for (var shared : artifacts.values()) {
                // Members that take the row in the same scopes share one instance.
                Map<EnumSet<Scope>, Lockfile.Artifact> byScopes = new HashMap<>();
                shared.holders()
                        .forEach((id, scopes) -> rows.computeIfAbsent(id, k -> new ArrayList<>())
                                .add(byScopes.computeIfAbsent(scopes, in -> taken(shared.row(), in))));
            }
            Map<String, List<Lockfile.PluginEntry>> pluginRows = byMember(plugins.values());
            Map<String, List<ToolEntry>> toolRows = byMember(tools.values());
            Map<String, List<Lockfile.Unpublished>> lacking = byMember(unpublished.values());
            Map<String, Lockfile> out = new TreeMap<>();
            facts.forEach((id, lock) -> out.put(
                    id,
                    new Lockfile(
                            lock.kotlin(),
                            lock.scala(),
                            rows.getOrDefault(id, List.of()),
                            pluginRows.getOrDefault(id, List.of()),
                            toolRows.getOrDefault(id, List.of()),
                            lock.nativeMetadata(),
                            lock.variants(),
                            lock.platforms(),
                            lacking.getOrDefault(id, List.of()))));
            return out;
        }

        private static <T> Map<String, List<T>> byMember(Collection<Shared<T, Set<String>>> rows) {
            Map<String, List<T>> out = new HashMap<>();
            for (Shared<T, Set<String>> shared : rows) {
                for (String id : shared.holders()) {
                    out.computeIfAbsent(id, k -> new ArrayList<>()).add(shared.row());
                }
            }
            return out;
        }

        /** {@code a} in {@code scopes}, its sets in the order they are written. */
        private static Lockfile.Artifact taken(Lockfile.Artifact a, Collection<Scope> scopes) {
            return new Lockfile.Artifact(
                    a.name(),
                    a.version(),
                    a.source(),
                    a.checksum(),
                    a.path(),
                    List.copyOf(scopes),
                    sorted(a.deps()),
                    a.pinnedBy(),
                    sorted(a.excludedBy()),
                    List.of(),
                    a.licenses(),
                    sorted(a.addedBy()),
                    a.platforms());
        }
    }

    // ---- a row as data -----------------------------------------------------------------------

    private static Map<String, Object> data(Lockfile.Artifact a) {
        Map<String, Object> out = new TreeMap<>();
        out.put("name", a.name());
        out.put("version", a.version());
        out.put("source", a.source());
        put(out, "checksum", a.checksum());
        put(out, "path", a.path());
        put(out, "pinned-by", a.pinnedBy());
        put(out, "licenses", a.licenses());
        putAll(out, "platforms", a.platforms());
        putAll(out, "deps", sorted(a.deps()));
        putAll(out, "excluded-by", sorted(a.excludedBy()));
        putAll(out, "added-by", sorted(a.addedBy()));
        return out;
    }

    private static Lockfile.Artifact artifact(Table t) {
        for (String edge : t.strings("deps")) {
            if (edge.indexOf(' ') >= 0)
                throw new Malformed(t.where + " has a deps entry that is no module@version: " + edge);
        }
        return new Lockfile.Artifact(
                t.required("name"),
                t.required("version"),
                t.required("source"),
                t.string("checksum"),
                t.string("path"),
                List.of(),
                t.strings("deps"),
                t.string("pinned-by"),
                t.strings("excluded-by"),
                List.of(),
                t.has("licenses") ? t.strings("licenses") : null,
                t.strings("added-by"),
                t.strings("platforms"));
    }

    private static Map<String, Object> data(Lockfile.PluginEntry p) {
        Map<String, Object> out = new TreeMap<>();
        out.put("name", p.coordinate());
        out.put("version", p.version());
        put(out, "checksum", p.checksum());
        put(out, "source", p.source());
        putAll(out, "closure", p.closure());
        return out;
    }

    private static Lockfile.PluginEntry plugin(Table t) {
        return new Lockfile.PluginEntry(
                t.required("name"),
                t.required("version"),
                t.required("checksum"),
                t.string("source"),
                t.strings("closure"));
    }

    private static Map<String, Object> data(Lockfile.Unpublished u) {
        Map<String, Object> out = new TreeMap<>();
        out.put("name", u.name());
        out.put("version", u.version());
        out.put(PLATFORMS, u.platforms());
        putAll(out, "needed-by", u.neededBy());
        return out;
    }

    private static Lockfile.Unpublished unpublished(Table t) {
        List<String> platforms = t.strings(PLATFORMS);
        if (platforms.isEmpty()) throw new Malformed(t.where + " names no platforms");
        return new Lockfile.Unpublished(t.required("name"), t.required("version"), platforms, t.strings("needed-by"));
    }

    private static Map<String, Object> data(ToolEntry t) {
        Map<String, Object> out = new TreeMap<>();
        put(out, "name", t.coordinate());
        put(out, "version", t.version());
        // A URL's and a plugin's row are told by the key they are named under.
        if (t.url() == null && !t.isResolved() && !JAR.equals(t.type())) out.put("type", t.type());
        put(out, "classifier", t.classifier());
        put(out, "checksum", t.checksum());
        if (!t.sha256().isEmpty()) out.put("sha256", new TreeMap<String, Object>(t.sha256()));
        put(out, "url", t.url());
        putAll(out, "with", t.with());
        put(out, "managed-by", t.managedBy());
        putAll(out, "closure", t.closure());
        put(out, "resolved-by", t.resolvedBy());
        put(out, "inputs", t.inputs());
        put(out, "module", t.module());
        put(out, "plugin", t.plugin());
        return out;
    }

    private static final String JAR = "jar";
    private static final Pattern SHA256 = Pattern.compile("[0-9a-f]{64}");

    private static ToolEntry tool(Table t) {
        String url = t.string("url");
        String resolvedBy = t.string("resolved-by");
        String type = t.string("type");
        if (type != null && (url != null || resolvedBy != null)) throw new Malformed(t.where + " names a type");
        Map<String, String> sha256 = new TreeMap<>();
        Table digests = t.table("sha256");
        if (digests != null)
            for (String classifier : digests.keys()) sha256.put(classifier, digests.required(classifier));
        return new ToolEntry(
                t.string("name"),
                t.string("version"),
                url != null ? ToolEntry.FILE : resolvedBy != null ? ToolEntry.RESOLVED : type != null ? type : JAR,
                t.string("classifier"),
                t.string("checksum"),
                sha256,
                url,
                t.strings("with"),
                t.string("managed-by"),
                t.strings("closure"),
                resolvedBy,
                t.string("inputs"),
                t.string("module"),
                t.string("plugin"));
    }

    /** What a member's own table holds: {@code lock} less its rows and its platforms. */
    private static Map<String, Object> data(Lockfile lock) {
        Map<String, Object> out = new TreeMap<>();
        put(out, "kotlin", lock.kotlin());
        put(out, "scala", lock.scala());
        Lockfile.NativeMetadata pin = lock.nativeMetadata();
        if (pin != null) {
            Map<String, Object> table = new TreeMap<>();
            table.put("metadata-repository", pin.version());
            put(table, "checksum", pin.checksum());
            out.put("native", table);
        }
        Lockfile.VariantJdk variants = lock.variants();
        if (variants != null) {
            Map<String, Object> table = new TreeMap<>();
            table.put("jdk", (long) variants.jdk());
            if (variants.lowest() > 0) table.put("jdk-lowest", (long) variants.lowest());
            if (variants.highest() != Integer.MAX_VALUE) table.put("jdk-highest", (long) variants.highest());
            out.put("variants", table);
        }
        return out;
    }

    private static Lockfile facts(Table t) {
        Lockfile.NativeMetadata pin = null;
        Table nativeTable = t.table("native");
        if (nativeTable != null) {
            pin = new Lockfile.NativeMetadata(
                    nativeTable.required("metadata-repository"), nativeTable.string("checksum"));
            nativeTable.done();
        }
        Lockfile.VariantJdk variants = null;
        Table variantsTable = t.table("variants");
        if (variantsTable != null) {
            Integer jdk = variantsTable.number("jdk");
            if (jdk == null) throw new Malformed(variantsTable.where + " names no jdk");
            Integer lowest = variantsTable.number("jdk-lowest");
            Integer highest = variantsTable.number("jdk-highest");
            variants = new Lockfile.VariantJdk(
                    jdk, lowest == null ? 0 : lowest, highest == null ? Integer.MAX_VALUE : highest);
            variantsTable.done();
        }
        Lockfile out = new Lockfile(
                t.string("kotlin"),
                t.string("scala"),
                List.of(),
                List.of(),
                List.of(),
                pin,
                variants,
                List.of(),
                List.of());
        t.done();
        return out;
    }

    private static void put(Map<String, Object> out, String key, @Nullable Object value) {
        if (value != null) out.put(key, value);
    }

    private static void putAll(Map<String, Object> out, String key, List<String> values) {
        if (!values.isEmpty()) out.put(key, values);
    }

    private static List<String> sorted(List<String> values) {
        if (values.size() < 2) return values;
        List<String> out = new ArrayList<>(values);
        Collections.sort(out);
        return out;
    }

    /** One table of the tree: each key read by type, and none left unread ({@link #done}). */
    private static final class Table {
        private final String where;
        private final Map<?, ?> values;
        private final Set<String> read = new TreeSet<>();

        Table(String where, Map<?, ?> values) {
            this.where = where;
            this.values = values;
        }

        boolean has(String key) {
            return values.get(key) != null;
        }

        List<String> keys() {
            List<String> out = new ArrayList<>();
            for (Object k : values.keySet()) out.add(String.valueOf(k));
            return out;
        }

        private <T> @Nullable T value(String key, String expected, Function<Object, @Nullable T> as) {
            read.add(key);
            Object v = values.get(key);
            if (v == null) return null;
            T typed = as.apply(v);
            if (typed == null) throw new Malformed(where + "." + key + " is not " + expected);
            return typed;
        }

        @Nullable
        String string(String key) {
            return value(key, "a string", v -> v instanceof String s ? s : null);
        }

        String required(String key) {
            String s = string(key);
            if (s == null) throw new Malformed(where + " names no " + key);
            return s;
        }

        @Nullable
        Integer number(String key) {
            return value(key, "a whole number", v -> v instanceof Long n ? Math.toIntExact(n) : null);
        }

        @Nullable
        Table table(String key) {
            return value(key, "a table", v -> v instanceof Map<?, ?> m ? new Table(where + "." + key, m) : null);
        }

        /** {@code row}, one of {@code key}'s, as a table. */
        Table row(String key, Object row) {
            if (!(row instanceof Map<?, ?> m)) throw new Malformed(where + "." + key + " is not rows");
            Object name = m.get(GUARDS.equals(key) ? "pack" : "name");
            return new Table(name == null ? "a row of " + key : key + " " + name, m);
        }

        List<String> strings(String key) {
            List<?> list = list(key);
            List<String> out = new ArrayList<>(list.size());
            for (Object o : list) {
                if (!(o instanceof String s)) throw new Malformed(where + "." + key + " is not a list of strings");
                out.add(s);
            }
            return out;
        }

        private List<?> list(String key) {
            List<?> list = value(key, "a list", v -> v instanceof List<?> l ? l : null);
            return list == null ? List.of() : list;
        }

        /** Refuses a key nothing read. */
        void done() {
            for (String k : keys()) if (!read.contains(k)) throw new Malformed(where + " has the unknown key " + k);
        }
    }
}
