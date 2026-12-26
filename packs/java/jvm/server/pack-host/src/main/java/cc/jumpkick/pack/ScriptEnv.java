// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.engine.plugin.WorkerEnv;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.jdk.JavaHomes;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.model.EnvConfig;
import cc.jumpkick.model.EnvDecl;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.test.SuiteEnvReads;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;

/**
 * The environment of a build-logic script: what every worker gets ({@link WorkerEnv}), from the
 * shell that ran {@code jk} and never from the one jkd started in. That is the allow-list, then the
 * module's {@code [env]} table; {@code [env] inherit = true} hands it the caller's whole shell.
 *
 * <p>Unlike a test JVM's, nothing watches what a script reads, so what it could read keys it: each
 * declared name by its value, and under {@code inherit} every name of the caller's. The allow-list
 * (the search path, the home, the locale) is keyed by nothing, as for a suite, and neither are the
 * names that change between two terminals.
 */
final class ScriptEnv {

    /** The spec's item. */
    static final String SPEC = "env";

    private final boolean inherit;
    private final Map<String, Object> fixed;
    private final List<String> names;
    private final Set<String> taken;

    private ScriptEnv(boolean inherit, Map<String, Object> fixed, List<String> names, Set<String> taken) {
        this.inherit = inherit;
        this.fixed = fixed;
        this.names = names;
        this.taken = taken;
    }

    /** For the scripts of the module {@code b} in {@code dir}, planned under the job's environment. */
    static ScriptEnv of(JkBuild b, Path dir) {
        EnvConfig env = b.build().env();
        Map<String, String> caller = BuildEnv.callerEnv();
        Path target = BuildLayout.of(dir, dir, b).moduleTargetDir();
        Map<String, Object> fixed = new TreeMap<>(WorkerEnv.declared(env, dir, target));
        Set<String> names = new TreeSet<>(env.declared());
        // A name at the caller's own value is the caller's, an env input; at another (the module's
        // .env file, vars) it is the plan's.
        fixed.entrySet()
                .removeIf(e -> names.contains(e.getKey()) && e.getValue().equals(caller.get(e.getKey())));
        if (env.inherit()) names.addAll(SuiteEnvReads.keyedNames(caller.keySet(), SuiteEnvReads.Policy.NONE));
        names.removeIf(n -> fixed.containsKey(n) || BuildEnv.refused(n));
        Set<String> taken = new TreeSet<>();
        for (EnvDecl d : env.decls()) {
            if (!(d instanceof EnvDecl.Set) && fixed.containsKey(d.name())) taken.add(d.name());
        }
        return new ScriptEnv(env.inherit(), fixed, new ArrayList<>(names), taken);
    }

    /** {@code action}, a script's, run in and keyed on this environment. */
    void apply(Map<String, Object> action, List<Object> ins, Map<String, Object> spec) {
        for (String name : names) ins.add(J.obj("role", "env", "env", name));
        spec.put(
                SPEC,
                J.obj("inherit", inherit, "names", new ArrayList<Object>(names), "fixed", new LinkedHashMap<>(fixed)));
        action.put("jobEnv", true);
    }

    /** {@code fixed} as key material. */
    String token() {
        StringBuilder out = new StringBuilder(inherit ? "inherit\n" : "");
        fixed.forEach((k, v) -> out.append(k).append('=').append(v).append('\n'));
        return out.toString();
    }

    /** The caller's variables whose values {@link #token} holds. */
    Set<String> taken() {
        return taken;
    }

    /** A script's whole environment where it runs, from its {@code spec} and what jkd sent. */
    static Map<String, String> of(PackWorkerMain.Exec x, Map<String, Object> spec) {
        Map<String, Object> plan = J.map(spec, SPEC);
        boolean inherit = J.bool(plan, "inherit");
        Map<String, String> job = x.jobEnv();
        Map<String, String> base = ChildEnv.map();
        (job == null ? ProcessEnv.all() : job).forEach((name, value) -> {
            if (inherit || WorkerEnv.allowed(name, Os.isWindows())) base.put(name, value);
        });
        List<String> names = J.strs(plan, "names");
        Map<String, Object> fixed = J.map(plan, "fixed");
        Map<String, String> out = CaseRun.childEnv(base, x.env(), names, fixed, JavaHomes.runningJavaHome());
        // A credential of jk's the module declares by name is meant for the script (ChildEnv.withhold).
        Set<String> asked = new HashSet<>(names);
        asked.addAll(fixed.keySet());
        String forwarded = ChildEnv.forwardedValue(asked);
        if (forwarded != null) out.put(ChildEnv.FORWARDED, forwarded);
        return out;
    }
}
