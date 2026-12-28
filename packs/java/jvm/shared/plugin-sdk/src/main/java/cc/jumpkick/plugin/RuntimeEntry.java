// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin;

import java.nio.file.Path;
import org.jspecify.annotations.Nullable;

/**
 * One runtime classpath entry with its real coordinate-derived file name. {@code container}
 * is the exploded archive dir when the artifact's packaging is a container (an Android AAR:
 * {@code classes.jar}, {@code res/}, {@code AndroidManifest.xml}, {@code R.txt} inside) —
 * null for a plain jar. {@code jar} is the host-classpath entry (a container's
 * {@code classes.jar}); null when the container carries no classes.
 *
 * <p>{@code group}/{@code artifact}/{@code version} are the artifact's coordinate as the lock
 * records it, a workspace member's as its manifest names it, empty for a file that has none. Read
 * them; do not reconstruct a
 * coordinate from {@code jar}'s path — entries are served out of the content-addressed store,
 * so the path is a hash and carries no Maven layout.
 *
 * <p>{@code provided}: where the program runs may bring it, so an artifact that a container takes too
 * (a war) holds it apart. Only a packager whose program runs with what is declared provided is handed one.
 *
 * <p>{@code member}: another member of the workspace, its jar this build's. No repository has it,
 * whatever its coordinate: a plugin that resolves coordinates of its own must be given the jar.
 */
public record RuntimeEntry(
        String fileName,
        @Nullable Path jar,
        boolean snapshot,
        @Nullable Path container,
        String group,
        String artifact,
        String version,
        boolean provided,
        boolean member) {

    public RuntimeEntry(String fileName, @Nullable Path jar, boolean snapshot, @Nullable Path container) {
        this(fileName, jar, snapshot, container, "", "", "");
    }

    /** One that is neither {@code provided} nor a workspace {@code member}. */
    public RuntimeEntry(
            String fileName,
            @Nullable Path jar,
            boolean snapshot,
            @Nullable Path container,
            String group,
            String artifact,
            String version) {
        this(fileName, jar, snapshot, container, group, artifact, version, false, false);
    }

    /** {@code group:artifact:version}, or empty when this entry has no coordinate. */
    public String gav() {
        return group.isEmpty() || artifact.isEmpty() ? "" : group + ":" + artifact + ":" + version;
    }
}
