// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.config.JavaRelease;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.TestJdkSpec;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.apache.maven.model.Activation;
import org.apache.maven.model.Dependency;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.Profile;
import org.jspecify.annotations.Nullable;

/**
 * The JDK lines an imported module is valid on, when its import folded in a profile Maven
 * activated by a {@code <jdk>} activation: Maven on a JDK outside that profile's range reads
 * another build (commons-text: {@code java-11-21} brings GraalJS 22.3.5, {@code java-22-up} 25.0.1,
 * and the older engine finds no script engine on JDK 25). The import read the build as one JDK
 * ({@link ImportJdk}); every profile active by {@code <jdk>} there, in the module's POM or an
 * ancestor's, bounds the lines on which the same profiles are active, and the tests are held to
 * those lines: {@code [java.test] jdk = { version = "17", through = "21", required = true }} (a
 * lower bound alone raises the tests' line, {@code jdk = 21}, which already never runs below it).
 * The compile is left alone: {@code --release} makes it the same on any newer JDK. Profiles
 * inactive on the import's JDK do not narrow it: what they would add is not in the imported build;
 * nor do folded profiles that reach nothing the tests run on ({@link #reachesTests}).
 *
 * <p>Maven's {@code <jdk>} forms, read at feature-release granularity, as the import's JDK is a
 * general-availability one of its line ({@code java.version} {@code 17}): a prefix ({@code 17},
 * {@code 1.8}) is that line; {@code !1.8} every line but that one; a range ({@code [11,22)},
 * {@code (,24)}, {@code [22,)}) or a union of ranges ({@code [1.8,11),[17,)}), of which the one
 * holding the import's JDK counts. An exclusive lower bound admits its line's updates (as {@link
 * ImportJdk} reads an enforcer range); an inclusive upper bound its line.
 */
final class FoldedJdkRange {

    private FoldedJdkRange() {}

    /** A bound this far off ({@code [11,2000)}) names no JDK line: the range is open there. */
    static final int NO_LINE = 100;

    private static final Pattern RANGE = Pattern.compile("([\\[(])([^\\])]*)([\\])])");

    /** Lines {@code low} through {@code high} ({@link TestJdkSpec#OPEN}: no upper end). */
    record Lines(int low, int high) {
        Lines intersect(Lines o) {
            return new Lines(Math.max(low, o.low), Math.min(high, o.high));
        }

        boolean holds(int feature) {
            return feature >= low && feature <= high;
        }

        String describe() {
            if (high == TestJdkSpec.OPEN) return low + " and later";
            return low == high ? Integer.toString(low) : low + " to " + high;
        }
    }

    /**
     * The lines around {@code jdk} on which {@code activation} (a {@code <jdk>} value) holds as it
     * does on {@code jdk}, or null when it does not hold on {@code jdk} or does not read as a JDK.
     */
    static @Nullable Lines around(String activation, int jdk) {
        String a = activation.strip();
        if (a.isEmpty()) return null;
        if (a.startsWith("!")) {
            int f = ImportJdk.feature(a.substring(1).strip());
            if (f <= 0 || f == jdk) return null;
            return jdk > f ? new Lines(f + 1, TestJdkSpec.OPEN) : new Lines(1, f - 1);
        }
        if (a.startsWith("[") || a.startsWith("(")) {
            Matcher m = RANGE.matcher(a);
            while (m.find()) {
                String[] bounds = m.group(2).split(",", -1);
                String lowText = bounds[0].strip();
                String highText = bounds.length > 1 ? bounds[1].strip() : lowText;
                int low = lowText.isEmpty() ? 1 : ImportJdk.feature(lowText);
                int high;
                if (highText.isEmpty()) {
                    high = TestJdkSpec.OPEN;
                } else {
                    int f = ImportJdk.feature(highText);
                    // [11,2000) stands for "11 and later": no line that far off bounds anything.
                    high = f >= NO_LINE ? TestJdkSpec.OPEN : m.group(3).equals("]") ? f : f - 1;
                }
                if (low <= 0 || high <= 0) continue;
                Lines lines = new Lines(low, high);
                if (lines.holds(jdk)) return lines;
            }
            return null;
        }
        int f = ImportJdk.feature(a);
        return f > 0 && f == jdk ? new Lines(f, f) : null;
    }

    /** A folded profile, {@code id (jdk …)[ of g:a:v]}, and the lines it holds on. */
    record Bound(String profile, Lines lines) {}

    /** The lines the module's folded profiles hold on, and the profiles. */
    record Folded(Lines lines, List<Bound> profiles) {
        /** The profiles that bound the lines past {@code line} (the rest hold on every line from it). */
        String bounding(int line) {
            List<String> out = new ArrayList<>();
            for (Bound b : profiles) {
                if (b.lines().high() != TestJdkSpec.OPEN || b.lines().low() > line) out.add(b.profile());
            }
            return String.join(", ", out);
        }
    }

    /** What {@code em}'s profiles active by {@code <jdk>} bound it to; empty when none is. */
    static Optional<Folded> of(EffectiveModel em) {
        int jdk = em.jdk();
        Lines lines = new Lines(1, TestJdkSpec.OPEN);
        List<Bound> profiles = new ArrayList<>();
        Set<String> versions = versionProperties(em);
        for (Profile p : em.activeProfiles()) lines = fold(p, jdk, lines, profiles, "", versions);
        for (Map.Entry<String, List<Profile>> e : em.ancestorProfiles().entrySet()) {
            for (Profile p : e.getValue()) lines = fold(p, jdk, lines, profiles, " of " + e.getKey(), versions);
        }
        return profiles.isEmpty() ? Optional.empty() : Optional.of(new Folded(lines, List.copyOf(profiles)));
    }

    private static Lines fold(
            Profile p, int jdk, Lines lines, List<Bound> profiles, String where, Set<String> versionProperties) {
        Activation a = p.getActivation();
        String value = a == null ? null : PluginFacts.usable(a.getJdk());
        if (value == null || !reachesTests(p, versionProperties)) return lines;
        Lines around = around(value, jdk);
        if (around == null) return lines;
        profiles.add(new Bound(p.getId() + " (jdk " + value + ")" + where, around));
        return lines.intersect(around);
    }

    private static final Pattern PROPERTY = Pattern.compile("\\$\\{([^}]+)}");

    private static final Set<String> TEST_PLUGINS = Set.of("maven-surefire-plugin", "maven-failsafe-plugin");

    /**
     * Whether what {@code p} folds in reaches the tests: a dependency (or a managed one), a test
     * runner's configuration, or a property a dependency's version names ({@code versionProperties}:
     * commons-text's {@code graalvm.version}). A profile that only sets a build tool's version
     * (commons-parent's Checkstyle {@code [17,20]}) or the compiler's arguments (gson's Error Prone
     * {@code [,21)}) changes nothing the tests run on, and holds them to nothing.
     */
    static boolean reachesTests(Profile p, Set<String> versionProperties) {
        if (!p.getDependencies().isEmpty()) return true;
        if (p.getDependencyManagement() != null
                && !p.getDependencyManagement().getDependencies().isEmpty()) return true;
        if (p.getBuild() != null) {
            for (Plugin plugin : p.getBuild().getPlugins()) {
                if (TEST_PLUGINS.contains(plugin.getArtifactId())) return true;
            }
            if (p.getBuild().getPluginManagement() != null) {
                for (Plugin plugin : p.getBuild().getPluginManagement().getPlugins()) {
                    if (TEST_PLUGINS.contains(plugin.getArtifactId())) return true;
                }
            }
        }
        for (String name : p.getProperties().stringPropertyNames()) {
            if (versionProperties.contains(name) || name.equals("argLine")) return true;
        }
        return false;
    }

    /** The properties the versions of {@code em}'s declared and managed dependencies name, its own and its ancestors'. */
    static Set<String> versionProperties(EffectiveModel em) {
        Set<String> out = new HashSet<>();
        List<Model> models = new ArrayList<>();
        models.add(em.raw());
        for (EffectiveModel.Ancestor a : em.ancestors()) models.add(a.raw());
        for (Model m : models) {
            List<Dependency> deps = new ArrayList<>(m.getDependencies());
            if (m.getDependencyManagement() != null)
                deps.addAll(m.getDependencyManagement().getDependencies());
            for (Profile p : m.getProfiles()) {
                deps.addAll(p.getDependencies());
                if (p.getDependencyManagement() != null)
                    deps.addAll(p.getDependencyManagement().getDependencies());
            }
            for (Dependency d : deps) {
                if (d.getVersion() == null) continue;
                Matcher matcher = PROPERTY.matcher(d.getVersion());
                while (matcher.find()) out.add(matcher.group(1));
            }
        }
        return out;
    }

    /**
     * {@code build} with its tests held to the lines its folded {@code <jdk>} profiles hold on, and
     * a report line saying which profile caused it and how to lift it; {@code build} itself when
     * no folded profile bounds the lines its tests would run on anyway.
     */
    static JkBuild apply(JkBuild build, EffectiveModel em, ImportReport.Builder report) {
        Optional<Folded> folded = of(em);
        if (folded.isEmpty()) return build;
        Lines lines = folded.get().lines();
        TestJdkSpec own = TestJdkSpec.parse(build.build().testJdk()).orElse(null);
        if (own != null && own.required()) return build;
        int line = Math.max(build.build().javac().testRelease(build.project().java()), JavaRelease.FLOOR);
        if (own != null) {
            line = Math.max(line, own.low());
        } else if (Project.majorOf(build.project().jdkSpec().requiredVersion()) > 0) {
            return build; // a <toolchains> JDK holds them already
        } else {
            line = Math.max(line, Project.majorOf(build.project().jdkSpec().suggestedVersion()));
        }
        int low = Math.max(lines.low(), line);
        String profiles = folded.get().bounding(line);
        if (lines.high() == TestJdkSpec.OPEN) {
            if (low == line && own == null) return build;
            if (own != null && low == own.low()) return build;
            TestJdkSpec spec = TestJdkSpec.soft(low);
            report.warning("tests run on JDK " + low + " or later ([java.test] jdk = " + spec.toml() + "): profile "
                    + profiles + " was folded in as on JDK " + em.jdk() + ", and it holds only on JDK "
                    + lines.describe() + "; to lift it, delete that line");
            return build.withBuild(build.build().withTestJdk(spec.encoded()));
        }
        if (lines.high() < low) {
            report.warning(
                    "profile " + profiles + " was folded in as on JDK " + em.jdk() + ", and it holds only on JDK "
                            + lines.describe() + ", below the tests' JDK " + line
                            + "; the tests run outside it, where Maven would read another build");
            return build;
        }
        TestJdkSpec spec = TestJdkSpec.range(low, lines.high());
        report.warning("tests held to " + spec.describe() + " ([java.test] jdk = " + spec.toml() + "): profile "
                + profiles + " was folded in as on JDK " + em.jdk() + ", and on a JDK outside "
                + new Lines(low, lines.high()).describe()
                + " Maven reads another build; a JDK in the range is downloaded when none is"
                + " installed. To lift it, delete that line (the tests then run on the nearest installed JDK"
                + " at or above " + line + "), or put a .java-version naming another JDK at the root and import"
                + " again");
        return build.withBuild(build.build().withTestJdk(spec.encoded()));
    }
}
