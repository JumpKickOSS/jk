// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.model.EnvDecl;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;

/**
 * The one expansion of {@code [test] env} and {@code [env] vars}, for the environment of a worker
 * or a test JVM. An unset {@code ${VAR}} is a {@link JkBuildParseException}: the environment may
 * change what a spawned process sees, never whether the same commit builds.
 */
public final class TestEnvValues {

    /** The module's build output directory. */
    private static final String TARGET = "target";

    /** The module directory itself. */
    private static final String MODULE = "module";

    /** The references that are directories of the build, not variables. */
    public static final Set<String> DIRECTORIES = Set.of(TARGET, MODULE);

    private TestEnvValues() {}

    /**
     * {@code declared}'s values, ordered by the manifest: later entries win, and a {@link
     * EnvDecl.Forward} of a variable the caller does not have <em>removes</em> what an earlier entry
     * set, so a manifest reads top to bottom with no precedence rule to memorise. {@code
     * ${target}} and {@code ${module}} become {@code target} and {@code moduleDir}, the real
     * directories the JVM reads and writes, and a resolved value is handed over as it is.
     *
     * <p>The cache key seed ({@link BuildEnv#refused}) reads as unset: naming it hands it to no
     * worker. jk's other withheld names ({@link BuildEnv#withheld}, its own credentials) resolve as
     * any name does: the manifest naming one is the consent.
     *
     * @param at the position named in messages — {@code [test].env} or {@code [env].vars}
     * @param env the build's environment, normally {@link BuildEnv#forModule(Path)}
     * @throws JkBuildParseException if a {@link EnvDecl.Set} value references an environment
     *     variable that is not set
     */
    public static Map<String, String> resolve(
            String at,
            List<EnvDecl> declared,
            @Nullable Path moduleDir,
            @Nullable Path target,
            Function<String, @Nullable String> env) {
        Function<String, @Nullable String> visible = name -> BuildEnv.refused(name) ? null : env.apply(name);
        Map<String, String> out = new LinkedHashMap<>();
        for (EnvDecl decl : declared) {
            switch (decl) {
                case EnvDecl.Forward forward -> {
                    String value = visible.apply(forward.name());
                    // Absent, not empty: a suite testing getenv(X) != null has to see what it would
                    // see outside jk. Remove, because an earlier entry may have set it and a later
                    // forward of something the caller does not have must not resurrect that value.
                    if (value == null) out.remove(forward.name());
                    else out.put(forward.name(), value);
                }
                case EnvDecl.Set set ->
                    out.put(set.name(), Interpolation.expand(set.value(), at + "." + set.name(), name -> switch (name) {
                        case TARGET -> absolute(target, TARGET);
                        case MODULE -> absolute(moduleDir, MODULE);
                        default -> visible.apply(name);
                    }));
            }
        }
        return out;
    }

    private static String absolute(@Nullable Path path, String token) {
        Objects.requireNonNull(path, token);
        return path.toAbsolutePath().toString();
    }
}
