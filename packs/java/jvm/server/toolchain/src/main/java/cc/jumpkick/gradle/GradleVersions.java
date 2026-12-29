// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.Versions;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * A Gradle version as Gradle means it, for both importers: dynamic ({@code 1.+}, {@code
 * latest.release}), strict ({@code 1.0!!}, {@code [1.0,2.0)!!1.5}) or with an artifact type behind it
 * ({@code 1.0@aar}). Each is a row, since none is written in jk.toml as it stands.
 */
final class GradleVersions {

    /** {@code 1.+}, {@code 1.2.+}: every version under the prefix, up to its next number. */
    private static final Pattern PREFIX = Pattern.compile("((?:\\d+\\.)*)(\\d{1,9})\\.\\+");

    private GradleVersions() {}

    /** The selector {@code declared} is for {@code module}; not blank. */
    static VersionSelector selector(String module, String declared, ImportReport.Builder report) {
        String version = declared.strip();
        int type = version.indexOf('@');
        if (type > 0) {
            typeDropped(module, version.substring(type + 1), report);
            version = version.substring(0, type);
        }
        int strict = version.indexOf("!!");
        if (strict > 0) {
            // [1.0,2.0)!!1.5: the version preferred inside the strict range is the one Gradle takes.
            String preferred = version.substring(strict + 2);
            String pin = preferred.isBlank() ? version.substring(0, strict) : preferred;
            report.warning(module + " " + version + " is strict; wrote " + pin + ", which jk holds as strictly");
            version = pin;
        }
        if (range(version)) return VersionSelector.parse(bracketed(version));
        if (!moves(version)) return VersionSelector.parse(version);
        String floating = "latest";
        Matcher prefix = PREFIX.matcher(version);
        if (prefix.matches()) {
            int last = Integer.parseInt(prefix.group(2));
            floating = "[" + prefix.group(1) + last + "," + prefix.group(1) + (last + 1) + ")";
        }
        report.warning(module + " " + version + " is dynamic; wrote " + floating + ", pinned by jk lock");
        return VersionSelector.parse(floating);
    }

    /**
     * The selector the dynamic {@code declared} ({@link #moves}) is where Gradle resolves the module
     * to {@code resolved}, its highest version on any class path of the project: that one. A build
     * that locks what it resolved (Gradle's lock files, Nebula's {@code dependencies.lock}) runs on
     * it and not on the newest. The range, as {@link #selector} has it, where {@code resolved} is
     * null. A range is written as what it resolves to too: Gradle takes the version a build prefers
     * within it, or one a rule left; and so is one that a platform or another library raised past what
     * is declared, for the range would refuse the version the others need.
     */
    static VersionSelector moving(
            String module, String declared, @Nullable String resolved, ImportReport.Builder report) {
        String version = declared.strip();
        if (resolved == null) return selector(module, version, report);
        report.warning(module + " " + version + " is dynamic; wrote " + resolved + ", which Gradle resolves it to");
        return VersionSelector.parse(resolved);
    }

    /** Whether {@code resolved} is one of the versions the dynamic {@code declared} takes; a range or {@code latest} may be any. */
    static boolean takes(String declared, String resolved) {
        String version = declared.strip();
        return version.startsWith("latest.")
                || range(version)
                || resolved.startsWith(version.substring(0, version.length() - 1));
    }

    /** Whether {@code version} is another one from day to day. */
    static boolean moves(String version) {
        return version.endsWith("+") || version.startsWith("latest.");
    }

    /** A version range in Maven's notation or Gradle's, which spells an open end {@code ]1.0} and {@code 2.0[} too. */
    private static final Pattern RANGE = Pattern.compile("[\\[(\\]].*,.*[\\])\\[]");

    static boolean range(String version) {
        return RANGE.matcher(version.strip()).matches();
    }

    private static String bracketed(String range) {
        String r = range.replace(" ", "");
        char open = r.charAt(0) == ']' ? '(' : r.charAt(0);
        char close = r.charAt(r.length() - 1) == '[' ? ')' : r.charAt(r.length() - 1);
        return open + r.substring(1, r.length() - 1) + close;
    }

    /**
     * The version Gradle resolves the version-less {@code d} to where nothing jk reads gives it that
     * one: a plugin does (the Kotlin plugin its own to every {@code org.jetbrains.kotlin} library), or
     * the metadata of another library (junit-jupiter's names junit-bom), or something raised it past
     * the build's own platform. Null when a platform, a constraint or the dependency-management
     * plugin of the build gives it, and when Gradle resolves it nowhere.
     */
    static @Nullable String unmanaged(GradleModel.Project p, GradleModel.Dependency d, ImportReport.Builder report) {
        String resolved = p.resolved().get(d.module());
        if (resolved == null || p.kotlinVersion() != null && d.group().equals("org.jetbrains.kotlin")) return resolved;
        if (p.managedVersions().containsKey(d.module())) return null;
        for (GradleModel.Configuration c : p.configurations()) {
            if (c.constraints().stream()
                    .anyMatch(k -> k.module().equals(d.module()) && !k.version().isBlank())) return null;
        }
        Set<String> supplied = p.supplied().getOrDefault(d.module(), Set.of());
        if (supplied.equals(Set.of(resolved))) return null;
        if (!supplied.isEmpty()) {
            report.warning(
                    d.module() + ", which the build's platforms give " + String.join(" and ", new TreeSet<>(supplied))
                            + ", resolves to " + resolved + " in Gradle; wrote " + resolved);
        }
        return resolved;
    }

    /**
     * The version to pin for {@code module} where the build says {@code version}: what Gradle
     * resolves it to, higher when a dependency of the graph asks for more, lower when a rule, a force
     * or a strict constraint holds it down. A row says it when the two differ.
     */
    static String resolvedOr(GradleModel.Project p, String module, String version, ImportReport.Builder report) {
        String resolved = p.resolved().get(module);
        if (resolved == null || resolved.equals(version)) return version;
        report.warning(module + " " + version + " resolves to " + resolved + " in Gradle; wrote " + resolved);
        return resolved;
    }

    /**
     * What a rule or a force of the build does to libraries it does not declare: the version each
     * comes out at, as {@code [java.managed-dependencies]} holds it, and a row for them and for what a
     * substitution replaced. {@code managed} has the entries written already. A version that is below
     * what another library asks for is written there for a declared one too: jk refuses the lock of a
     * plain pin that a dependency's need is above.
     */
    static List<String[]> ruled(
            GradleModel.Project p, Set<String> managed, boolean platformed, ImportReport.Builder report) {
        Set<String> declared = new HashSet<>();
        for (GradleModel.Configuration c : p.configurations())
            for (GradleModel.Dependency d : c.dependencies()) declared.add(d.module());
        List<String[]> out = new ArrayList<>();
        p.ruledVersions().forEach((module, version) -> {
            if (declared.contains(module) || managed.contains(module)) return;
            if (p.supplied().getOrDefault(module, Set.of()).contains(version)) return;
            if (p.substituted().values().stream().anyMatch(s -> !s.conflict() && s.by().equals(module + " " + version)))
                return;
            out.add(new String[] {module, version});
        });
        if (!out.isEmpty()) {
            report.warning("a rule, a force or a lock file of the build gives "
                    + String.join(", ", out.stream().map(r -> r[0] + " " + r[1]).toList())
                    + ": written to [java.managed-dependencies]");
        }
        out.addAll(besidePlatforms(p, declared, managed, out, report));
        // Beside a BOM these are among what is compared with it (ManagedVersions).
        List<String[]> overridden = p.overriddenVersions().entrySet().stream()
                .filter(e -> !platformed && !declared.contains(e.getKey()) && !managed.contains(e.getKey()))
                .map(e -> new String[] {e.getKey(), e.getValue()})
                .toList();
        if (!overridden.isEmpty()) {
            out.addAll(overridden);
            report.warning("dependencyManagement { } gives "
                    + String.join(
                            ", ",
                            overridden.stream().map(r -> r[0] + " " + r[1]).toList())
                    + ": written to [java.managed-dependencies]");
        }
        p.substituted()
                .forEach((module, s) -> report.warning("Gradle puts " + s.by() + " in the place of " + module
                        + (s.conflict() ? " (one capability, of which it keeps one library)" : " (a substitution rule)")
                        + ": not imported; declare it, and exclude " + module + " where it comes in"));
        Map<String, List<String>> held = new TreeMap<>();
        for (GradleModel.Held h : p.heldBack()) {
            if (managed.contains(h.module()) || out.stream().anyMatch(o -> o[0].equals(h.module()))) continue;
            // A range or a prefix is no version to compare with, and Gradle took one it holds.
            if (range(h.asked())
                    || moves(h.asked())
                    || !h.got().equals(p.resolved().get(h.module()))) continue;
            if (Versions.compare(h.asked(), h.got()) > 0)
                held.computeIfAbsent(h.module(), m -> new ArrayList<>()).add(h.asked());
        }
        held.forEach((module, asked) -> {
            String got = Objects.requireNonNull(p.resolved().get(module));
            out.add(new String[] {module, got});
            report.warning("Gradle holds " + module + " at " + got + ", where a library asks for "
                    + String.join(" and ", new TreeSet<>(asked)) + ": written to [java.managed-dependencies]");
        });
        return out;
    }

    /**
     * The libraries the project does not declare that run at another version than the highest its own
     * platforms give, which is jk's: an {@code enforcedPlatform} holds the version of its whole family
     * below another platform's, and a library or a project of the build asks for more than a platform gives.
     */
    private static List<String[]> besidePlatforms(
            GradleModel.Project p,
            Set<String> declared,
            Set<String> managed,
            List<String[]> written,
            ImportReport.Builder report) {
        Map<String, String> apart = new TreeMap<>();
        p.supplied().forEach((module, given) -> {
            String runs = p.running().getOrDefault(module, p.resolved().get(module));
            if (runs == null || declared.contains(module) || managed.contains(module)) return;
            if (written.stream().anyMatch(o -> o[0].equals(module))) return;
            if (!runs.equals(given.stream().max(Versions::compare).orElse(runs))) apart.put(module, runs);
        });
        if (apart.isEmpty()) return List.of();
        List<String[]> out = new ArrayList<>();
        apart.forEach((module, version) -> out.add(new String[] {module, version}));
        report.warning("Gradle takes "
                + String.join(", ", out.stream().map(r -> r[0] + " " + r[1]).toList())
                + ", which is not the version of the build's platforms jk would take (the highest): written to"
                + " [java.managed-dependencies]");
        return out;
    }

    static void typeDropped(String module, String type, ImportReport.Builder report) {
        report.warning(module + ": artifact type " + type + " dropped; JumpKick uses the jar");
    }
}
