// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Errors;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.EffectivePomBuilder;
import cc.jumpkick.repo.Pom;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.run.JkThreads;
import cc.jumpkick.version.Versions;
import java.time.Duration;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Future;

/**
 * The exact pins a POM wrote below what another of its own dependencies asks for. Maven takes the
 * version nearest the project, so such a build runs on the older one; to jk a dependency's version
 * is a floor and {@code jk lock} refuses the pin. The row says it at import, with both names and the
 * line to write. Only the dependencies the POM declares are read, each one's effective POM as the
 * lock reads it next; what a dependency of theirs asks is the lock's to say.
 */
public final class PinFloors {

    /** The sweep's wall budget; what it has not read by then is one note. */
    private static final Duration BUDGET = Duration.ofSeconds(90);

    /** The scopes that one solve joins; a processor path is solved apart. */
    private static final List<Scope> SOLVED_TOGETHER =
            List.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED, Scope.RUNTIME, Scope.TEST, Scope.DEV, Scope.TEST_DEV);

    private PinFloors() {}

    /** {@code report} with a row for each pin of {@code root} and {@code modules} below such a floor. */
    public static ImportReport check(
            JkBuild root, Map<String, JkBuild> modules, ImportReport report, PomImporter importer) {
        return check(root, modules, report, importer.resolver.with(root.repositories()), Clock.SYSTEM, BUDGET);
    }

    static ImportReport check(
            JkBuild root,
            Map<String, JkBuild> modules,
            ImportReport report,
            RepoGroup repos,
            Clock clock,
            Duration budget) {
        Map<String, JkBuild> builds = new LinkedHashMap<>();
        builds.put("", root);
        builds.putAll(modules);
        Set<String> gavs = new LinkedHashSet<>();
        for (JkBuild build : builds.values()) {
            Map<String, Dependency> pins = pins(build);
            if (pins.size() > 1) pins.values().forEach(d -> gavs.add(gav(d)));
        }
        if (gavs.isEmpty()) return report;
        Map<String, String> unread = new LinkedHashMap<>();
        Map<String, List<Pom.Dep>> asked = read(gavs, repos, clock, budget, unread);

        ModuleRows rows = new ModuleRows();
        builds.forEach((module, build) -> {
            Map<String, Dependency> pins = pins(build);
            for (Floor floor : low(pins, asked).values()) {
                Dependency pin = floor.pin();
                String has = ((VersionSelector.Exact) pin.version()).version();
                rows.add(
                        module,
                        ImportReport.Severity.WARNING,
                        pin.module() + " is pinned at " + has + ", and " + floor.by() + " needs " + floor.version()
                                + ": Maven runs on the older one, jk lock refuses it. Write " + pin.module() + " "
                                + floor.version());
            }
        });
        ImportReport.Builder out = ImportReport.builder();
        for (ImportReport.Issue issue : report.issues()) {
            if (issue.severity() == ImportReport.Severity.ERROR) out.error(issue.message());
            else out.warning(issue.message());
        }
        rows.flush(out);
        if (!unread.isEmpty()) {
            Map.Entry<String, String> first = unread.entrySet().iterator().next();
            out.warning(
                    "the POM of " + first.getKey() + (unread.size() == 1 ? "" : " and " + (unread.size() - 1) + " more")
                            + " could not be read (" + first.getValue()
                            + "), so what it needs of the other pins is unchecked; jk lock checks it");
        }
        return out.build();
    }

    /** What a pin has to reach, and the dependency that asks for it. */
    private record Floor(Dependency pin, String version, String by) {}

    /** The pins of {@code pins} below the highest version another of them asks for, by module. */
    private static Map<String, Floor> low(Map<String, Dependency> pins, Map<String, List<Pom.Dep>> asked) {
        Map<String, Floor> out = new LinkedHashMap<>();
        for (Dependency by : pins.values()) {
            for (Pom.Dep needs : asked.getOrDefault(gav(by), List.of())) {
                String module = needs.groupId() + ":" + needs.artifactId();
                Dependency pin = pins.get(module);
                String version = PluginFacts.usable(needs.version());
                if (pin == null || version == null || !joins(needs) || excludes(by, needs)) continue;
                // A range is the solver's to weigh; a plain version is a floor.
                if (version.startsWith("[") || version.startsWith("(")) continue;
                String has = ((VersionSelector.Exact) pin.version()).version();
                if (Versions.compare(has, version) >= 0) continue;
                Floor known = out.get(module);
                if (known == null || Versions.compare(known.version(), version) < 0)
                    out.put(module, new Floor(pin, version, gav(by).replaceFirst(":([^:]*)$", " $1")));
            }
        }
        return out;
    }

    /** Whether a dependency of a dependency reaches the build that has it. */
    private static boolean joins(Pom.Dep d) {
        String scope = d.scope() == null || d.scope().isBlank() ? "compile" : d.scope();
        return !d.optional() && d.classifier() == null && (scope.equals("compile") || scope.equals("runtime"));
    }

    private static boolean excludes(Dependency by, Pom.Dep d) {
        return by.exclusions().contains(d.groupId() + ":" + d.artifactId())
                || by.exclusions().contains(d.groupId() + ":*")
                || by.exclusions().contains("*:*");
    }

    /** The plain jars {@code build} pins exactly, by module. */
    private static Map<String, Dependency> pins(JkBuild build) {
        Map<String, Dependency> out = new LinkedHashMap<>();
        for (Scope scope : SOLVED_TOGETHER) {
            for (Dependency d : build.dependencies().of(scope)) {
                if (DeclaredPins.exactRemoteVersion(d) != null && d.classifier() == null)
                    out.putIfAbsent(d.module(), d);
            }
        }
        return out;
    }

    private static String gav(Dependency d) {
        return d.module() + ":" + ((VersionSelector.Exact) d.version()).version();
    }

    /** What each of {@code gavs} depends on; one whose POM could not be read is in {@code unread} with the reason. */
    private static Map<String, List<Pom.Dep>> read(
            Set<String> gavs, RepoGroup repos, Clock clock, Duration budget, Map<String, String> unread) {
        var session = SessionContext.current();
        EffectivePomBuilder poms = new EffectivePomBuilder(repos);
        long deadline = clock.nanos() + budget.toNanos();
        Map<String, Future<List<Pom.Dep>>> pending = new LinkedHashMap<>();
        ExecutorService pool = JkThreads.atMost(DeclaredPins.walksInFlight());
        try {
            for (String gav : gavs) {
                pending.put(
                        gav,
                        pool.submit(() -> SessionContext.where(session, () -> {
                            if (clock.nanos() >= deadline)
                                throw new IllegalStateException("not reached within " + budget.toSeconds() + "s");
                            return poms.build(Coordinate.parse(gav)).dependencies();
                        })));
            }
        } finally {
            pool.shutdown();
        }
        Map<String, List<Pom.Dep>> out = new LinkedHashMap<>();
        for (Map.Entry<String, Future<List<Pom.Dep>>> e : pending.entrySet()) {
            try {
                out.put(e.getKey(), e.getValue().get());
            } catch (InterruptedException interrupted) {
                Thread.currentThread().interrupt();
                for (Future<List<Pom.Dep>> f : new ArrayList<>(pending.values())) f.cancel(true);
                return out;
            } catch (ExecutionException failed) {
                Throwable cause = failed.getCause() == null ? failed : failed.getCause();
                unread.put(e.getKey(), Errors.text(cause));
            }
        }
        return out;
    }
}
