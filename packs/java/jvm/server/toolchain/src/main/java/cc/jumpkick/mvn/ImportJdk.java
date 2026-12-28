// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.config.JavaRelease;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Optional;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.apache.maven.model.Activation;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.Profile;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * The JDK an import reads a Maven build as running on: what {@code <jdk>} profile activations,
 * {@code ${java.version}} and {@code ${java.specification.version}} see. Never the JDK the import
 * itself happens to run on, and nothing of this machine (the JDKs installed here) either, so an
 * import of the same tree reads the same build everywhere and on every re-import.
 *
 * <p>The rule: the runtime the project names for its build ({@code .sdkmanrc}'s {@code java=},
 * {@code .java-version}, {@code .tool-versions}' {@code java}); else the oldest long-term-support
 * line at or above every level the build declares — each module's compiler level (a module a
 * {@code <toolchains>} JDK compiles is left out: its compile does not run on Maven's JDK), the
 * enforcer's {@code requireJavaVersion} lower bound — and jk's floor; held under the enforcer's
 * upper bound when it has one. That is the line the project is written for and the one its own CI
 * most often builds on; a newer LTS reads profiles meant for early-access JDKs as active
 * (assertj's {@code (,24)}) and pulls in versions its own build on that line never used
 * (commons-parent's {@code [21,)} Checkstyle).
 */
record ImportJdk(int feature, String why) {

    /** The long-term-support lines from 17 on come every fourth release. */
    static final int LTS_BASE = 17;

    static final int LTS_EVERY = 4;

    private static final String ENFORCER = "maven-enforcer-plugin";

    private static final Pattern FIRST_NUMBER = Pattern.compile("(\\d+)(?:\\.(\\d+))?");

    /** {@code feature} itself when it is a long-term-support line, else the next one above it. */
    static int ltsAtOrAbove(int feature) {
        if (feature <= LTS_BASE) return LTS_BASE;
        int over = (feature - LTS_BASE) % LTS_EVERY;
        return over == 0 ? feature : feature + LTS_EVERY - over;
    }

    /**
     * The runtime a version-manager file at {@code root} names for the build: {@code .sdkmanrc}
     * ({@code java=21.0.5-tem}), {@code .java-version} ({@code 21}, {@code temurin-21.0.5}),
     * {@code .tool-versions} ({@code java temurin-21.0.5+11}). Empty when none names one.
     */
    static Optional<ImportJdk> declaredRuntime(Path root) {
        for (String name : List.of(".sdkmanrc", ".java-version", ".tool-versions")) {
            Path file = root.resolve(name);
            if (!Files.isRegularFile(file)) continue;
            List<String> lines;
            try {
                lines = Files.readAllLines(file, StandardCharsets.UTF_8);
            } catch (IOException | RuntimeException unreadable) {
                continue;
            }
            for (String line : lines) {
                String text = line.strip();
                if (text.isEmpty() || text.startsWith("#")) continue;
                String value = switch (name) {
                    case ".sdkmanrc" -> text.startsWith("java=") ? text.substring(5) : null;
                    case ".tool-versions" ->
                        text.startsWith("java ") ? text.substring(5).strip() : null;
                    default -> text;
                };
                if (value == null) continue;
                int feature = feature(value);
                if (feature >= JavaRelease.OLDEST)
                    return Optional.of(new ImportJdk(feature, name + " names Java " + feature));
            }
        }
        return Optional.empty();
    }

    /** The feature release a version spelling names: {@code 21.0.5-tem} → 21, {@code 1.8.0_402} → 8; 0 when none. */
    static int feature(String version) {
        Matcher m = FIRST_NUMBER.matcher(version);
        if (!m.find()) return 0;
        int major = Integer.parseInt(m.group(1));
        if (major == 1 && m.group(2) != null) return Integer.parseInt(m.group(2));
        return major;
    }

    /** What the build declares about the JDK Maven runs on, gathered over its modules' effective models. */
    static final class Levels {
        private int level;
        private @Nullable String levelOrigin;
        private int lower;
        private int upperExclusive = Integer.MAX_VALUE;
        private @Nullable String enforcerOrigin;

        /** Takes one module's declarations; {@code where} names it in the reason ({@code assertj-tests}). */
        void add(Model model, String where) {
            if (PluginFacts.toolchainJdk(model).isEmpty()) {
                CompilerLevels.main(model)
                        .ifPresent(l -> raise(l.release(), where + ": " + l.origin() + " " + l.release()));
                CompilerLevels.tests(model)
                        .map(CompilerLevels.Level::release)
                        .ifPresent(l -> raise(l, where + ": test level " + l));
            }
            for (String range : requiredJavaVersions(model)) enforce(range, where);
        }

        private void raise(int release, String origin) {
            if (release > level) {
                level = release;
                levelOrigin = origin;
            }
        }

        private void enforce(String range, String where) {
            String r = range.strip();
            boolean isRange = r.startsWith("[") || r.startsWith("(");
            String origin = where + ": requireJavaVersion " + r;
            if (!isRange) {
                int f = feature(r);
                if (f > lower) {
                    lower = f;
                    enforcerOrigin = origin;
                }
                return;
            }
            String body = r.substring(1, r.length() - (r.endsWith("]") || r.endsWith(")") ? 1 : 0));
            String[] bounds = body.split(",", -1);
            String low = bounds[0].strip();
            if (!low.isEmpty()) {
                int f = feature(low);
                // (17,…) excludes 17.0.0 alone: any 17 update satisfies it, so the line counts.
                if (f > lower) {
                    lower = f;
                    enforcerOrigin = origin;
                }
            }
            if (bounds.length > 1) {
                String high = bounds[1].strip();
                if (!high.isEmpty()) {
                    int f = feature(high);
                    int exclusive = r.endsWith("]") ? f + 1 : f;
                    if (exclusive < upperExclusive) {
                        upperExclusive = exclusive;
                        if (enforcerOrigin == null) enforcerOrigin = origin;
                    }
                }
            }
        }

        /** The JDK the rule picks from what was gathered. */
        ImportJdk decide() {
            int need = Math.max(Math.max(level, lower), JavaRelease.FLOOR);
            int pick = ltsAtOrAbove(need);
            if (pick >= upperExclusive) pick = Math.max(need, Math.min(pick, upperExclusive - 1));
            List<String> reasons = new ArrayList<>();
            if (levelOrigin != null && level > JavaRelease.FLOOR && level >= lower)
                reasons.add("the highest declared level, " + levelOrigin);
            if (enforcerOrigin != null && (lower > JavaRelease.FLOOR || upperExclusive != Integer.MAX_VALUE))
                reasons.add(enforcerOrigin);
            String because = !reasons.isEmpty()
                    ? String.join("; ", reasons)
                    : "jk's floor " + JavaRelease.FLOOR
                            + (levelOrigin == null
                                    ? "; no module declares a level"
                                    : "; the highest declared level is " + levelOrigin);
            return new ImportJdk(pick, "the oldest LTS at or above " + because);
        }
    }

    /** The {@code requireJavaVersion} versions the enforcer plugin's configurations declare. */
    static List<String> requiredJavaVersions(Model model) {
        List<String> out = new ArrayList<>();
        Optional<Plugin> enforcer = PluginFacts.plugin(model, ENFORCER);
        if (enforcer.isEmpty()) return out;
        for (Xpp3Dom config : PluginFacts.configurations(enforcer.get())) {
            PluginFacts.visit(config, "requireJavaVersion", rule -> {
                String version = PluginFacts.usable(PluginFacts.child(rule, "version"));
                if (version != null && !version.contains("${")) out.add(version);
            });
        }
        return out;
    }

    /**
     * The profiles active because of where the build runs — a {@code <jdk>}, {@code <os>} or {@code
     * <property>} activation — in {@code em}'s own POM, each as {@code id (jdk (,24))}, then in its
     * ancestors, each as {@code id (jdk [17,20]) of group:artifact:version}; {@code seen} keeps an
     * ancestor's profile to the first module that names it.
     */
    static List<String> activatedHere(EffectiveModel em, Set<String> seen) {
        List<String> out = new ArrayList<>();
        Model own = em.model();
        String self = own.getGroupId() + ":" + own.getArtifactId() + ":" + own.getVersion();
        for (Profile p : em.raw().getProfiles()) {
            if (!em.isActive(p)) continue;
            String by = activatedBy(p);
            if (by != null && seen.add(self + "/" + p.getId())) out.add(p.getId() + " (" + by + ")");
        }
        em.ancestorProfiles().forEach((gav, profiles) -> {
            for (Profile p : profiles) {
                String by = activatedBy(p);
                if (by != null && seen.add(gav + "/" + p.getId())) out.add(p.getId() + " (" + by + ") of " + gav);
            }
        });
        return out;
    }

    /** What activated {@code p} by the build's place ({@code jdk [17,20]}, {@code os}, {@code property x}), or null. */
    private static @Nullable String activatedBy(Profile p) {
        Activation a = p.getActivation();
        if (a == null) return null;
        List<String> by = new ArrayList<>();
        String jdk = PluginFacts.usable(a.getJdk());
        if (jdk != null) by.add("jdk " + jdk);
        if (a.getOs() != null) by.add("os");
        if (a.getProperty() != null && a.getProperty().getName() != null)
            by.add("property " + a.getProperty().getName());
        return by.isEmpty() ? null : String.join(", ", by);
    }

    /** The report line naming this JDK, why it was picked, and the profiles it activated ({@code activated}: "where: ids"). */
    String reportLine(List<String> activated) {
        String line = "evaluated as JDK " + feature + " (" + why
                + "): <jdk> profile activations and ${java.version} read as on Java " + feature
                + ", never the JDK the import runs on; a .java-version file at the root names another";
        if (activated.isEmpty()) return line + "; no profile is active by JDK, OS or property";
        return line + "; active by JDK, OS or property: " + String.join("; ", activated);
    }
}
