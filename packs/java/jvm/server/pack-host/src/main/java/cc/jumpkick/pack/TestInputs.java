// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.Interpolation;
import cc.jumpkick.config.RequestShell;
import cc.jumpkick.config.TestEnvValues;
import cc.jumpkick.config.TestSelection;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.model.EnvDecl;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.runtime.base.TestEnv;
import cc.jumpkick.test.SuiteEnvReads;
import cc.jumpkick.test.SuiteReads;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.List;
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
 *   <li>Everything else comes from the caller. Each variable the module forwards by name, and the
 *       variables every JVM reads its options from, are env inputs: jkd keys each as a digest of the
 *       caller's value, or unset, and hands the worker exactly those values.
 *   <li>What a run was found to read beyond that (the caller's variables by name, jk's environment
 *       probe {@code EnvProbe}; files outside what the key covers, jk's JFR recording {@link
 *       SuiteReads}, with their directories' listings; the environment's names, for a suite that
 *       listed them) is not in the planned key: the worker reports it after the run ({@link
 *       TestReads#settle}) and jkd stores the result under the key those reads give, valued as they
 *       are now, keeping the names under the planned key. The next request looks them up again and
 *       replays when they hold, the first run's result included.
 * </ul>
 *
 * <p>What the suite read is still kept where jk's engine keeps it ({@link SuiteReads#save}): a
 * suite that started a program (which takes the whole environment unseen) or reached another host
 * is planned not cached. The names the caller's environment holds (as jk's engine keys them: {@link
 * SuiteEnvReads#keyedNames}) ride the key as readable material, keyed only for a run that listed
 * them.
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
     * @param readsKey null: what a run read is keyed by jkd over the reads it reports (the two-level
     *     key), not in the planned key
     * @param namesToken a digest of the names the caller's environment holds that its test JVMs may
     *     see (less the volatile and the allow-listed): readable key material ({@link
     *     #withReadable}), keyed only for a run that listed the environment
     * @param uncacheable why the action is not cached, or null when it is
     * @param readsFile where the record of what the suite read is kept, and {@code readsWorkspace}
     *     the root its paths are spelled against: named here, where the manifests are read, for the
     *     worker, which reads none
     * @param reach what of that record this plan read ({@link #reachFile}): the programs the suite
     *     started and the hosts it reached, which decide whether it is cached
     */
    record Plan(
            Map<String, Object> fixedEnv,
            String envToken,
            List<String> callerNames,
            String readsKey,
            boolean networkAllowed,
            @Nullable String namesToken,
            @Nullable String allNamesToken,
            @Nullable String uncacheable,
            Path readsFile,
            Path readsWorkspace,
            SuiteReads.Discovered reach) {

        /**
         * What planning this action read beyond the manifests and source trees, for jkd's plan
         * cache: the part of the suite's record that decides whether it is cached ({@link
         * #reachFile}) and its split ({@link TestJvms#splitFile}). Not the record itself: the
         * files the suite read are no plan input (jkd keys a run over them), and every run
         * rewrites it. Each of the two is written only when what this plan takes from it changes,
         * so the run that follows a plan leaves that plan standing.
         */
        void addReads(Set<String> files, Set<String> listings) {
            files.add(reachFile(readsFile).toString());
            files.add(TestJvms.splitFile(readsFile).toString());
        }

        /**
         * {@code key} (the planned key material) with the environment's names as readable
         * material: keyed by jkd for a run that reports listing them ({@link TestReads#settle}).
         */
        Map<String, Object> withReadable(Map<String, Object> key) {
            Map<String, Object> out = new LinkedHashMap<>(key);
            List<Object> readable = new ArrayList<>();
            if (namesToken != null) readable.add(Map.of("name", ENV_NAMES, "digest", "sha256:" + namesToken));
            if (allNamesToken != null) readable.add(Map.of("name", ENV_ALL_NAMES, "digest", "sha256:" + allNamesToken));
            if (!readable.isEmpty()) out.put("readable", readable);
            return out;
        }
    }

    /** The readable key item a run that listed the environment's names reports reading. */
    static final String ENV_NAMES = "envNames";

    /**
     * The readable key item a run that started a program reports reading: every name of the
     * caller's a child program could see ({@link #wholeNames}), so a variable set or unset since
     * reruns the suite; each one's value is keyed apart, by name ({@link TestReads#reported}).
     */
    static final String ENV_ALL_NAMES = "envAllNames";

    /**
     * The caller's variables a program a test starts sees (it gets the caller's whole environment
     * beneath the test JVM's own): every name of {@code names} the module's {@code [env]} policy lets
     * the test JVM see, less those jk fixes ({@code fixed}: keyed by their fixed value), the names
     * that move between terminals of one user, jk's withheld ones and {@code JAVA_HOME} (the JDK the
     * tests run on, keyed exactly). Sorted.
     */
    static List<String> wholeNames(Collection<String> names, SuiteEnvReads.Policy policy, Set<String> fixed) {
        Set<String> out = new TreeSet<>();
        for (String n : names) {
            if (fixed.contains(n) || n.equals("JAVA_HOME") || SuiteEnvReads.volatileName(n) || BuildEnv.withheld(n))
                continue;
            if (policy.strict() ? policy.held(n) : policy.visible(n) || policy.held(n)) out.add(n);
        }
        return new ArrayList<>(out);
    }

    /**
     * What a launch of {@code selection} over {@code m} is keyed by: what it read is kept apart from
     * every other selection's ({@link SuiteReads#discoveredFile} is per selection, as in jk).
     */
    static Plan of(Members.Member m, TestSelection selection) throws IOException {
        JkBuild b = m.build();
        BuildLayout layout = BuildLayout.of(m.dir(), m.dir(), b);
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

        Path readsFile = SuiteReads.discoveredFile(m.dir(), selection);
        Path readsWorkspace = SuiteReads.workspaceOf(m.dir());
        SuiteReads.Discovered d = loadReach(readsFile, readsWorkspace);
        Set<String> names = new TreeSet<>(forwarded);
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

        boolean network = b.build().testNetworkAllowed();
        String why = uncacheable(d, network);
        // The names the caller's shell holds now (the job's environment, which jkd's plan cache
        // keys the plan on), keyed for a run that listed them, never a value it did not read: a
        // variable set or unset reruns such a suite, one whose value moved does only when read.
        String namesToken = Hashing.sha256Hex(String.join("\n", SuiteEnvReads.keyedNames(here.keySet(), policy)));
        // Every name a program a test starts could see, keyed only for a run that started one.
        String allNamesToken = Hashing.sha256Hex(String.join("\n", wholeNames(here.keySet(), policy, fixed.keySet())));
        return new Plan(
                fixed,
                envToken(fixed),
                List.copyOf(caller),
                null,
                network,
                namesToken,
                allNamesToken,
                why,
                readsFile,
                readsWorkspace,
                d);
    }

    /**
     * Where the part of a suite's record ({@code readsFile}) that a plan reads is kept: the
     * programs it started and the hosts it reached ({@link #uncacheable}), present only while
     * there are any. A suite that started none and reached no other host (nearly every one) has
     * no such file, before its first run and after it.
     */
    static Path reachFile(Path readsFile) {
        return readsFile.resolveSibling(readsFile.getFileName() + ".reach");
    }

    /** What the suite's last run started and reached ({@link #reachFile}); none before a run found any. */
    static SuiteReads.Discovered loadReach(Path readsFile, Path readsWorkspace) {
        return SuiteReads.load(reachFile(readsFile), readsWorkspace);
    }

    /**
     * Keep the part of {@code d} a plan reads at {@link #reachFile}: written only when it changes,
     * removed when the suite started nothing and reached no other host.
     */
    static void saveReach(Path readsFile, Path readsWorkspace, SuiteReads.Discovered d) {
        Path file = reachFile(readsFile);
        SuiteReads.Discovered reach =
                SuiteReads.Discovered.NONE.with(Set.of(), d.commands(), d.hosts(), SuiteEnvReads.Record.NONE);
        if (reach.equals(SuiteReads.Discovered.NONE)) {
            try {
                Files.deleteIfExists(file);
            } catch (IOException ignored) {
                // the next plan takes the suite as uncached, as its last run said
            }
            return;
        }
        if (!reach.equals(loadReach(readsFile, readsWorkspace))) SuiteReads.save(file, readsWorkspace, reach);
    }

    /**
     * Why a suite that read {@code d} is not cached, or null when it may be: it reached another
     * host, or started a program jk cannot tell apart from another of the same name ({@link
     * TestPrograms#unknowable}). A program it can identify keys the result (by its file's content
     * and the whole environment it saw, {@link TestReads#reported}) instead.
     */
    static @Nullable String uncacheable(SuiteReads.Discovered d, boolean networkAllowed) {
        if (d.network() && !networkAllowed)
            return "its tests reached " + d.hosts().iterator().next();
        for (String c : new TreeSet<>(d.commands())) {
            String why = TestPrograms.unknowable(c);
            if (why != null) return why;
        }
        return null;
    }

    /**
     * The caller's variables whose values {@code fixed} (what {@code b}'s test JVMs get set) took: a
     * declared value's references, a name forwarded or inherited at a value of its own (a {@code
     * .env} file's, this process's), an inherited locale or time zone.
     */
    static Set<String> taken(JkBuild b, Map<String, Object> fixed) {
        Set<String> out = new TreeSet<>();
        List<EnvDecl> decls = new ArrayList<>(b.build().env().decls());
        decls.addAll(b.build().testEnv());
        for (EnvDecl d : decls) {
            if (d instanceof EnvDecl.Set set) {
                out.addAll(Interpolation.references(set.value()));
            } else if (fixed.containsKey(d.name())) {
                out.add(d.name());
            }
        }
        out.removeAll(TestEnvValues.DIRECTORIES);
        Map<String, String> callers = new LinkedHashMap<>(BuildEnv.machine());
        // The locale is jk's own unless inherited, though the caller's may read the same.
        callers.keySet().removeIf(BuildEnv::localeName);
        if (b.build().testJvm().inheritsLocale()) callers.putAll(BuildEnv.locale());
        if (b.build().testJvm().inheritsTimezone() && BuildEnv.timeZone() != null)
            callers.put("TZ", BuildEnv.timeZone());
        callers.forEach((k, v) -> {
            if (v.equals(fixed.get(k))) out.add(k);
        });
        return out;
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
