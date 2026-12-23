// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.workspace;

import cc.jumpkick.config.GlobalConfig;
import cc.jumpkick.config.ManifestImage;
import cc.jumpkick.engine.plugin.JobWorkers;
import cc.jumpkick.host.Log;
import cc.jumpkick.image.ImageConfig;
import cc.jumpkick.model.ImageTable;
import cc.jumpkick.model.JkBuild;
import java.io.IOException;
import java.util.concurrent.TimeUnit;
import org.jspecify.annotations.Nullable;

/**
 * {@code jk image}'s plan: the image's configuration and what goes into it.
 */
public final class ImagePlans {

    /**
     * The prefix of the image builder's protocol lines ({@code OciImageBuilder}'s end), as its
     * readers expect it: this planner's and the Java pack's bundle worker.
     */
    public static final String PROTOCOL_PREFIX = "##JKIM:";

    private ImagePlans() {}

    /**
     * Build the resolved {@link ImageConfig} for this invocation.
     *
     * <ol>
     *   <li>Parse project-local {@code [java.image]} from {@code jk.toml}.
     *   <li>Parse user-global {@code [image]} from {@code ~/.jk/config.toml} (if present).
     *   <li>Merge: project values win over global values.
     *   <li>Substitute {@code {java-major-version}} in {@code image.base} with the module's Java
     *       level, else take {@link ImageBaseJava#DEFAULT_BASE_TEMPLATE}, a JRE of that level.
     * </ol>
     */
    public static ImageConfig buildConfig(
            JkBuild project,
            int level,
            @Nullable String registry,
            @Nullable String tag,
            @Nullable String dockerExecutableArg,
            boolean sigstore)
            throws IOException {
        // Merge user-global [image] from ~/.jk/config.toml underneath the project layer.
        ImageTable data = ManifestImage.merge(project.image(), GlobalConfig.image());

        String base = ImageBaseJava.resolve(data.base(), level);

        // Docker/Podman executable: CLI flag > image.docker-executable > auto-detect.
        String dockerExe = dockerExecutableArg != null ? dockerExecutableArg : data.dockerExecutable();
        if (dockerExe == null || dockerExe.isBlank()) dockerExe = detectDockerExecutable();

        return new ImageConfig(
                base,
                data.name(),
                data.user(),
                data.ports(),
                data.env(),
                data.trainingEnv(),
                data.labels(),
                registry != null ? registry : data.registry(),
                tag != null ? tag : data.tag(),
                data.platforms(),
                data.main(),
                dockerExe,
                data.dockerFile(),
                Boolean.TRUE.equals(data.aotCache()),
                !Boolean.FALSE.equals(data.referrers()),
                sigstore || Boolean.TRUE.equals(data.sigstore()));
    }

    /**
     * Auto-detect the local container runtime by probing {@code docker} then {@code podman} on
     * {@code PATH}. Returns null when neither responds: sending a made-up {@code "docker"}
     * downstream made the trainer's carefully written no-runtime diagnostic unreachable — the
     * plugin auto-detects (docker/podman/nerdctl) when nothing is configured.
     */
    static @Nullable String detectDockerExecutable() {
        for (String candidate : new String[] {"docker", "podman"}) {
            try {
                Process p = JobWorkers.start(new ProcessBuilder(candidate, "--version")
                        .redirectOutput(ProcessBuilder.Redirect.DISCARD)
                        .redirectError(ProcessBuilder.Redirect.DISCARD));
                try {
                    if (p.waitFor(2, TimeUnit.SECONDS) && p.exitValue() == 0) {
                        return candidate;
                    }
                } finally {
                    if (p.isAlive()) p.destroyForcibly();
                }
            } catch (Exception e) {
                Log.debug("detectDockerExecutable: Exception ignored", e);
            }
        }
        return null;
    }
}
