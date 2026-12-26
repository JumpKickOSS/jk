// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.build;

import java.util.HashSet;
import java.util.Set;

/**
 * The names a packager's dependency jars take in one directory. Two coordinates can share an
 * {@code artifact-version.jar} name across groups; entries must be unique and none may be lost, so
 * a later collision gets its coordinate group prepended: {@code com.example.b-util-1.0.jar}. The
 * group is the fact that distinguishes them and the only one a reader can act on. A workspace
 * sibling has no coordinate, and a group can in principle repeat a file name (two classifiers of
 * one artifact), so an ordinal follows as the last resort: a counter that reads like a counter.
 *
 * <p>Never the jar's parent directory. Entries are served out of the content-addressed store, so
 * that directory is two hex characters of a SHA-256: unique enough by accident, meaningless to a
 * reader, and content-derived, so bumping either dependency would rename an entry.
 */
public final class UniqueFileNames {

    private final Set<String> taken = new HashSet<>();

    /** The name the next jar takes: {@code fileName} while it is free, {@code group} its coordinate's or blank. */
    public String take(String fileName, String group) {
        if (taken.add(fileName)) return fileName;
        String prefixed = (group.isEmpty() ? "dup" : group) + "-" + fileName;
        // The ordinal goes before the extension: launchers and tools look for ".jar".
        int dot = prefixed.lastIndexOf('.');
        String stem = dot > 0 ? prefixed.substring(0, dot) : prefixed;
        String ext = dot > 0 ? prefixed.substring(dot) : "";
        String candidate = prefixed;
        for (int n = 2; !taken.add(candidate); n++) candidate = stem + "-" + n + ext;
        return candidate;
    }
}
