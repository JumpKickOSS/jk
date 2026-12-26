// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.image;

import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.jspecify.annotations.Nullable;

/**
 * Resolved {@code [image]} and {@code [java.image]} config for {@code jk image}. {@code base} is non-null by the time this
 * reaches the image worker (CLI supplies a default when undeclared).
 */
public record ImageConfig(
        @Nullable String base,
        /** Repository name of the image; null → the module's artifact id. */
        @Nullable String name,
        @Nullable String user,
        List<Integer> ports,
        Map<String, String> env,
        /**
         * Environment of the AOT training runs alone (record, assemble, verify), laid over the
         * image's {@code env}: settings that let the app start without its production dependencies.
         * The cache depends on the JVM's flags, never on these, so the image still runs it.
         */
        Map<String, String> trainingEnv,
        Map<String, String> labels,
        @Nullable String registry,
        @Nullable String tag,
        List<String> platforms,
        @Nullable String main,
        /** Docker/Podman executable; null → auto-detect. */
        @Nullable String dockerExecutable,
        /** Relative Dockerfile path; non-null → {@code docker build}, else Jib. */
        @Nullable String dockerFile,
        /**
         * Train a JVM AOT cache for the image. Off by default: it costs a container run at build
         * time and tens of MiB of image, and it only pays off for start-up-sensitive workloads.
         */
        boolean aotCache,
        /** Attach the SBOM and provenance to a registry push as OCI referrers; {@code [java.image] referrers}. */
        boolean referrers,
        /**
         * Sign a registry push's provenance with Sigstore keyless and attach it in a DSSE envelope;
         * {@code [java.image] sigstore} or {@code jk image --sigstore}.
         */
        boolean sigstore) {

    public ImageConfig {
        ports = ports == null ? List.of() : List.copyOf(ports);
        env = env == null ? Map.of() : Map.copyOf(env);
        trainingEnv = trainingEnv == null ? Map.of() : Map.copyOf(trainingEnv);
        labels = labels == null ? Map.of() : Map.copyOf(labels);
        platforms = (platforms == null || platforms.isEmpty()) ? List.of("linux/amd64") : List.copyOf(platforms);
        // base, name, user, registry, tag, main, dockerExecutable, dockerFile may be null
    }

    /**
     * Resolve the final {@code <registry>/<image>:<tag>} target: {@code name} when set, else the
     * module's {@code artifact}; {@code tag} when set, else {@code version}.
     */
    public String targetReference(String artifact, String version) {
        String repository = repository(artifact);
        String image = (registry != null && !registry.isBlank()) ? registry + "/" + repository : repository;
        return image + ":" + tagOr(version);
    }

    /** The image repository: {@code name} when set, else the module's artifact id. */
    public String repository(String artifact) {
        Objects.requireNonNull(artifact, "artifact");
        return (name != null && !name.isBlank()) ? name : artifact;
    }

    /** The image tag: {@code tag} when set, else the module version. */
    public String tagOr(String version) {
        Objects.requireNonNull(version, "version");
        return (tag != null && !tag.isBlank()) ? tag : version;
    }
}
