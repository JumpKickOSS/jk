// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.house;

import cc.jumpkick.guard.api.Fixture;
import cc.jumpkick.guard.api.Guard;
import cc.jumpkick.guard.api.GuardSuite;
import cc.jumpkick.guard.api.Scope;
import cc.jumpkick.guard.api.Text;
import cc.jumpkick.guard.api.TextSite;
import cc.jumpkick.guard.api.Violations;
import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The parity letters whose two sides the closed extractor vocabulary cannot both read: the version
 * literal against the release, the SDK's manifests against the root's. Each reads exactly what the
 * gate compares and reports the site; the engine owns the baseline, the {@code code} and the
 * rendering. The docs, workflow and script rules of the Java-only repository stayed there with
 * their subjects.
 */
@GuardSuite(scope = Scope.WORKSPACE)
final class ParityRules {

    private static String text(Text text, String path) {
        return String.join("\n", text.lines(path));
    }

    private static @Nullable String textOrNull(Text text, String path) {
        try {
            return text(text, path);
        } catch (RuntimeException absent) {
            return null;
        }
    }

    private static final String MANIFEST = "jk.toml";

    // ---- G106 --------------------------------------------------------------------------------

    private static final String JK_VERSION = "shared/jk-api/src/main/java/cc/jumpkick/model/JkVersion.java";
    private static final Pattern JK_VERSION_LITERAL = Pattern.compile("String VERSION\\s*=\\s*\"([^\"]+)\"");

    @Guard(
            id = "jk-version-parity",
            why =
                    "the build stamps JkVersion.VERSION from the root jk.toml version, so a typed literal can only drift from the version the jars are named by, and the client refuses an engine jar built beside it",
            instead =
                    "drop the literal: JkVersion reads the version the build stamps, so bumping the root jk.toml version is the whole edit")
    @Fixture("server/guard/fixtures/jk-version-parity")
    void jkVersionParity(Text text, Violations v) {
        String manifest = textOrNull(text, MANIFEST);
        String source = textOrNull(text, JK_VERSION);
        // A tree without JkVersion is not jk's own and states nothing to check.
        if (manifest == null || source == null) {
            v.population(0);
            return;
        }
        List<String> lines = text.lines(JK_VERSION);
        for (int i = 0; i < lines.size(); i++) {
            Matcher m = JK_VERSION_LITERAL.matcher(lines.get(i));
            if (m.find())
                v.add(
                        new TextSite(JK_VERSION, i + 1, m.group()),
                        "JkVersion.VERSION is typed as " + m.group(1) + "; the build stamps it from " + MANIFEST
                                + ", so a literal can only drift from it");
        }
        v.population(1);
    }

    // ---- G113 --------------------------------------------------------------------------------

    private static final List<String> SDK_MANIFESTS = List.of("shared/host/jk.toml", "shared/plugin-sdk/jk.toml");
    private static final Pattern OWN_VERSION = Pattern.compile("^version\\s*=");

    @Guard(
            id = "sdk-version-is-the-release",
            why =
                    "a plugin pins jk-plugin-sdk at the jk release it targets, so the SDK and the jk-host it depends on publish under the workspace version; an own `version` drifts the moment the release moves",
            instead = "drop the `version` key and inherit the root jk.toml version")
    @Fixture("server/guard/fixtures/sdk-version-is-the-release")
    void sdkVersionIsTheRelease(Text text, Violations v) {
        int population = 0;
        for (String manifest : SDK_MANIFESTS) {
            if (textOrNull(text, manifest) == null) continue;
            population++;
            List<String> lines = text.lines(manifest);
            // Top-level keys only: the first table header ends them.
            for (int i = 0; i < lines.size() && !lines.get(i).startsWith("["); i++)
                if (OWN_VERSION.matcher(lines.get(i)).find())
                    v.add(
                            new TextSite(manifest, i + 1, lines.get(i)),
                            manifest + " declares its own version; the SDK publishes under the release's");
        }
        v.population(population);
    }
}
