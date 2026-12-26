// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.RequestShell;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.plugin.protocol.StepLogins;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;

/**
 * The secrets a plugin's table names ({@code [java.jooq] jdbc-password = "env:DB_PASSWORD"}), from
 * the plan to the step. The plan, the action's key and the spec hold which variable each comes
 * from, never its value: the worker reads that as the step runs, from the job's environment and the
 * module's {@code .env} files, hands it to the plugin as a login is handed ({@link StepLogins}, in
 * memory or on its standard input), and masks it in everything the plugin says.
 */
final class StepSecrets {

    /** The key of an action's spec, and of its key material, that names them: secret key to variable. */
    static final String SPEC = "secrets";

    private static final String MASK = "***";

    /** The secrets of a step that takes none. */
    static final StepSecrets NONE = new StepSecrets(Map.of());

    /** By secret key. */
    private final Map<String, String> values;

    private StepSecrets(Map<String, String> values) {
        this.values = values;
    }

    /** Which variable each secret of {@code config} comes from, for {@link #SPEC}; null when it has none. */
    static @Nullable Map<String, Object> named(PluginConfig config) {
        return config.secrets().isEmpty() ? null : new TreeMap<>(config.secrets());
    }

    /** {@link #named} as key material: a step whose secret comes from another variable runs again. */
    static @Nullable String keyed(PluginConfig config) {
        Map<String, Object> named = named(config);
        return named == null ? null : MiniJson.write(named);
    }

    /**
     * The secrets {@code spec} names, read now.
     *
     * @throws IllegalStateException naming each variable that is not set
     */
    static StepSecrets of(PackWorkerMain.Exec x, Map<String, Object> spec) throws Exception {
        Map<String, Object> named = J.map(spec, SPEC);
        if (named.isEmpty()) return NONE;
        Path moduleDir = Path.of(J.str(spec, "moduleDir", "."));
        return RequestShell.where(x.jobEnv(), () -> read(named, BuildEnv.forModule(moduleDir)::apply));
    }

    /** Reads a variable; null when it is not set. */
    interface Env {
        @Nullable
        String get(String name);
    }

    static StepSecrets read(Map<String, Object> named, Env env) {
        Map<String, String> values = new LinkedHashMap<>();
        List<String> unset = new ArrayList<>();
        named.forEach((key, variable) -> {
            String value = env.get(String.valueOf(variable));
            if (value == null) unset.add(variable + " (" + key + ")");
            else values.put(key, value);
        });
        if (!unset.isEmpty()) {
            throw new IllegalStateException("its secrets come from variables that are not set: "
                    + String.join(", ", unset) + "; set them in your shell or in .env");
        }
        return new StepSecrets(values);
    }

    /** {@code logins} with these beside them, as {@link StepLogins} tells one from the other. */
    Map<String, String[]> beside(Map<String, String[]> logins) {
        if (values.isEmpty()) return logins;
        Map<String, String[]> out = new LinkedHashMap<>(logins);
        values.forEach((key, value) -> out.put(StepLogins.SECRET + "\n" + key, new String[] {null, value}));
        return out;
    }

    /** The environment {@code variables} (variable to secret key) lay on a process, as a key probe names them. */
    Map<String, String> env(Map<String, Object> variables) {
        Map<String, String> out = new LinkedHashMap<>();
        variables.forEach((variable, key) -> {
            String value = values.get(String.valueOf(key));
            if (value != null) out.put(variable, value);
        });
        return out;
    }

    /** {@code text} without a secret's value in it. */
    String mask(String text) {
        String out = text;
        for (String value : values.values().stream()
                .filter(v -> !v.isBlank())
                .sorted(Comparator.comparingInt(String::length).reversed())
                .toList()) {
            out = out.replace(value, MASK);
        }
        return out;
    }

    /** What a run said, masked. */
    PluginFork.Result mask(PluginFork.Result r) {
        if (values.isEmpty()) return r;
        String error = r.error();
        return new PluginFork.Result(
                r.exit(),
                r.replies(),
                error == null ? null : mask(error),
                r.tail().stream().map(this::mask).toList());
    }
}
