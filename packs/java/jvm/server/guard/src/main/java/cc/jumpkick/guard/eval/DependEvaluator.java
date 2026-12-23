// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.JavaTable;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.deny.PolicyChecker;
import cc.jumpkick.guard.baseline.Observation;
import cc.jumpkick.guard.rules.Allow;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.lock.LocalInstallRows;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.lock.MemberRows;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;
import org.tomlj.Toml;
import org.tomlj.TomlParseResult;
import org.tomlj.TomlPosition;
import org.tomlj.TomlTable;

/**
 * {@code depend}: policy over what the manifests declare and what the lock resolved. Model
 * substrate, so it runs at plan time in microseconds — and it is the one kind that also runs at
 * mutation time: {@link #evaluateProposed} takes the manifest text {@code jk add} is about to write
 * and judges it before the write.
 *
 * <p>Arms: {@code ban} (declared or resolved coordinates that may not appear), {@code coordinate}
 * with {@code only-in} / {@code never-in} (scope placement), {@code require} (version floors over
 * the resolved lock), {@code convergence} (one version per artifact), {@code no-dynamic} (no floating
 * selector), {@code no-snapshot} (a {@code -SNAPSHOT} a local install served passes a developer's
 * build and is refused under {@code CI}, {@code jk release} and {@code jk publish}: {@link
 * LocalInstallRows}), {@code licenses} ({@code forbid} globs over the licences the lock records from
 * each artifact's POM).
 */
final class DependEvaluator implements Evaluator {

    /** One module's declared dependencies, by scope, and the parsed manifest that places them. */
    record Manifest(
            String module,
            Map<Scope, List<Dependency>> byScope,
            @Nullable TomlParseResult toml) {

        /** The 1-based line of {@code d} in its {@code [scope]} table; 0 when it cannot be placed. */
        int line(Scope scope, Dependency d) {
            if (toml == null) return 0;
            TomlPosition at = toml.inputPositionOf(List.of(JavaTable.NAME, scope.tomlSection(), d.library()));
            return at == null ? 0 : at.line();
        }
    }

    @Override
    public Evaluation evaluate(Rule rule, EvalContext ctx) throws IOException {
        List<Manifest> manifests = new ArrayList<>();
        Path rootManifest = ManifestPaths.manifestIn(ctx.root());
        if (Files.isRegularFile(rootManifest))
            manifests.add(manifest("", JkBuildParser.parse(rootManifest), Files.readString(rootManifest)));
        for (Path m : ctx.modules()) {
            Path f = ManifestPaths.manifestIn(m);
            if (Files.isRegularFile(f))
                manifests.add(manifest(WorkspaceModel.rel(ctx.root(), m), JkBuildParser.parse(f), Files.readString(f)));
        }
        Path lockFile = ctx.root().resolve(ManifestPaths.LOCK);
        Lockfile lock = readsLock(rule) && Files.isRegularFile(lockFile) ? LockfileReader.read(lockFile) : null;
        return judge(rule, manifests, lock);
    }

    /**
     * The mutation-time entry: {@code proposed} is the manifest text about to be written for {@code
     * module}, whose {@code jk.toml} is {@code file}. It is read as {@code jk guard} reads that file,
     * with what it inherits, and judged through {@link #judge}: a test-scope add is judged in its
     * own table, and a scoped rule never reads the workspace lock's rows.
     */
    static Evaluation evaluateProposed(Rule rule, String module, Path file, String proposed, @Nullable Lockfile lock) {
        return judge(rule, List.of(manifest(module, JkBuildParser.parse(proposed, file), proposed)), lock);
    }

    /**
     * Whether {@code rule} reads the lock. The lock is workspace-wide and names no module, so only
     * an unscoped rule reads it: a row's scopes are the union over every module that declares it,
     * and a ban scoped to one module would read another module's main-scope junit as its own.
     */
    static boolean readsLock(Rule rule) {
        return rule.scope().isEmpty();
    }

    /**
     * {@code rule} over what it reads of the manifests and lock on offer: the manifests of the
     * modules in its scope, and the lock only when {@link #readsLock}. The one place both the
     * build's evaluation and the mutation-time check decide what a rule sees.
     */
    static Evaluation judge(Rule rule, List<Manifest> manifests, @Nullable Lockfile lock) {
        List<Manifest> read =
                manifests.stream().filter(m -> rule.applies(m.module())).toList();
        return evaluate(rule, read, readsLock(rule) ? lock : null);
    }

    static Manifest manifest(String module, JkBuild build, String text) {
        return new Manifest(module, build.dependencies().byScope(), Toml.parse(text));
    }

    static Evaluation evaluate(Rule rule, List<Manifest> manifests, @Nullable Lockfile lock) {
        // Asked of the request only when a local install's snapshot is met: no other row reads it.
        return judge(
                rule,
                manifests,
                lock,
                () -> LocalInstallRows.shipping(
                        BuildEnv::get, SessionContext.current().releaseVerb()));
    }

    /**
     * As {@link #evaluate(Rule, List, Lockfile)}, {@code shipping} naming who may not take a
     * snapshot a local install served ({@link LocalInstallRows#shipping}), null for a developer's
     * build, which takes it: the inner loop of a library built and consumed on one machine.
     */
    static Evaluation evaluate(
            Rule rule, List<Manifest> manifests, @Nullable Lockfile lock, @Nullable String shipping) {
        return judge(rule, manifests, lock, () -> shipping);
    }

    private static Evaluation judge(Rule rule, List<Manifest> manifests, @Nullable Lockfile lock, Shipping shipping) {
        TomlTable t = rule.table();
        Policy policy = Policy.read(t);
        if (!policy.ban().isEmpty() && rule.instead() == null)
            return Evaluation.failed("`ban` needs `instead`: the sanctioned coordinate an agent switches to");
        if (policy.coordinate() != null
                && policy.onlyIn().isEmpty()
                && policy.neverIn().isEmpty()) return Evaluation.failed("`coordinate` needs `only-in` or `never-in`");
        if (t.contains("licenses") && policy.forbidLicenses().isEmpty()) {
            return Evaluation.failed("licenses: needs `forbid = [SPDX globs]`, e.g. forbid = [\"GPL-*\", \"AGPL-*\"]");
        }
        if (policy.require() != null) {
            for (var e : policy.require().entrySet()) {
                if (!VersionRanges.valid(e.getValue()))
                    return Evaluation.failed("require: `" + e.getKey() + " = \"" + e.getValue()
                            + "\"` is not a version range (>=x, >x, <=x, <x, =x, comma-separated)");
            }
        }

        Scan scan = new Scan(rule, policy, shipping);
        scan.manifests(manifests);
        if (lock != null) {
            scan.lock(lock);
            if (!policy.forbidLicenses().isEmpty() && !scan.licencesRecorded) {
                return Evaluation.notEvaluated("licenses: this lock records no licences; run jk lock to record them");
            }
        } else if (policy.require() != null
                || policy.convergence()
                || !policy.forbidLicenses().isEmpty()) {
            return Evaluation.notEvaluated(
                    rule.scope().isEmpty()
                            ? "no lockfile; run jk lock first"
                            : "require/convergence/licenses read the lock, which is workspace-wide; drop `scope` from this rule");
        }
        return scan.finish();
    }

    /** Who may not take a snapshot a local install served: {@link LocalInstallRows#shipping}, asked when one is met. */
    @FunctionalInterface
    private interface Shipping {
        @Nullable
        String who();
    }

    /** The rule's arms as written. */
    private record Policy(
            List<String> ban,
            @Nullable String coordinate,
            List<String> onlyIn,
            List<String> neverIn,
            @Nullable Map<String, String> require,
            boolean convergence,
            boolean noDynamic,
            boolean noSnapshot,
            Set<Scope> scopes,
            List<String> forbidLicenses) {

        static Policy read(TomlTable t) {
            TomlTable requireTable = t.getTable("require");
            // toMap, not getString(key): a key like "org.apache.logging.log4j:*" is not a dotted path.
            Map<String, String> require = null;
            if (requireTable != null) {
                require = new TreeMap<>();
                for (var e : requireTable.toMap().entrySet()) require.put(e.getKey(), String.valueOf(e.getValue()));
            }
            return new Policy(
                    ForbidEvaluator.strings(t, "ban"),
                    t.isString("coordinate") ? String.valueOf(t.getString("coordinate")) : null,
                    ForbidEvaluator.strings(t, "only-in"),
                    ForbidEvaluator.strings(t, "never-in"),
                    require,
                    Boolean.TRUE.equals(t.getBoolean("convergence")),
                    Boolean.TRUE.equals(t.getBoolean("no-dynamic")),
                    Boolean.TRUE.equals(t.getBoolean("no-snapshot")),
                    DependEvaluator.scopes(ForbidEvaluator.strings(t, "scopes")),
                    t.getTable("licenses") == null
                            ? List.of()
                            : ForbidEvaluator.strings(Objects.requireNonNull(t.getTable("licenses")), "forbid"));
        }
    }

    /** One evaluation's walk over the manifests and the lock: the policy, and the sites and counts it leaves. */
    private static final class Scan {
        private final Rule rule;
        private final Policy p;
        private final Shipping shipping;
        private final Map<Allow, Boolean> allowUsed = new LinkedHashMap<>();
        private final List<Observation> out = new ArrayList<>();
        private long declared = 0;
        private long artifacts = 0;

        Scan(Rule rule, Policy p, Shipping shipping) {
            this.rule = rule;
            this.p = p;
            this.shipping = shipping;
            for (Allow a : rule.allow()) allowUsed.put(a, false);
        }

        void manifests(List<Manifest> manifests) {
            for (Manifest m : manifests) {
                for (var e : m.byScope().entrySet()) {
                    Scope scope = e.getKey();
                    if (!p.scopes().isEmpty() && !p.scopes().contains(scope)) continue;
                    for (Dependency d : e.getValue()) declared(m, scope, d);
                }
            }
        }

        private void declared(Manifest m, Scope scope, Dependency d) {
            declared++;
            String ga = d.module();
            Allow allow = allowing(rule.allow(), m.module(), ga);
            if (allow != null) allowUsed.put(allow, true);
            String where = (m.module().isEmpty() ? "root" : m.module()) + " [" + scope.tomlTable() + "]";
            String file = (m.module().isEmpty() ? "" : m.module() + "/") + ManifestPaths.MANIFEST;
            int line = m.line(scope, d);
            for (String b : p.ban()) {
                if (coordMatches(b, ga)) {
                    if (allow == null)
                        out.add(Observation.site(
                                where + " " + ga,
                                file,
                                line,
                                ga + " is banned (declared in " + (m.module().isEmpty() ? "root" : m.module()) + " ["
                                        + scope.tomlTable() + "])"));
                }
            }
            if (p.coordinate() != null && coordMatches(p.coordinate(), ga)) {
                boolean bad = (!p.onlyIn().isEmpty()
                                && !p.onlyIn().contains(scope.tomlSection())
                                && !p.onlyIn().contains(scope.canonical()))
                        || p.neverIn().contains(scope.tomlSection())
                        || p.neverIn().contains(scope.canonical());
                if (bad && allow == null) {
                    out.add(Observation.site(
                            where + " " + ga,
                            file,
                            line,
                            ga + " in [" + scope.tomlTable() + "]"
                                    + (p.onlyIn().isEmpty()
                                            ? ""
                                            : "; allowed only in " + String.join(", ", p.onlyIn()))));
                }
            }
            if (p.noDynamic()
                    && !(d.version() instanceof VersionSelector.Exact)
                    && !d.isWorkspace()
                    && !d.isPath()
                    && !d.isGit()) {
                if (allow == null)
                    out.add(Observation.site(
                            "dynamic " + where + " " + ga,
                            file,
                            line,
                            ga + " = \"" + d.version().raw() + "\" floats; pin it"));
            }
            if (p.noSnapshot() && d.version() instanceof VersionSelector.Snapshot && allow == null) {
                out.add(Observation.site("snapshot " + where + " " + ga, file, line, ga + " selects a snapshot"));
            }
        }

        /** Whether any row the rule read records its licences; a lock written before they were recorded has none. */
        boolean licencesRecorded;

        void lock(Lockfile lock) {
            List<Lockfile.Artifact> rows = new ArrayList<>();
            for (Lockfile.Artifact a : lock.artifacts()) {
                if (!p.scopes().isEmpty() && a.scopes().stream().noneMatch(p.scopes()::contains)) continue;
                artifacts++;
                rows.add(a);
                resolved(a, ga(a.name()));
                if (!p.forbidLicenses().isEmpty()) licences(a);
            }
            if (p.convergence()) convergence(rows);
        }

        /**
         * A row is refused when every licence it offers matches a forbidden glob: a dual-licensed
         * artifact with one acceptable licence passes, one with none recorded is not judged.
         */
        private void licences(Lockfile.Artifact a) {
            List<String> licences = a.licenses();
            if (licences == null) return;
            licencesRecorded = true;
            if (licences.isEmpty()) return;
            for (String licence : licences) {
                if (p.forbidLicenses().stream().noneMatch(g -> PolicyChecker.licenceMatches(g, licence))) return;
            }
            String ga = ga(a.name());
            if (allowing(rule.allow(), "", ga) instanceof Allow allow) {
                allowUsed.put(allow, true);
                return;
            }
            out.add(Observation.site(
                    "licence " + ga + "@" + a.version(),
                    ManifestPaths.LOCK,
                    0,
                    ga + " " + a.version() + " is licensed " + String.join(" / ", licences)
                            + ", which this rule forbids"));
        }

        /**
         * One version per artifact within every set of rows one classpath reads: the workspace's
         * plain rows, then each partitioned member's view of the lock. A member's own row beside
         * the workspace's is one classpath's version and another's, not two on one; an artifact
         * diverging in several views is one observation. Each view is judged as two classpaths,
         * the build's and the annotation processors': the processor graph is solved on its own, so
         * Error Prone's annotations at one version beside Guava's at another are two paths, not a
         * conflict.
         */
        private void convergence(List<Lockfile.Artifact> rows) {
            Set<String> reported = new TreeSet<>();
            classpaths(rows.stream().filter(a -> !a.isPartition()).toList(), "", reported);
            Set<String> members = new TreeSet<>();
            for (Lockfile.Artifact a : rows) members.addAll(a.members());
            for (String member : members) classpaths(MemberRows.narrow(rows, member), member, reported);
        }

        private void classpaths(List<Lockfile.Artifact> view, String member, Set<String> reported) {
            divergence(view.stream().filter(a -> !onlyProcessor(a)).toList(), member, reported);
            divergence(view.stream().filter(Scan::processor).toList(), member, reported);
        }

        /** The scopes solved in the processor graph: what javac runs, never what it compiles against. */
        private static final Set<Scope> PROCESSOR_SCOPES = Set.of(Scope.PROCESSOR, Scope.TEST_PROCESSOR);

        private static boolean processor(Lockfile.Artifact a) {
            return a.scopes().stream().anyMatch(PROCESSOR_SCOPES::contains);
        }

        private static boolean onlyProcessor(Lockfile.Artifact a) {
            return !a.scopes().isEmpty() && a.scopes().stream().allMatch(PROCESSOR_SCOPES::contains);
        }

        private void divergence(List<Lockfile.Artifact> view, String member, Set<String> reported) {
            Map<String, Set<String>> versionsByGa = new TreeMap<>();
            for (Lockfile.Artifact a : view) {
                versionsByGa.computeIfAbsent(ga(a.name()), k -> new TreeSet<>()).add(a.version());
            }
            for (var e : versionsByGa.entrySet()) {
                if (e.getValue().size() < 2 || !reported.add(e.getKey())) continue;
                if (allowing(rule.allow(), "", e.getKey()) != null) continue;
                out.add(Observation.site(
                        "convergence " + e.getKey(),
                        ManifestPaths.LOCK,
                        0,
                        e.getKey() + " resolves to " + e.getValue().size() + " versions"
                                + (member.isEmpty() ? "" : " for " + member) + ": "
                                + String.join(", ", e.getValue())));
            }
        }

        private void resolved(Lockfile.Artifact a, String ga) {
            Allow allow = allowing(rule.allow(), "", ga);
            if (allow != null) allowUsed.put(allow, true);
            for (String b : p.ban()) {
                if (coordMatches(b, ga) && allow == null) {
                    out.add(Observation.site(
                            "lock " + ga,
                            ManifestPaths.LOCK,
                            0,
                            ga + "@" + a.version() + " is banned (resolved through the lock"
                                    + (a.pinnedBy() != null ? ", pinned by " + a.pinnedBy() : "") + ")"));
                }
            }
            if (p.require() != null) {
                for (var e : p.require().entrySet()) {
                    if (!coordMatches(e.getKey(), ga)) continue;
                    String spec = e.getValue();
                    if (!VersionRanges.satisfies(a.version(), spec) && allow == null) {
                        out.add(Observation.site(
                                "floor " + ga,
                                ManifestPaths.LOCK,
                                0,
                                ga + "@" + a.version() + " is below the floor " + spec));
                    }
                }
            }
            if (p.noSnapshot() && a.version().toUpperCase(Locale.ROOT).endsWith("-SNAPSHOT") && allow == null) {
                if (!RepositorySpec.LOCAL_INSTALL.equals(a.source())) {
                    out.add(Observation.site(
                            "snapshot lock " + ga, ManifestPaths.LOCK, 0, ga + "@" + a.version() + " is a snapshot"));
                } else {
                    // A developer's build takes a local install (the build says so once); what ships
                    // or is checked for everyone may not, since no other machine has its bytes.
                    String who = shipping.who();
                    if (who != null) {
                        out.add(Observation.site(
                                "snapshot lock " + ga,
                                ManifestPaths.LOCK,
                                0,
                                LocalInstallRows.snapshotRefusal(ga, a.version(), who)));
                    }
                }
            }
        }

        Evaluation finish() {
            Map<String, Long> population = Map.of("declared", declared, "artifacts", artifacts);
            List<String> stale = new ArrayList<>();
            for (var e : allowUsed.entrySet())
                if (!e.getValue()) stale.add(e.getKey().in());
            if (!stale.isEmpty() && declared + artifacts > 0) {
                return new Evaluation(
                        Outcome.STALE_ALLOW,
                        population,
                        out,
                        "allow entries matched nothing: " + String.join(", ", stale));
            }
            return Evaluation.of(population, out);
        }
    }

    /** {@code group:artifact} of a lock name {@code group:artifact:type:classifier}. */
    static String ga(String lockName) {
        String[] p = lockName.split(":");
        return p.length >= 2 ? p[0] + ":" + p[1] : lockName;
    }

    /** {@code g:a} against a spec with {@code *} in group or artifact. */
    static boolean coordMatches(String spec, String ga) {
        if (spec.equals(ga)) return true;
        if (!spec.contains("*")) return false;
        return Rule.globMatches(spec.replace(":", "/"), ga.replace(":", "/"));
    }

    private static Set<Scope> scopes(List<String> names) {
        Set<Scope> out = new TreeSet<>();
        for (String n : names) {
            for (Scope s : Scope.values())
                if (s.tomlSection().equals(n) || s.canonical().equals(n)) out.add(s);
        }
        return out;
    }

    private static @Nullable Allow allowing(List<Allow> allow, String module, String ga) {
        for (Allow a : allow) {
            if (a.in().equals(ga) || coordMatches(a.in(), ga)) return a;
            if (!module.isEmpty() && (a.in().equals(module) || Rule.globMatches(a.in(), module))) return a;
        }
        return null;
    }
}
