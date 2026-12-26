// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import cc.jumpkick.guard.baseline.Observation;
import cc.jumpkick.guard.extract.SourceRoots;
import cc.jumpkick.guard.extract.WorkspaceFacts;
import cc.jumpkick.guard.facts.ClassFacts;
import cc.jumpkick.guard.rules.Allow;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.layout.ModuleLayout;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * {@code split-package}: one module owns each package. Read from every module's index in the
 * workspace lane; a package two modules both compile is a violation unless an {@code allow} names
 * the package with the reason it is legal. The fingerprint carries the module pair, so a split that
 * gains a third module is a new site; an allow whose package is no longer split is stale, red. A
 * run that compiled nothing of a module whose main sources declare the allow's package does not
 * judge that allow: it cannot see whether the split is still there.
 *
 * <p>A module whose share of a split package is generated code only — the package's directory sits
 * under a tree of sources the build generated ({@link WorkspaceFacts#generatedRoots}) and under none
 * of its source roots — does not claim it: processors such as Hilt write one package into every
 * module by design.
 */
final class SplitPackageEvaluator implements Evaluator {

    @Override
    public Evaluation evaluate(Rule rule, EvalContext ctx) {
        Map<String, Map<String, Path>> dirsByPackage = new TreeMap<>();
        Map<String, Set<Path>> packageDirs = ctx.workspace().packageModuleDirs(ctx.modules());
        for (var e : packageDirs.entrySet()) {
            for (Path dir : e.getValue()) {
                String module = WorkspaceModel.rel(ctx.root(), dir);
                if (!rule.applies(module)) continue;
                dirsByPackage.computeIfAbsent(e.getKey(), k -> new TreeMap<>()).put(module, dir);
            }
        }
        Map<String, Set<String>> modulesByPackage = new TreeMap<>();
        for (var e : dirsByPackage.entrySet()) {
            Set<String> owners = new TreeSet<>(e.getValue().keySet());
            if (owners.size() > 1) {
                for (var m : e.getValue().entrySet()) {
                    if (generatedOnly(ctx, m.getValue(), e.getKey())) owners.remove(m.getKey());
                }
            }
            modulesByPackage.put(e.getKey(), owners);
        }
        Map<Allow, Boolean> allowUsed = new LinkedHashMap<>();
        for (Allow a : rule.allow()) allowUsed.put(a, false);
        List<Observation> sites = new ArrayList<>();
        for (var e : modulesByPackage.entrySet()) {
            if (e.getValue().size() < 2) continue;
            Allow a = null;
            for (Allow candidate : rule.allow()) {
                if (candidate.in().equals(e.getKey()) || Rule.globMatches(candidate.in(), e.getKey())) a = candidate;
            }
            if (a != null) {
                allowUsed.put(a, true);
                continue;
            }
            sites.add(Observation.site(
                    e.getKey() + " | " + String.join(" + ", e.getValue()),
                    null,
                    0,
                    e.getKey() + " is declared by " + String.join(" + ", e.getValue())
                            + "; move it to one module, or allow it with a reason"));
        }
        Map<String, Long> population = Map.of("packages", (long) modulesByPackage.size());
        if (modulesByPackage.isEmpty())
            return new Evaluation(Outcome.BLIND, population, List.of(), "no module index to read");
        List<String> stale = new ArrayList<>();
        Unseen unseen = new Unseen(ctx, rule);
        for (var e : allowUsed.entrySet())
            if (!e.getValue() && !unseen.mayDeclare(e.getKey().in()))
                stale.add(e.getKey().in());
        if (!stale.isEmpty()) {
            return new Evaluation(
                    Outcome.STALE_ALLOW,
                    population,
                    sites,
                    "allow entries name packages that are no longer split: " + String.join(", ", stale));
        }
        return Evaluation.of(population, sites);
    }

    /**
     * The modules this run compiled nothing of ({@link WorkspaceFacts#unseenPackages}). An allow is
     * judged only by a lane that saw every module that may own its package: while one of these
     * declares a matching package in its sources, the split may still be there, and calling the allow
     * stale would be a guess.
     */
    private static final class Unseen {
        private final WorkspaceFacts workspace;
        private final List<Path> modules = new ArrayList<>();
        private @Nullable Set<String> packages;

        Unseen(EvalContext ctx, Rule rule) {
            this.workspace = ctx.workspace();
            for (Path m : ctx.modules()) {
                if (rule.applies(WorkspaceModel.rel(ctx.root(), m))) modules.add(m);
            }
        }

        /** Whether a package {@code in} names is in the sources of one of them. */
        boolean mayDeclare(String in) {
            Set<String> declared = packages;
            if (declared == null) packages = declared = workspace.unseenPackages(modules);
            for (String pkg : declared) {
                if (pkg.equals(in) || Rule.globMatches(in, pkg)) return true;
            }
            return false;
        }
    }

    /** Whether {@code c}'s source file is under one of the module's generated trees and none of its source roots. */
    static boolean generated(EvalContext ctx, Path moduleDir, ClassFacts c) {
        List<Path> roots = ctx.workspace().generatedRoots(moduleDir);
        if (roots.isEmpty()) return false;
        String tail = SourceRoots.tail(c);
        return tail != null
                && roots.stream().anyMatch(r -> Files.isRegularFile(r.resolve(tail)))
                && SourceRoots.rootHolding(moduleDir, tail) == null;
    }

    /** Whether {@code pkg}'s directory is under one of the module's generated trees and none of its source roots. */
    static boolean generatedOnly(EvalContext ctx, Path moduleDir, String pkg) {
        String pkgPath = pkg.replace('.', '/');
        if (pkgPath.isEmpty()) return false;
        for (Path root : SourceRoots.roots(moduleDir, ModuleLayout.isCompact(moduleDir))) {
            if (Files.isDirectory(root.resolve(pkgPath))) return false;
        }
        for (Path root : ctx.workspace().generatedRoots(moduleDir)) {
            if (Files.isDirectory(root.resolve(pkgPath))) return true;
        }
        return false;
    }
}
