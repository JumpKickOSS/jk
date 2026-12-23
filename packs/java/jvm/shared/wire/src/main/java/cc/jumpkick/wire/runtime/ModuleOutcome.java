// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.wire.runtime;

import cc.jumpkick.model.InstallDestination;
import java.nio.file.Path;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * The result of one module's build.
 *
 * @param millis the module's wall from the start of its plan, waits included
 *
 * @param waitedMillis how much of {@code millis} the module's steps spent blocked on a sibling or a
 * shared resource such as a worker lease, at most {@code millis}
 *
 * @param didWork {@code true} when at least one productive step (compile / test / package / …) did
 * real work rather than a cache hit or no-op. Used so the CLI can say "checked N modules, all
 * up to date" instead of "built N modules" when every re-entered module was fully cached
 * . Failures count as did-work (the module was not a pure check).
 *
 * @param cancelled session/user cancel (Ctrl-C, {@code jk cancel}, deadline) ended this module —
 * not a compile/test failure. The shorter overloads leave this {@code false}.
 *
 * @param stopped another module's failure stopped this one before it could be judged; {@code
 * success} is then {@code false}.
 *
 * @param installed what an install pass left in the local repository for this module; {@code null} when
 * the plan carried no {@code cache-install} step, or never reached it.
 *
 * @param tests the tests of the suite the module ran or replayed from its green stamp; {@code null}
 * when it had no suite, or replayed a stamp that kept no counts.
 */
public record ModuleOutcome(
        String coord,
        Path dir,
        boolean success,
        int exitCode,
        long millis,
        long waitedMillis,
        boolean didWork,
        boolean cancelled,
        boolean stopped,
        @Nullable Image image,
        @Nullable Installed installed,
        @Nullable Published published,
        @Nullable Tests tests) {

    /**
     * Image-terminal outcome for a {@code jk image} workspace module — what the terminal step
     * actually did (push / daemon load / tarball write), so the CLI can print the same
     * "Pushed &lt;ref&gt;" / "Wrote OCI tarball" / "Loaded … into docker" tail the single-project
     * path shows. {@code null} for non-image modules; all fields nullable.
     */
    public record Image(
            @Nullable String ref,
            @Nullable String tarball,
            @Nullable String name,
            @Nullable String version,
            @Nullable String daemonExe) {}

    /**
     * The repository slot an install pass wrote for a module: its plain {@code group:artifact:version},
     * the sha256 (lower-case hex) of the thin jar and of the POM the engine published — or found
     * already there at those bytes — the {@code destination} it went to, and what the pass changed. The
     * client pins the shelf from these, never from a re-read of it, so a concurrent install landing
     * after the pass cannot be mistaken for it.
     */
    public record Installed(
            String coordinate, String jarSha256, String pomSha256, InstallDestination destination, Change change) {

        /** What an install pass did to the slot. */
        public enum Change {
            /** The slot was empty. */
            NEW,
            /** The slot already held these bytes. */
            UNCHANGED,
            /** A snapshot slot held other bytes and was overwritten. */
            REPLACED;
        }
    }

    /**
     * What a publish pass sent: where to, how many files (none on a dry run), how many artifacts the repository already held, the files it wrote
     * under {@code target/}, a Central bundle's entries and byte size, and the Portal deployment it ended on.
     */
    public record Published(
            String destination,
            boolean dryRun,
            int files,
            int existing,
            List<String> written,
            List<String> bundle,
            long bundleBytes,
            @Nullable String deploymentId,
            @Nullable String deploymentState,
            List<String> deploymentErrors) {
        public Published {
            written = written == null ? List.of() : List.copyOf(written);
            bundle = bundle == null ? List.of() : List.copyOf(bundle);
            deploymentErrors = deploymentErrors == null ? List.of() : List.copyOf(deploymentErrors);
        }
    }

    /**
     * How many tests a suite counted, skipped ones included, how many of them were skipped, and
     * whether they were replayed from the suite's last green run rather than run.
     */
    public record Tests(long total, long skipped, boolean replayed) {}
}
