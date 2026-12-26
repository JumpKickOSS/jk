// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Scope;
import cc.jumpkick.repo.EffectivePomBuilder;
import cc.jumpkick.repo.Pom;
import java.io.IOException;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import org.jspecify.annotations.Nullable;

/**
 * Which {@code <type>pom</type>} dependencies are aggregators: POMs with no jar and libraries of
 * their own, which Maven puts on the class path of whoever depends on the POM ({@code
 * ojdbc17-production}). jk's row for one is an ordinary dependency, whose own are resolved as Maven
 * resolves them; a platform would lose them.
 */
final class PomAggregators {

    private final EffectivePomBuilder poms;
    private final @Nullable ReactorModelResolver reactor;
    private final ImportReport.Builder report;
    private final Map<String, Boolean> read = new ConcurrentHashMap<>();

    /** {@code reactor}'s own aggregators are left to {@link SiblingEdges}, which writes out what they bring. */
    PomAggregators(RepoModelResolver resolver, @Nullable ReactorModelResolver reactor, ImportReport.Builder report) {
        this.poms = new EffectivePomBuilder(resolver.repos());
        this.reactor = reactor;
        this.report = report;
    }

    boolean bringsLibraries(Pom.Dep dep) {
        String version = PluginFacts.usable(dep.version());
        if (version == null) return false;
        String gav = dep.module() + ":" + version;
        if (reactor != null && reactor.contains(gav)) return false;
        return read.computeIfAbsent(gav, k -> reads(dep, version));
    }

    private boolean reads(Pom.Dep dep, String version) {
        try {
            return poms.build(Coordinate.of(dep.groupId(), dep.artifactId(), version)).dependencies().stream()
                    .anyMatch(PomAggregators::passedOn);
        } catch (IOException | RuntimeException unread) {
            report.warning(dep.module() + ": its POM could not be read (" + unread.getMessage()
                    + "), so what it brings is not known; if it is no BOM, move it to [java.dependencies]");
            return false;
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new RepoModelResolver.ReadInterrupted("interrupted reading " + dep.module());
        }
    }

    /** Whether a dependent gets {@code dep} too: compile and runtime ones that are not optional. */
    private static boolean passedOn(Pom.Dep dep) {
        Scope scope = DependencyMapping.scope(dep.scope());
        return !dep.optional() && (scope == Scope.MAIN || scope == Scope.RUNTIME);
    }
}
