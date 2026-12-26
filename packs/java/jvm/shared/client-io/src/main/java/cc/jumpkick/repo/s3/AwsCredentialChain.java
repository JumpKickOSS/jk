// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo.s3;

import cc.jumpkick.config.BuildEnv;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HashMap;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;

/**
 * AWS credential chain: the caller's shell (never a project's {@code .env}), then {@code ~/.aws/credentials}+config under {@code AWS_PROFILE}.
 * Empty → unsigned S3 requests. No IMDS/ECS/web-identity.
 */
public final class AwsCredentialChain {

    private final Function<String, @Nullable String> env;
    private final Path awsDir;

    public AwsCredentialChain() {
        this(BuildEnv.ambient());
    }

    /** As above, over {@code env} in the caller's shell's place. */
    public AwsCredentialChain(Function<String, @Nullable String> env) {
        this(env, defaultAwsDir());
    }

    public AwsCredentialChain(Function<String, @Nullable String> env, Path awsDir) {
        this.env = env;
        this.awsDir = awsDir;
    }

    /** Resolve credentials; {@code regionOverride} (e.g. from the repo URL) wins for the region. */
    public Optional<AwsCredentials> resolve(@Nullable String regionOverride) {
        String envAk = nonBlank(env.apply("AWS_ACCESS_KEY_ID"));
        String envSk = nonBlank(env.apply("AWS_SECRET_ACCESS_KEY"));
        String envRegion = firstNonBlank(env.apply("AWS_REGION"), env.apply("AWS_DEFAULT_REGION"));
        String region = firstNonBlank(regionOverride, envRegion);

        if (envAk != null && envSk != null) {
            return Optional.of(new AwsCredentials(envAk, envSk, nonBlank(env.apply("AWS_SESSION_TOKEN")), region));
        }

        String profile = Objects.requireNonNullElse(nonBlank(env.apply("AWS_PROFILE")), "default");
        Map<String, String> creds = section(awsDir.resolve("credentials"), profile);
        String ak = nonBlank(creds.get("aws_access_key_id"));
        String sk = nonBlank(creds.get("aws_secret_access_key"));
        if (ak == null || sk == null) return Optional.empty();

        // config uses "[profile name]" except for the default profile.
        String configSection = profile.equals("default") ? "default" : "profile " + profile;
        Map<String, String> config = section(awsDir.resolve("config"), configSection);
        if (region == null) region = nonBlank(config.get("region"));

        return Optional.of(new AwsCredentials(ak, sk, nonBlank(creds.get("aws_session_token")), region));
    }

    /** Parse a single INI {@code [section]} from an AWS shared file; missing → empty map. */
    private static Map<String, String> section(Path file, String wanted) {
        Map<String, String> out = new HashMap<>();
        if (!Files.isRegularFile(file)) return out;
        try {
            boolean inSection = false;
            for (String raw : Files.readAllLines(file)) {
                String line = raw.trim();
                if (line.isEmpty() || line.startsWith("#") || line.startsWith(";")) continue;
                if (line.startsWith("[") && line.endsWith("]")) {
                    inSection = line.substring(1, line.length() - 1).trim().equals(wanted);
                    continue;
                }
                if (!inSection) continue;
                int eq = line.indexOf('=');
                if (eq > 0) {
                    out.put(
                            line.substring(0, eq).trim().toLowerCase(Locale.ROOT),
                            line.substring(eq + 1).trim());
                }
            }
        } catch (IOException ignored) {
            // best-effort
        }
        return out;
    }

    private static Path defaultAwsDir() {
        String home = System.getProperty("user.home", "");
        return Path.of(home, ".aws");
    }

    private static @Nullable String nonBlank(@Nullable String s) {
        return (s == null || s.isBlank()) ? null : s.strip();
    }

    private static @Nullable String firstNonBlank(@Nullable String... values) {
        for (String v : values) {
            String n = nonBlank(v);
            if (n != null) return n;
        }
        return null;
    }
}
