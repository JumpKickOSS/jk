// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.RequestShell;
import cc.jumpkick.config.TestSelection;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.SearchPath;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.model.EnvDecl;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.runtime.base.TestEnv;
import cc.jumpkick.test.SuiteEnvReads;
import cc.jumpkick.test.SuiteReads;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * What a member's {@code java:test} action is keyed on besides its classes, classpath and JDK, and
 * what its test JVM is handed. The rule: tests get the caller's environment, and the result is keyed
 * on what they were found to read.
 *
 * <ul>
 *   <li>The environment jk fixes for every test JVM ({@code TestEnv}: the sandboxed homes and temp
 *       root, locale, zone, terminal, the module's literal {@code [env] vars} and {@code [test] env}
 *       values) rides the spec and is keyed by value, the sandbox's directories as stand-ins.
 *   <li>Everything else comes from the caller. Each variable a run of the suite was found to read
 *       (jk's environment probe, {@code EnvProbe}), each the module forwards by name, and the
 *       variables every JVM reads its options from are env inputs: jkd keys each as a digest of the
 *       caller's value, or unset, and hands the worker exactly those values.
 *   <li>Every file a run was found to read outside what the key already covers (jk's JFR recording,
 *       {@link SuiteReads}) is keyed by content, with the listing of its directory.
 * </ul>
 *
 * <p>What the suite read is kept where jk's engine keeps it ({@link SuiteReads#save}); the worker
 * writes it after each run ({@link CaseRun}) and says the result may not be stored when the run
 * read anything its key did not hold. A suite that listed the environment's names is keyed on the
 * names the caller's environment holds (as jk's engine keys it: {@link SuiteEnvReads#keyedNames}),
 * besides the values it read; one that started a program (which takes the whole environment
 * unseen) or reached another host is not cached.
 */
final class TestInputs {

    /** The variables every JVM reads its options from at start, unseen by the probe. */
    static final List<String> JVM_OPTIONS = List.of("JAVA_TOOL_OPTIONS", "_JAVA_OPTIONS", "JDK_JAVA_OPTIONS");

    /** The stand-ins for this host's sandbox directories in the key. */
    private static final String HOME = "@home";

    private static final String TMP = "@tmp";
    private static final String USER_HOME = "@user-home";

    private TestInputs() {}

    /**
     * One member's test inputs.
     *
     * @param fixedEnv what jk sets in every test JVM's environment, over the caller's
     * @param envToken {@code fixedEnv} as key material, the sandbox's directories as stand-ins
     * @param callerNames the caller's variables the action takes as env inputs
     * @param readsKey the files, listings, programs and hosts the suite was found to read, as one
     *     digest of what they hold now
     * @param readsToken the names alone of what the suite was found to read, for the worker to tell
     *     whether the record moved between plan and run
     * @param namesToken under a suite that listed the environment's names, a digest of the names
     *     the caller's environment holds that its test JVMs may see (less the volatile and the
     *     allow-listed), as key material; null for a suite that listed none
     * @param uncacheable why the action is not cached, or null when it is
     * @param readsFile where the record of what the suite read is kept, and {@code readsWorkspace}
     *     the root its paths are spelled against: named here, where the manifests are read, for the
     *     worker, which reads none
     */
    record Plan(
            Map<String, Object> fixedEnv,
            String envToken,
            List<String> callerNames,
            String readsKey,
            String readsToken,
            boolean networkAllowed,
            @Nullable String namesToken,
            @Nullable String uncacheable,
            Path readsFile,
            Path readsWorkspace,
            SuiteReads.Discovered discovered) {

        /**
         * What planning this action read beyond the manifests and source trees, for jkd's plan
         * cache: the record of what the suite read and the split beside it, each file the
         * suite read (its key holds the content) and the directory it sits in (its key holds the
         * listing), and for each program it started, every place the host's PATH would look for
         * it (present or absent: a program put earlier in the PATH changes which one runs) or the
         * absolute path it was started by.
         */
        void addReads(Set<String> files, Set<String> listings) {
            files.add(readsFile.toString());
            files.add(TestJvms.splitFile(readsFile).toString());
            for (Path f : discovered.files()) {
                files.add(f.toString());
                Path parent = f.getParent();
                if (parent != null) listings.add(parent.toString());
            }
            String path = BuildEnv.machine().get("PATH");
            for (String c : discovered.commands()) {
                Path p = Path.of(c);
                if (p.isAbsolute()) {
                    files.add(p.normalize().toString());
                } else if (!c.contains("/") && !c.contains("\\") && path != null) {
                    List<String> names = new ArrayList<>(List.of(c));
                    String exts = ProcessEnv.get("PATHEXT");
                    if (exts != null && Os.isWindows()) {
                        for (String e : exts.split(";")) if (!e.isEmpty()) names.add(c + e.toLowerCase(Locale.ROOT));
                    }
                    for (String entry : SearchPath.entries(path)) {
                        Path dir = SearchPath.path(entry);
                        if (dir == null || !dir.isAbsolute()) continue;
                        for (String n : names)
                            files.add(dir.resolve(n).normalize().toString());
                    }
                }
            }
        }
    }

    static Plan of(Members.Member m) throws IOException {
        return of(m, TestSelection.DEFAULT);
    }

    /**
     * {@link #of(Members.Member)} for a launch of {@code selection}: what it read is kept apart from
     * every other selection's ({@link SuiteReads#discoveredFile} is per selection, as in jk).
     */
    static Plan of(Members.Member m, TestSelection selection) throws IOException {
        JkBuild b = m.build();
        Path root = m.javaRoot() == null ? m.dir() : m.javaRoot();
        BuildLayout layout = BuildLayout.of(root, m.dir(), b);
        Map<String, String> extras = TestEnv.forModule(b, m.dir(), layout).extras();

        Set<String> literal = new TreeSet<>();
        Set<String> forwarded = new TreeSet<>();
        List<EnvDecl> decls = new ArrayList<>(b.build().env().vars());
        decls.addAll(b.build().testEnv());
        for (EnvDecl d : decls) {
            if (d instanceof EnvDecl.Set) literal.add(d.name());
            else forwarded.add(d.name());
        }
        // What jk's TestEnv only copied from this process's environment (the machine's names, a
        // forwarded name, at this process's own value) is the caller's, not the plan's: it comes in
        // as an env input instead. A value jk sets over one of those names (the fixed locale) is
        // jk's, and stays.
        // The caller's environment: the job's, which the host binds around planning as jk's
        // request shell, else (no job environment) this process's own.
        RequestShell shell = RequestShell.current();
        Map<String, String> here = shell != null ? shell.vars() : ProcessEnv.all();
        Map<String, Object> fixed = new LinkedHashMap<>();
        extras.forEach((k, v) -> {
            boolean copied = (BuildEnv.MACHINE.contains(k) || forwarded.contains(k)) && v.equals(here.get(k));
            if (!copied || literal.contains(k)) fixed.put(k, v);
        });

        SuiteReads.Discovered d = SuiteReads.load(m.dir(), selection);
        Set<String> names = new TreeSet<>(d.env().names());
        names.addAll(forwarded);
        names.addAll(JVM_OPTIONS);
        // Only what the module's [env] policy lets its test JVMs see of the caller's is keyed (a
        // read of a name out of scope saw nothing): as jk keys a scoped suite.
        SuiteEnvReads.Policy policy = SuiteEnvReads.Policy.of(b);
        List<String> caller = new ArrayList<>();
        for (String n : names) {
            if (fixed.containsKey(n) || SuiteEnvReads.volatileName(n) || BuildEnv.withheld(n)) continue;
            boolean seen = policy.strict() ? policy.held(n) : policy.visible(n) || policy.held(n);
            if (!seen && !forwarded.contains(n) && !JVM_OPTIONS.contains(n)) continue;
            caller.add(n);
        }

        List<String> tokens = new ArrayList<>();
        for (String t : SuiteReads.tokens(m.dir(), selection, root)) {
            if (!SuiteEnvReads.isToken(t)) tokens.add(t);
        }
        boolean network = b.build().testNetworkAllowed();
        String why = uncacheable(d, network);
        // A suite that listed the names is keyed on the names the caller's shell holds now (the
        // job's environment, which jkd's plan cache keys the plan on), never on a value it did not
        // read: a variable set or unset reruns it, one whose value moved does only when read.
        String namesToken = d.env().listed()
                ? Hashing.sha256Hex(String.join("\n", SuiteEnvReads.keyedNames(here.keySet(), policy)))
                : null;
        return new Plan(
                fixed,
                envToken(fixed),
                List.copyOf(caller),
                Hashing.sha256Hex(String.join("\n", tokens)),
                describe(d),
                network,
                namesToken,
                why,
                SuiteReads.discoveredFile(m.dir(), selection),
                SuiteReads.workspaceOf(m.dir()),
                d);
    }

    /** Why a suite that read {@code d} is not cached, or null when it may be. */
    static @Nullable String uncacheable(SuiteReads.Discovered d, boolean networkAllowed) {
        if (d.env().whole() || !d.commands().isEmpty())
            return "its tests start programs, which take the whole environment";
        if (d.network() && !networkAllowed)
            return "its tests reached " + d.hosts().iterator().next();
        return null;
    }

    /** The names alone of what a suite was found to read, in one stable line per fact. */
    static String describe(SuiteReads.Discovered d) {
        StringBuilder sb = new StringBuilder();
        for (Path f : new TreeSet<>(d.files())) sb.append("file ").append(f).append('\n');
        for (String c : new TreeSet<>(d.commands()))
            sb.append("proc ").append(c).append('\n');
        for (String h : new TreeSet<>(d.hosts())) sb.append("host ").append(h).append('\n');
        for (String n : new TreeSet<>(d.env().names()))
            sb.append("env ").append(n).append('\n');
        if (d.env().listed()) sb.append("env-listed\n");
        if (d.env().whole()) sb.append("env-whole\n");
        return Hashing.sha256Hex(sb.toString());
    }

    /** The fixed environment as key material: each value with this host's sandbox directories as stand-ins. */
    static String envToken(Map<String, Object> fixed) {
        Map<String, String> standIns = new LinkedHashMap<>();
        put(standIns, fixed.get(TestEnv.JK_HOME), HOME);
        put(standIns, fixed.get("TMPDIR"), TMP);
        put(standIns, System.getProperty("user.home"), USER_HOME);
        StringBuilder sb = new StringBuilder();
        new TreeMap<>(fixed).forEach((k, v) -> {
            String s = String.valueOf(v);
            for (Map.Entry<String, String> e : standIns.entrySet()) s = s.replace(e.getKey(), e.getValue());
            sb.append(k).append('=').append(s).append('\n');
        });
        return sb.toString();
    }

    private static void put(Map<String, String> standIns, @Nullable Object path, String standIn) {
        if (path == null) return;
        String p = String.valueOf(path);
        if (p.length() > 1) standIns.put(p, standIn);
    }
}
