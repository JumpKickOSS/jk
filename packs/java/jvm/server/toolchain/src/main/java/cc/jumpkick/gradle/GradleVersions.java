// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.VersionSelector;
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
     * null or another dependency raised it past what is declared.
     */
    static VersionSelector moving(
            String module, String declared, @Nullable String resolved, ImportReport.Builder report) {
        String version = declared.strip();
        boolean any = version.startsWith("latest.");
        if (resolved == null || !any && !resolved.startsWith(version.substring(0, version.length() - 1))) {
            return selector(module, version, report);
        }
        report.warning(module + " " + version + " is dynamic; wrote " + resolved + ", which Gradle resolves it to");
        return VersionSelector.parse(resolved);
    }

    /** Whether {@code version} is another one from day to day. */
    static boolean moves(String version) {
        return version.endsWith("+") || version.startsWith("latest.");
    }

    static void typeDropped(String module, String type, ImportReport.Builder report) {
        report.warning(module + ": artifact type " + type + " dropped; JumpKick uses the jar");
    }
}
