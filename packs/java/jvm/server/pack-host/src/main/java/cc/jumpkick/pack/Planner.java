// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.MemberFolders;
import cc.jumpkick.config.TestSelection;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.JavaArgs;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.layout.InputTrees;
import cc.jumpkick.layout.ModuleLayout;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.layout.UnreadableDirectory;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Profile;
import cc.jumpkick.orchestrator.SuiteChoice;
import cc.jumpkick.orchestrator.TestClassMatch;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.PluginBuild;
import cc.jumpkick.test.ForkSpec;
import cc.jumpkick.test.JUnitClassFilter;
import java.io.IOException;
import java.io.InterruptedIOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.function.Function;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * plan/actions: the compile, test-fixtures compile, test-compile, test and jar actions of a Java
 * module, with the inputs, outputs and key material jkd keys and caches them by. The pack runs
 * nothing here.
 *
 * <p>The compile's classes declare a reported interface digest (the JVM ABI of every class,
 * {@code ClasspathAbi}), and the compiles that read them take them by interface: an edit that keeps
 * the main ABI does not recompile the tests or the siblings. The test run and the jar take the
 * classes by content.
 *
 * <p>The verb picks the actions: {@code compile} compiles main sources only; {@code package} and
 * {@code dist} compile and jar; {@code build} adds the test compiles and the tests unless the
 * request skips tests; {@code test} is {@code build} with tests.
 */
final class Planner {

    static final String KIND_COMPILE = "java:compile";
    static final String KIND_TEST = "java:test";
    static final String KIND_JAR = "java:jar";
    static final String KEY_VERSION = "java-" + PackHostMain.VERSION;
    /** The test action's report format: the neutral one jkd reads itself ({@link CaseReport}). */
    static final String REPORT_FORMAT = "jk:jsonl";
    /**
     * The test action's live report: the cases of each class that ended with none failed, written
     * as the suite runs ({@link CaseSpool#liveTo}) in {@link #REPORT_FORMAT}, which jkd reads while
     * it is written.
     */
    static final String LIVE_RESULTS = "test-live";
    /** A compile's diagnostics, one JSON object per line: replayed by test/collect on a cache hit. */
    static final String DIAGNOSTICS_FORMAT = "jk-diagnostics";
    /** javac's plugin syntax is one argument: the name and its options, space-separated. */
    static final String PLUGIN_FLAG = "-Xplugin:";

    private final Members members;
    private final Resolutions resolutions;
    private final SiblingGraph graph;
    /** {@link #codeDigest}: this process's, whatever workspace a planner is of. */
    private static volatile @Nullable String codeDigest;

    Planner(Members members, Resolutions resolutions) {
        this.members = members;
        this.resolutions = resolutions;
        this.graph = new SiblingGraph(members);
    }

    /**
     * The verbs whose plans hold the members' main compiles: every verb {@link Want#of} plans, not
     * format, audit, deny or uninstall (planned from sources or the lock alone, {@link #planAll}) nor
     * lock (a resolution only). jkd asks for early resolutions only for these (stepKinds' verbs).
     */
    static final List<String> COMPILE_VERBS = List.of(
            "build",
            "test",
            "run",
            "compile",
            "check",
            "vet",
            "lint",
            "package",
            "dist",
            "native",
            "docs",
            "assemble",
            "image",
            "guard",
            "install",
            "publish");

    /** What a verb plans for each member; {@code program} marks a member's main for {@code jk run}. */
    record Want(boolean jar, boolean tests, boolean runTests, boolean program) {
        static Want of(String verb, Map<String, Object> request) {
            boolean skip = J.bool(request, "skipTests");
            return switch (verb) {
                case "compile", "check", "vet", "lint" -> new Want(false, false, false, false);
                case "package", "dist", "native", "docs", "assemble", "image" -> new Want(true, false, false, false);
                // jk guard is the build with tests skipped, and the guard lanes after it.
                case "guard" -> new Want(true, false, false, false);
                case "run" -> new Want(true, false, false, true);
                // Tests may fork sibling jars (jk's test-plugin-jars), so test is build with tests.
                case "test" -> new Want(true, true, true, false);
                default -> new Want(true, !skip, !skip, false);
            };
        }

        Want withoutProgram() {
            return new Want(jar, tests, runTests, false);
        }

        /** The member's tests compile (a sibling's suite may read them) and do not run. */
        Want withoutTestRun() {
            return new Want(jar, tests, false, program);
        }
    }

    /**
     * The actions without those whose kind a {@code request.skipKinds} pattern matches (a kind, or
     * a glob with {@code *}), nor any that reads one's output: jkd asks a build to compile the tests
     * without running them by skipping the kinds of the test stage.
     */
    static List<Object> skipKinds(List<Object> actions, List<String> patterns) {
        if (patterns.isEmpty()) return actions;
        Set<String> dropped = new HashSet<>();
        boolean more = true;
        while (more) {
            more = false;
            for (Object o : actions) {
                @SuppressWarnings("unchecked")
                Map<String, Object> a = (Map<String, Object>) o;
                String id = J.str(a, "id", "");
                if (dropped.contains(id)) continue;
                boolean skip = patterns.stream().anyMatch(pat -> globMatches(pat, J.str(a, "kind", "")));
                for (Map<String, Object> in : J.maps(a, "inputs")) {
                    String from = J.str(in, "action");
                    if (from != null && dropped.contains(from)) skip = true;
                }
                if (skip) {
                    dropped.add(id);
                    more = true;
                }
            }
        }
        List<Object> out = new ArrayList<>();
        for (Object o : actions) {
            @SuppressWarnings("unchecked")
            Map<String, Object> a = (Map<String, Object>) o;
            if (!dropped.contains(J.str(a, "id", ""))) out.add(o);
        }
        return out;
    }

    /**
     * How many members of plan request {@code p} run their tests: the suites that share the
     * machine's cores ({@link TestJvms#share}), at least one.
     */
    private int testWidth(Map<String, Object> p, Want want, Picked picked) {
        if (!want.runTests()) return 1;
        int n = 0;
        for (Map<String, Object> in : J.maps(p, "members")) {
            Members.Member m = members.get(J.str(in, "member", "."));
            if (m == null || picked.pick().runsTestsOf(m)) n++;
        }
        return Math.max(1, n);
    }

    /** Whether {@code kind} matches {@code pattern}: the same text, or a glob where {@code *} is any run. */
    static boolean globMatches(String pattern, String kind) {
        if (pattern.indexOf('*') < 0) return pattern.equals(kind);
        List<String> parts = new ArrayList<>();
        for (String part : pattern.split("\\*", -1)) parts.add(Pattern.quote(part));
        return kind.matches(String.join(".*", parts));
    }

    Map<String, Object> plan(Map<String, Object> p, PackHostMain.Events ev) throws Exception {
        try {
            return planned(p, ev);
        } catch (UnreadableDirectory e) {
            // What it holds is unknown, so no plan is right: the project's error, not this host's.
            return J.obj(
                    "actions",
                    List.of(),
                    "diagnostics",
                    List.of(J.obj("severity", "error", "code", "java:unreadable", "message", e.getMessage())));
        } catch (StepJvmArgs.NoSuchJar e) {
            return J.obj(
                    "actions",
                    List.of(),
                    "diagnostics",
                    List.of(J.obj(
                            "severity",
                            "error",
                            "code",
                            "java:jvm-args",
                            "message",
                            e.getMessage(),
                            "location",
                            J.obj("file", e.file.toString()))));
        }
    }

    /** The plan of {@code p}, with what holds of every action in it whatever verb and planner made it. */
    @SuppressWarnings("unchecked")
    private Map<String, Object> planAll(Map<String, Object> p, PackHostMain.Events ev) throws Exception {
        Map<String, Object> plan = planVerb(p, ev);
        if (plan.get("actions") instanceof List<?> actions) {
            InputOrder.key((List<Object>) actions);
            ExtensionHelpers.plan(members, (List<Object>) actions);
        }
        return plan;
    }

    private Map<String, Object> planned(Map<String, Object> p, PackHostMain.Events ev) throws Exception {
        if (!J.bool(p, "early")) return Resolutions.planning(() -> planAll(p, ev));
        // PlanParams.early: planned from the members' early resolutions alone (a member without one
        // is refused: Resolutions never solves for it), answering only what may run early.
        Map<String, Object> asked = new LinkedHashMap<>(p);
        Set<String> keep = new TreeSet<>();
        asked.put("members", earlyMembers(p, keep));
        if (keep.isEmpty()) return J.obj("actions", List.of(), "diagnostics", List.of());
        return resolutions.early(() -> early(keep, Resolutions.planning(() -> planAll(asked, (type, fields) -> {}))));
    }

    /**
     * The members of {@code p} an early plan answers, the ids of their actions it keeps in {@code
     * keep}: each member's main compiles (javac, and the Kotlin compile ahead of it). A member with
     * Groovy or Scala sources keeps its compiles for the real plan (not shown equal yet), so it is
     * not planned: that would resolve its compiler beside the resolve fetching it.
     */
    private List<Object> earlyMembers(Map<String, Object> p, Set<String> keep) {
        List<Object> out = new ArrayList<>();
        for (Map<String, Object> in : J.maps(p, "members")) {
            Members.Member m = members.require(
                    J.str(in, "member", "."),
                    Path.of(J.str(in, "dir", ".")).toAbsolutePath().normalize());
            Langs.Mix mix = Langs.mix(m, Part.MAIN);
            if (mix.groovy() || mix.scala()) continue;
            keep.add(prefix(m) + KIND_COMPILE);
            if (mix.kotlin()) keep.add(prefix(m) + KIND_COMPILE + "-kotlin");
            out.add(in);
        }
        return out;
    }

    /**
     * The actions of {@code planned} that may run while the resolve runs, those {@code keep} names:
     * main compiles, which read nothing but their member's main graph's rows and its siblings' main
     * compiles, keyed as the plan after the resolve keys them. Only error diagnostics are kept: the rest is an early view's (a lock-pin check against a
     * lock not finished), and jkd plans nothing early of a member whose answer holds an error.
     */
    @SuppressWarnings("unchecked")
    private static Map<String, Object> early(Set<String> keep, Map<String, Object> planned) {
        List<Object> actions = new ArrayList<>();
        for (Object o : (List<Object>) planned.getOrDefault("actions", List.of())) {
            if (o instanceof Map<?, ?> a && keep.contains(String.valueOf(a.get("id")))) actions.add(o);
        }
        List<Object> errors = new ArrayList<>();
        for (Object o : (List<Object>) planned.getOrDefault("diagnostics", List.of())) {
            if (o instanceof Map<?, ?> d && "error".equals(d.get("severity"))) errors.add(o);
        }
        return J.obj("actions", actions, "diagnostics", errors);
    }

    private Map<String, Object> planVerb(Map<String, Object> p, PackHostMain.Events ev) throws Exception {
        Map<String, String> bound = new TreeMap<>();
        Map<String, String> homes = new TreeMap<>();
        TestJdk.Runs testJdks = new TestJdk.Runs();
        Map<String, Path> graals = new TreeMap<>();
        Map<String, Jdk> compileJdks = new TreeMap<>();
        for (Map<String, Object> b : J.maps(p, "toolchains")) {
            if (testJdks.bound(b)) continue;
            if (NativeTool.ROLE.equals(J.str(b, "role", ""))) {
                graals.put(J.str(b, "member", ""), Path.of(J.str(b, "home", "")));
                continue;
            }
            if (CompilePools.ROLE.equals(J.str(b, "role", ""))) {
                compileJdks.put(J.str(b, "member", ""), new Jdk(J.str(b, "toolchain", ""), J.str(b, "home", "")));
                continue;
            }
            bound.put(J.str(b, "member", ""), J.str(b, "toolchain", ""));
            homes.put(J.str(b, "member", ""), J.str(b, "home", ""));
        }
        if ("format".equals(J.str(p, "verb", ""))) return CheckVerbs.format(p, members, resolutions, codeDigest());
        if (Quality.LOCK_VERBS.contains(J.str(p, "verb", "")))
            return CheckVerbs.lockVerb(p, members, resolutions, codeDigest());
        if (Uninstall.VERB.equals(J.str(p, "verb", ""))) return Uninstall.plan(p, members, codeDigest());
        Want want = Want.of(J.str(p, "verb", "build"), J.map(p, "request"));
        List<Object> actions = new ArrayList<>();
        List<Object> diags = new ArrayList<>();
        // The tests the request selects and the profile it builds under, as jk's engine reads them.
        Picked picked = new Picked(TestPick.of(J.map(p, "request")), diags);
        picked.graals.putAll(graals);
        picked.compileJdks.putAll(compileJdks);
        if (want.runTests() && !picked.pick().unsupported.isEmpty()) {
            diags.add(J.obj(
                    "severity",
                    "error",
                    "code",
                    "java:test-unsupported",
                    "message",
                    "the Java pack does not do " + String.join(" or ", picked.pick().unsupported)
                            + " for a test run yet"));
        }
        MemberActions.Seams seams = new MemberActions.Seams(
                members,
                resolutions,
                graph,
                codeDigest(),
                picked,
                diags,
                J.maps(p, "upstream"),
                testWidth(p, want, picked),
                judges(J.str(p, "verb", ""), want, picked.pick(), J.map(p, "request")));
        // jk run starts a member nothing else in the plan depends on: a dependency's own main
        // (the engine under the CLI) is not the program asked for.
        Set<String> dependedOn = new TreeSet<>();
        if (want.program()) {
            for (Map<String, Object> in : J.maps(p, "members")) {
                String id = J.str(in, "member", ".");
                for (Members.Member s : members.closure(id, Members.OWN)) {
                    if (!s.id().equals(id)) dependedOn.add(s.id());
                }
            }
        }
        if ("image".equals(J.str(p, "verb", ""))) {
            Programs.Choice chosen = Images.choose(p, members);
            picked.images.addAll(chosen.members());
            if (chosen.refusal() != null) diags.add(chosen.refusal());
        }
        if ("native".equals(J.str(p, "verb", ""))) {
            Programs.Choice chosen = Natives.choose(p, members);
            picked.natives.addAll(chosen.members());
            if (chosen.refusal() != null) diags.add(chosen.refusal());
        }
        List<Quality.Planned> guarded = new ArrayList<>();
        for (Map<String, Object> in : J.maps(p, "members")) {
            String id = J.str(in, "member", ".");
            Want wantHere = dependedOn.contains(id) ? want.withoutProgram() : want;
            planMember(p, in, bound, homes, testJdks, wantHere, seams, ev, actions, guarded);
        }
        if (want.runTests()) diags.addAll(testJdks.diagnostics());
        // jk guard, and jk test -g: the guard lanes after the members' actions.
        if (guardLanes(J.str(p, "verb", ""), want, picked.pick()) && !guarded.isEmpty()) {
            // Whether a member has guard tests is read from the disk; a simple layout's are outside
            // the trees the descriptor's planCache names.
            for (Quality.Planned g : guarded)
                if (g.m().simpleLayout())
                    picked.readTrees.add(g.m().dir().resolve(TestSuites.GUARD).toString());
            actions.addAll(Quality.guard(
                    guarded,
                    members.all(),
                    members.frontEndDirs(),
                    J.strs(p, "later"),
                    workspaceRoot(p),
                    J.map(p, "request"),
                    codeDigest(),
                    diags,
                    resolutions,
                    picked));
        }
        if (want.runTests()) selectionDiagnostics(picked, diags);
        soften(actions);
        actions = skipKinds(actions, J.strs(J.map(p, "request"), "skipKinds"));
        Delivered.mark(J.str(p, "verb", ""), actions);
        // The workspace root's after-build and guard stems, after every member's remaining actions.
        String verbHere = J.str(p, "verb", "");
        actions.addAll(RootLogic.plan(
                guarded,
                actions,
                workspaceRoot(p),
                verbHere.equals("build") || verbHere.equals("test"),
                want.runTests() && picked.pick().guard(),
                codeDigest(),
                diags));
        // The parts of request.tests this plan honoured (PlanResult.appliedTests): jkd fails a job
        // whose selection sets a part a pack planning tests did not list.
        List<Object> applied = new ArrayList<>();
        if (picked.pick().given && picked.pick().unsupported.isEmpty()) {
            applied.addAll(List.of("suites", "allSuites", "includeTags", "excludeTags", "containers", "cases"));
            if (picked.pick().guard()) applied.add("guard");
        }
        if (picked.pick().coverage) applied.add("coverage"); // it selects nothing, so it may come alone
        return J.obj(
                "actions",
                actions,
                "images",
                picked.imagePlans,
                "diagnostics",
                diags,
                "needs",
                picked.needs.isEmpty() ? null : picked.needs,
                "appliedTests",
                applied.isEmpty() ? null : applied,
                "unknownSuites",
                want.runTests() && !picked.unknownSuites().isEmpty() ? picked.unknownSuites() : null,
                "suites",
                want.runTests() && !picked.unknownSuites().isEmpty() ? new ArrayList<Object>(picked.known) : null,
                "reads",
                J.obj(
                        "files",
                        picked.readFiles.isEmpty() ? null : new ArrayList<Object>(picked.readFiles),
                        "digests",
                        picked.readDigests.isEmpty() ? null : new TreeMap<String, Object>(picked.readDigests),
                        "listings",
                        picked.readListings.isEmpty() ? null : new ArrayList<Object>(picked.readListings),
                        "holders",
                        picked.searchedForSrc.isEmpty()
                                ? null
                                : picked.searchedForSrc.entrySet().stream()
                                        .<Object>map(
                                                e -> J.obj("dir", e.getKey(), "entry", "src", "held", e.getValue()))
                                        .toList(),
                        "trees",
                        picked.readTrees.isEmpty() ? null : new ArrayList<Object>(picked.readTrees),
                        "dirs",
                        BuildLogic.readDirs(
                                members,
                                J.maps(p, "members").stream()
                                        .map(in -> J.str(in, "member", "."))
                                        .toList(),
                                workspaceRoot(p))));
    }

    /** Whether the plan ends with the guard lanes: jk guard, or a test run asked for with -g. */
    static boolean guardLanes(String verb, Want want, TestPick pick) {
        return "guard".equals(verb) || (want.runTests() && pick.guard());
    }

    /** Whether the plan judges the code: the guard lanes, not asked only to explain or freeze a rule. */
    static boolean judges(String verb, Want want, TestPick pick, Map<String, Object> request) {
        Map<String, Object> ask = J.map(request, "guard");
        return guardLanes(verb, want, pick)
                && !J.bool(ask, "explain")
                && !J.bool(ask, "freeze")
                && J.str(ask, "schema", "").isBlank();
    }

    /**
     * One member of a plan request: its model and resolution, the JDKs it compiles and runs on,
     * what it asks for that the pack does not do, then its actions ({@link MemberActions}) and
     * what it ships beside its jar, added to {@code actions}; the member and its actions in {@code
     * guarded}, for the guard lanes and the root's build-logic stems.
     */
    private void planMember(
            Map<String, Object> p,
            Map<String, Object> in,
            Map<String, String> bound,
            Map<String, String> homes,
            TestJdk.Runs testJdks,
            Want want,
            MemberActions.Seams seams,
            PackHostMain.Events ev,
            List<Object> actions,
            List<Quality.Planned> guarded)
            throws Exception {
        String verb = J.str(p, "verb", "");
        List<Object> diags = seams.diags();
        String id = J.str(in, "member", ".");
        Path dir = Path.of(J.str(in, "dir", ".")).toAbsolutePath().normalize();
        // jk assemble's one-off --fat or --minified, applied to the member's model (Bundles).
        Members.Member m = Bundles.override(members.require(id, dir), verb, J.map(p, "request"));
        Resolutions.Resolved r = resolutions.get(id);
        if (r == null) {
            // A host restarted between resolve and plan, or a pack without deps/resolve calls.
            r = resolutions.resolveMember(m, null, "lock", Resolutions.offlineByEnv());
        }
        // The request's build variants (jk build --variant), folded into the member's model; the
        // lock holds every value's rows, the classpaths are the selected one's.
        if (!m.build().variants().isEmpty()) {
            try {
                m = VariantPick.apply(m, verb, J.map(p, "request"), PackHostMain.jobEnv(p));
            } catch (JkBuildParseException e) {
                diags.add(manifestDiagnostic(m, "error", "java:variant", m.name() + ": " + e.getMessage()));
                return;
            }
            r = resolutions.selected(m, r);
        } else {
            m = VariantPick.secretsApart(m);
        }
        String toolchain = bound.getOrDefault(id, "");
        String home = homes.getOrDefault(id, "");
        Path own = Path.of(System.getProperty("java.home"));
        String ownToolchain = "toolchain:" + JdkToolchain.KIND + ":" + JdkToolchain.identityOf(own);
        if (toolchain.isEmpty() || home.isEmpty()) {
            home = own.toString();
            toolchain = ownToolchain;
        }
        // What jk run and the plugin workers run on: the member's JDK, unless it is older than
        // the one the pack compiles with (its workers are built for the pack's). Then [java]
        // version is a language level (compiled with --release).
        Jdk runs = feature(Path.of(home)) >= Runtime.version().feature()
                ? new Jdk(toolchain, home)
                : new Jdk(ownToolchain, own.toString());
        // What compiles a level this host's JDK does not know: the member's, or the newer one bound
        // for a [java.multi-release] entry's or the tests' level.
        Jdk newest = seams.picked().compileJdks.getOrDefault(id, runs);
        String unknown = CompilePools.unknownLevel(m, newest);
        if (unknown != null) {
            diags.add(manifestDiagnostic(m, "error", "java:jdk", unknown));
            return;
        }
        ev.emit("label", J.obj("text", "planning " + m.name()));
        seams.picked().readDeclared(m);
        if (!buildable(m, want.runTests(), diags)) return;
        if (!pluginsMayRun(m, seams.picked(), diags)) return;
        Want wantHere = want;
        if (wantHere.runTests() && !seams.picked().pick().runsTestsOf(m)) wantHere = wantHere.withoutTestRun();
        Profile profile;
        try {
            profile = seams.picked().pick().profileOf(m);
        } catch (IllegalArgumentException | IllegalStateException e) {
            diags.add(manifestDiagnostic(m, "error", "java:profile", m.name() + ": " + e.getMessage()));
            return;
        }
        // What the tests run on: the JDK of their own line jkd bound (TestJdk), as jk's engine
        // forks them on the JDK it ensured for [java] version, so a [java] version = 17 suite sees JDK 17's
        // locales and zones, unless a jar on their class path is built for a newer line; else the
        // member's or the pack's, the first that meets their line (never an older JDK:
        // TestJdk.Runs says, as an error, when neither does).
        ClassLevels.Need need = wantHere.runTests()
                ? ClassLevels.of(testClassPath(r), resolutions.jkd(), JkStores.store(), testJdks.unread)
                : ClassLevels.Need.NONE;
        Jdk tests = testJdks.forMember(m, new Jdk(toolchain, home), new Jdk(ownToolchain, own.toString()), need);
        MemberActions member = new MemberActions(seams, m, r, toolchain, runs, newest, tests, wantHere, profile);
        List<Object> planned = member.plan();
        NestedMembers.leaveOut(m.dir(), planned);
        ProcessorFiles.into(m, planned, seams.picked());
        if (wantHere.runTests()) {
            String junit = JUnitFloor.tooOld(m.name(), r.testRuntime());
            if (junit != null && planned.removeIf(a -> KIND_TEST.equals(((Map<?, ?>) a).get("kind")))) {
                diags.add(manifestDiagnostic(m, "error", "java:test-junit", junit));
            }
            testJdks.ran(m, tests, need);
            Map<String, Object> nearer = TestJdk.raised(m, tests, need);
            if (nearer != null) seams.picked().needs.add(nearer);
        }
        actions.addAll(planned);
        guarded.add(new Quality.Planned(m, planned));
        // What the member ships beside its jar, and jk install / jk publish (Shipping).
        if (wantHere.jar()) {
            List<Object> shipped = shipping(m, r, runs, planned, member.provided.compile(), p, seams.picked(), diags);
            NestedMembers.leaveOut(m.dir(), shipped);
            actions.addAll(shipped);
        }
    }

    /**
     * Whether the pack builds {@code m}: what the module asks for that the pack
     * does not do leaves it unbuilt (a language, generator or battery; never plain Java in silence)
     * or is said (a missing artifact or check, and what only the tests miss when {@code runsTests}).
     * Each finding goes to {@code diags}. A member {@code jk assemble} has no bundle to make of is
     * built all the same: another's bundle holds its jar, and jkd refuses a job no member of which
     * has one ({@link Delivered}). An artifact a verb of its own builds ({@link Unsupported.Effect#OWN_VERB}) is never
     * said: a build is not degraded for lacking what {@code jk image} makes.
     */
    private static boolean buildable(Members.Member m, boolean runsTests, List<Object> diags) {
        boolean notBuilt = false;
        for (Unsupported.Finding f : Unsupported.findings(m)) {
            if (f.table().equals("node")) {
                // A front end is the node pack's member, carried under static/ (assetSiblings).
                String why = Unsupported.frontEnd(m);
                if (why != null && (why.startsWith("not built") || runsTests))
                    diags.add(manifestDiagnostic(
                            m,
                            why.startsWith("not built") ? "error" : "warning",
                            "java:unsupported",
                            m.name() + ": " + why));
                continue;
            }
            if (f.effect() == Unsupported.Effect.OWN_VERB) continue;
            if (f.effect() == Unsupported.Effect.TESTS_WITHOUT && !runsTests) continue;
            boolean skip = f.effect() == Unsupported.Effect.NOT_BUILT;
            notBuilt |= skip;
            // A member planned nothing fails the job: a green build or test run would claim a
            // module (or its tests) that was never built. One built without an extra warns.
            diags.add(manifestDiagnostic(
                    m,
                    skip ? "error" : "warning",
                    "java:unsupported",
                    m.name() + (skip ? ": not built: " : ": built without " + f.table() + ": ") + f.message()));
        }
        return !notBuilt;
    }

    /**
     * Whether {@code m}'s third-party plugins may run ({@link ThirdPartyPlugins#gate}): each pin
     * matches its jar and the user trusts each jar. A refusal is an error and leaves the member
     * unplanned, so nothing of it and nothing of the plugin runs. The trust list and the declared
     * jars are the plan's reads, so a cached plan is made again when either moves.
     */
    private boolean pluginsMayRun(Members.Member m, Picked picked, List<Object> diags) {
        if (m.build().plugins().isEmpty()) return true;
        ThirdPartyPlugins.Gate gate = ThirdPartyPlugins.gate(m, resolutions);
        synchronized (picked) {
            picked.readFiles.addAll(gate.reads());
        }
        for (String why : gate.refusals()) {
            diags.add(manifestDiagnostic(m, "error", "java:plugin-trust", m.name() + ": not built: " + why));
        }
        return gate.refusals().isEmpty();
    }

    /** A diagnostic about {@code m}, located at its manifest. */
    private static Map<String, Object> manifestDiagnostic(
            Members.Member m, String severity, String code, String message) {
        return J.obj(
                "severity",
                severity,
                "code",
                code,
                "message",
                message,
                "location",
                J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString()));
    }

    /**
     * What the request's test selection matched nowhere, judged over the whole request since most
     * members lack a given class: a --class selection no member's tests could match is a typo,
     * never a green run (jk's TestClassMatch). A suite no member has is said in the answer's
     * unknownSuites ({@link Picked#unknownSuites}), which jkd refuses in every pack's words.
     */
    private static void selectionDiagnostics(Picked picked, List<Object> diags) {
        if (picked.pick().given && !picked.pick().selection.classes().isEmpty() && !picked.matched) {
            diags.add(J.obj(
                    "severity",
                    "error",
                    "code",
                    TestClassMatch.NO_TESTS_MATCHED,
                    "message",
                    TestPick.noMatch(picked.pick().selection.classes())));
        }
    }

    /** One plan request's selection, and what planning its members found of it. */
    static final class Picked {
        private final TestPick pick;
        final List<Object> diags;
        /** Whether a member's test sources may hold a class the --class patterns name. */
        boolean matched;
        /** The GraalVM jkd bound for a member's image, by member ({@link NativeTool#ROLE}). */
        final Map<String, Path> graals = new TreeMap<>();

        /** The JDK jkd bound for what a member compiles above its own level ({@link CompilePools#ROLE}). */
        final Map<String, Jdk> compileJdks = new TreeMap<>();

        /** The toolchains the plan needs and was not given (PlanResult.needs). */
        final List<Object> needs = new ArrayList<>();

        /** The suites asked for that a member lacks, and the suites the members have. */
        final Set<String> missing = new TreeSet<>();

        final Set<String> known = new TreeSet<>();
        /**
         * What the plan's test actions read besides the manifests and trees the descriptor's
         * planCache names (PlanReads): files, absent ones included, and single directories' entries.
         */
        final Set<String> readFiles = new TreeSet<>();

        /** What {@link BuildInfoFiles} read of each checkout, by its top directory. */
        final Map<Path, BuildInfoFiles.Checkout> checkouts = new TreeMap<>();

        /** The content ("sha256:<hex>") the plan read of some of {@link #readFiles}, by path. */
        final Map<String, String> readDigests = new TreeMap<>();

        final Set<String> readListings = new TreeSet<>();

        /**
         * Directories searched for their own directories that hold a {@code src} directory, with the
         * names of those that did (PlanReads.holders).
         */
        final Map<String, List<Object>> searchedForSrc = new TreeMap<>();

        /**
         * What {@code resolve} answers of the suite roots of {@code m}, and what it read reported: in
         * the simple layout which directories of the member are suites is outside the trees the
         * descriptor names. The search comes first: jkd searches again after the answer, so what
         * comes or goes between the two is seen.
         */
        List<String> suiteRoots(Members.Member m, Function<Members.Member, List<String>> resolve) {
            if (m.simpleLayout()) {
                Path dir = SiblingGraph.norm(m.dir());
                searchForSrc(dir);
                for (String n : TestSuites.simpleCandidates(dir)) {
                    Path src = TestSuites.simpleSuiteSrc(dir, n);
                    if (Files.isDirectory(src)) readTrees.add(src.toString());
                }
                // A jk.toml makes the folder a project of its own (MemberFolders), and its going a suite.
                for (Object n : searchedForSrc.getOrDefault(dir.toString(), List.of())) {
                    readFiles.add(dir.resolve(String.valueOf(n))
                            .resolve(ManifestNames.MANIFEST)
                            .toString());
                }
            }
            return resolve.apply(m);
        }

        /**
         * Searches {@code dir}, once. A name outside ASCII is passed over: it names no suite, and
         * where the locale cannot spell it, it is no path either.
         */
        private void searchForSrc(Path dir) {
            searchedForSrc.computeIfAbsent(dir.toString(), d -> {
                List<Object> held = new ArrayList<>();
                for (String n : InputTrees.childDirectoryNames(dir)) {
                    if (n.chars().allMatch(c -> c < 0x80)
                            && Files.isDirectory(dir.resolve(n).resolve("src"))) held.add(n);
                }
                return held;
            });
        }

        /** Reports a source root a manifest names, a directory or one file, whether it is there or not. */
        void readRoot(Path member, String root) {
            Path p = SiblingGraph.norm(member.resolve(root));
            (Files.isRegularFile(p) ? readFiles : readTrees).add(p.toString());
        }

        /**
         * Reports the source roots {@code m}'s manifest and plugins name beside its layout's ({@link
         * Members#declaredRoots}): whether one is there, and what lies in it, decides what is planned.
         */
        void readDeclared(Members.Member m) {
            for (String root : Members.declaredRoots(m)) readRoot(m.dir(), root);
        }

        /**
         * Reports a tool the plan names by its path in jk's store, and answers its digest: once the
         * store has lost it the plan is made again, and the tool with it.
         */
        String readTool(Path tool) throws IOException {
            String digest = Plugins.toolDigest(tool);
            if (Files.isDirectory(tool)) readToolDirectory(tool);
            else read(tool, digest);
            return digest;
        }

        /**
         * Reports a tool that is a directory of jk's store, a closure or an unpacked archive under a
         * name of its content, by the files that say it is whole, a closure's jars among them: a lost
         * one is had again by the next plan. The directory itself is stamped by each use, this
         * plan's among them.
         */
        void readToolDirectory(Path dir) throws IOException {
            List<Path> whole = PluginBuild.wholeFiles(dir);
            if (whole.isEmpty()) readListings.add(dir.toString());
            for (Path file : whole) read(file, Plugins.toolDigest(file));
        }

        /** The members {@code jk image} builds an image of ({@link Images#choose}). */
        final Set<String> images = new TreeSet<>();

        /** What goes into each of those images (PlanResult.images), as jkd makes them. */
        final List<Object> imagePlans = new ArrayList<>();

        /** The members {@code jk native} builds an executable of ({@link Natives#choose}). */
        final Set<String> natives = new TreeSet<>();

        /** Directories read with every directory below them (an extra-src root outside the member). */
        final Set<String> readTrees = new TreeSet<>();

        Picked(TestPick pick, List<Object> diags) {
            this.pick = pick;
            this.diags = diags;
        }

        TestPick pick() {
            return pick;
        }

        /** The suites asked for that no member planned has (PlanResult.unknownSuites), as asked. */
        List<Object> unknownSuites() {
            if (!pick.given) return List.of();
            List<Object> out = new ArrayList<>();
            for (String s : missing) {
                if (!known.contains(s)) out.add(s);
            }
            return out;
        }

        /** Records that the plan read {@code file}, which held the content of SHA-256 {@code sha256Hex}. */
        void read(Path file, String sha256Hex) {
            readFiles.add(file.toString());
            readDigests.put(file.toString(), "sha256:" + sha256Hex);
        }
    }

    /** The step kind of {@code jk format}. */
    static final String KIND_FORMAT = "java:format";

    /** jkd's workspace root: a member's directory less its id (the member's path under the root). */
    static Path workspaceRoot(Map<String, Object> p) {
        for (Map<String, Object> in : J.maps(p, "members")) {
            String id = J.str(in, "member", ".");
            Path dir = Path.of(J.str(in, "dir", ".")).toAbsolutePath().normalize();
            if (id.equals(".") || id.isEmpty()) return dir;
            Path root = dir;
            for (String seg : id.split("/")) {
                if (!seg.isEmpty() && root.getParent() != null) root = root.getParent();
            }
            return root;
        }
        return Path.of(".").toAbsolutePath().normalize();
    }

    /**
     * {@code jk run}'s argv, as jk's engine starts the program ({@code ExecPlans}): the JDK's java,
     * the member's {@code [java.application] jvm-args}, then the runnable jar.
     */
    static List<Object> launchArgv(JkBuild b) {
        List<Object> argv = new ArrayList<>();
        argv.add("${toolchain}/bin/java");
        argv.addAll(b.applicationJvmArgs());
        argv.add("-jar");
        argv.add("${output:jar}");
        return argv;
    }

    /**
     * The program {@code argv} starts, for {@code jk run} and {@code jk dev}: on the caller's terminal as
     * it is, and in UTF-8 where jk reads what it prints. {@code hint} is what may be why it failed.
     */
    static Map<String, Object> program(List<Object> argv, @Nullable String hint) {
        return J.obj(
                "name",
                ".",
                "output",
                "jar",
                "argv",
                argv,
                "capturedArgs",
                new ArrayList<Object>(JavaArgs.UTF8_OUTPUT),
                "hint",
                hint);
    }

    /** {@link Shipping#actions} for a member whose jar {@code planned} holds. */
    private List<Object> shipping(
            Members.Member m,
            Resolutions.Resolved r,
            Jdk jdk,
            List<Object> planned,
            PluginProvided.Lane provided,
            Map<String, Object> p,
            Picked picked,
            List<Object> diags)
            throws IOException {
        String verb = J.str(p, "verb", "build");
        Map<String, Object> request = J.map(p, "request");
        Map<String, String> env = PackHostMain.jobEnv(p);
        Map<String, Object> program = LibraryJar.shipped(m, members, verb);
        if (program != null) diags.add(program);
        String jar = prefix(m) + "java:jar";
        String toolchain = jdk.toolchain();
        for (Object o : planned) {
            if (o instanceof Map<?, ?> a && jar.equals(a.get("id")) && a.get("toolchain") instanceof String t)
                toolchain = t;
        }
        // jk install and jk publish come after the member's tests, as jk's tails come after its
        // build: a failing suite installs and publishes nothing.
        List<Object> gates = new ArrayList<>();
        for (Object o : planned) {
            if (!(o instanceof Map<?, ?> a) || !KIND_TEST.equals(a.get("kind"))) continue;
            if (a.get("outputs") instanceof List<?> outs
                    && !outs.isEmpty()
                    && outs.getFirst() instanceof Map<?, ?> first)
                gates.add(J.obj("role", "after", "action", a.get("id"), "output", first.get("name")));
        }
        Shipping.Context c = new Shipping.Context(
                m,
                resolutions,
                Langs.published(m, members.shipped(m)),
                r,
                toolchain,
                jdk,
                codeDigest(),
                ClassesTransform.classesAction(m),
                jar,
                Shipping.readsRuntime(m.build())
                                || picked.natives.contains(m.id())
                                || Bundles.readsRuntime(m.build(), verb)
                                || AotCaches.asked(request)
                        ? graph.runtimeDeps(
                                m, r, Unshipped.of(m.build(), m.dir(), r.lock()).packages(r.runtime()))
                        : List.of(),
                mainClass(m),
                members.siblingCoordinates(),
                members.skippedSiblings(m),
                gates,
                siblingClasspath(m),
                provided,
                env == null ? ProcessEnv.all() : env,
                picked);
        List<Object> out = new ArrayList<>(Shipping.actions(c, verb, request, diags));
        RepoGroup repos = resolutions.repositories(m);
        try {
            // The native executable (Natives), then the minified jar and the war (Bundles).
            if (picked.natives.contains(m.id())) Natives.plan(c, members, repos, request, diags, out);
            out.addAll(Bundles.actions(c, new Bundles.Seams(members, repos, m.dir()), diags));
            if (picked.images.contains(m.id())) {
                Images.plan(
                        c,
                        members,
                        Images.settings(p, m.id()),
                        J.map(request, "image"),
                        new Images.Into(out, picked.imagePlans, diags));
            }
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new InterruptedIOException("planning " + m.name() + "'s bundles");
        }
        return out;
    }

    /**
     * jkd keys an action on its toolchain's exact install unless the action says any install that
     * satisfies the request will do. A compile or a jar is the same from any JDK of its level; a
     * test run is not, and is the one action planned with {@code toolchainExact}.
     */
    @SuppressWarnings("unchecked")
    private static void soften(List<Object> actions) {
        for (Object o : actions) {
            if (!(o instanceof Map<?, ?> raw)) continue;
            Map<String, Object> a = (Map<String, Object>) raw;
            boolean exact = Boolean.TRUE.equals(a.remove("toolchainExact"));
            if (!exact && a.get("toolchain") != null) a.put("toolchainSoft", true);
        }
    }

    /** The action-id prefix of a member: its id, or its name for the workspace root. */
    static String prefix(Members.Member m) {
        return (m.id().equals(".") ? m.name() : m.id()) + ":";
    }

    /** An output of a sibling's action, as a classpath input names it. */
    record SiblingOutput(String action, String output, boolean classes) {}

    /** The role of a compile's producer-state inputs: the state of the compile behind a classpath entry. */
    static final String ROLE_PRODUCER_STATE = "producer-state";

    /**
     * A compile classpath entry from another action's output. A classes tree is read by interface,
     * and comes with its producer's state (an unkeyed hint, under the same name): the compile gives
     * Zinc the producer's analysis, so an API change recompiles the sources that read the changed
     * classes rather than every source that read the tree (jk's {@code ProducerAnalyses}).
     */
    static void classpath(List<Object> ins, String action, String output, boolean classes) {
        if (!classes) {
            ins.add(J.obj("role", "classpath", "action", action, "output", output));
            return;
        }
        ins.add(J.obj("role", "classpath", "name", action, "action", action, "output", output, "interface", true));
        ins.add(J.obj("role", ROLE_PRODUCER_STATE, "name", action, "action", action, "state", true));
    }

    /** The siblings' outputs {@code m}'s main compile reads, as classpath inputs. */
    private List<Object> siblingClasspath(Members.Member m) {
        List<Object> out = new ArrayList<>();
        for (SiblingOutput s : graph.siblings(m, ClasspathResolver.COMPILE_MAIN, false)) {
            out.add(J.obj("role", "classpath", "action", s.action(), "output", s.output()));
        }
        return out;
    }

    /** The jars a member's test JVMs load: the tests' class path and the runner's own rows. */
    private static List<Resolutions.Pkg> testClassPath(Resolutions.Resolved r) {
        List<Resolutions.Pkg> out = new ArrayList<>(r.testRuntime());
        out.addAll(r.testRunner());
        return out;
    }

    /** A JDK: its toolchain id and its home on this machine. */
    record Jdk(String toolchain, String home) {}

    /** How a launch of {@code suites} under {@code selection} forks. */
    static ForkSpec forkSpec(JkBuild b, TestSelection selection, Set<String> suites) {
        BuildBlock build = b.build();
        return new ForkSpec(
                build.testAssertions(),
                build.testFailureSnapshot(),
                build.testIdleTimeoutMs(),
                build.testSerialTags(),
                selection.includeTags(),
                selection.excludeTags(),
                selection.classes(),
                JUnitClassFilter.unrunClasses(build),
                SuiteChoice.fastTier(suites, selection, b),
                build.testScan().nestedClasses());
    }

    /** A JDK's feature version, from its {@code release} file; 0 when unknown. */
    static int feature(Path home) {
        try {
            Matcher v =
                    Pattern.compile("(?m)^JAVA_VERSION=\"(\\d+)").matcher(Files.readString(home.resolve("release")));
            return v.find() ? Integer.parseInt(v.group(1)) : 0;
        } catch (IOException | RuntimeException e) {
            return 0;
        }
    }

    /**
     * The javac argv of a compile: {@code base} (debug info, lint), then one {@code -Xplugin:}
     * element per {@code [java.javac.plugins]} entry, then {@code [java.javac] args} verbatim, as jk's engine
     * writes it ({@code PlannerCompile.javacOptions}).
     */
    static List<String> javacOptions(List<String> base, JavacConfig javac) {
        if (javac.isEmpty()) return List.copyOf(base);
        List<String> out = new ArrayList<>(base);
        javac.plugins().forEach((name, options) -> {
            StringBuilder arg = new StringBuilder(PLUGIN_FLAG).append(name);
            for (String option : options) arg.append(' ').append(option);
            out.add(arg.toString());
        });
        out.addAll(javac.args());
        return List.copyOf(out);
    }

    /**
     * jk's default suite: what no {@code [test.suites.*]} claims, so every tag a declared suite
     * claims is excluded (the slower tiers run only when their suite is asked for).
     */
    static List<String> defaultSuiteExcludes(JkBuild b) {
        Set<String> tags = new TreeSet<>();
        for (DeclaredSuite s : b.build().testSuites().values()) tags.addAll(s.tags());
        return List.copyOf(tags);
    }

    /** A source root or single file (module-relative) as an input glob. */
    static String sourceGlob(String rel) {
        String r = rel.replace('\\', '/');
        while (r.endsWith("/")) r = r.substring(0, r.length() - 1);
        return r.endsWith(".java") ? r : r + "/**/*.java";
    }

    static String mainClass(Members.Member m) {
        var app = m.build().application();
        String main = app == null ? null : app.main();
        return main == null ? "" : main;
    }

    static void addPackages(List<Object> ins, List<Resolutions.Pkg> pkgs, String role) {
        Set<String> seen = new LinkedHashSet<>();
        for (Resolutions.Pkg k : pkgs) {
            if (!seen.add(k.id() + "@" + k.version())) continue;
            ins.add(J.obj("role", role, "package", k.id(), "version", k.version()));
        }
    }

    static Map<String, Object> key(String code, @Nullable String... nameValues) {
        List<Object> material = new ArrayList<>();
        material.add(J.obj("name", "code", "digest", code));
        for (int i = 0; i + 1 < nameValues.length; i += 2) {
            // A value a plan does not have (a selection the request did not make) is left out.
            if (nameValues[i + 1] == null) continue;
            material.add(J.obj("name", nameValues[i], "value", nameValues[i + 1]));
        }
        return J.obj("version", KEY_VERSION, "material", material);
    }

    /**
     * {@code key} saying that its material {@code item} took the values of the caller's variables
     * {@code names} ({@code KeyItem.env}): jkd then records no text of it and shares nothing keyed
     * on it as a plain digest. Unchanged when there are none.
     */
    @SuppressWarnings("unchecked")
    static Map<String, Object> tookEnv(Map<String, Object> key, String item, Collection<String> names) {
        if (names.isEmpty()) return key;
        for (Map<String, Object> m : (List<Map<String, Object>>) key.get("material")) {
            if (item.equals(m.get("name"))) m.put("env", new ArrayList<Object>(new TreeSet<>(names)));
        }
        return key;
    }

    /**
     * The digest of the code that produces this pack's outputs: every jar and directory on the
     * host's classpath (the workers run the same set), by content, so a rebuilt pack re-keys
     * every action it plans.
     */
    static String codeDigest() {
        String d = codeDigest;
        if (d != null) return d;
        StringBuilder sb = new StringBuilder();
        List<Path> entries = new ArrayList<>(Classpaths.ofThisJvm());
        entries.sort(null);
        for (Path path : entries) {
            try {
                if (Files.isRegularFile(path)) {
                    sb.append(path.getFileName())
                            .append(' ')
                            .append(Hashing.sha256Hex(path))
                            .append('\n');
                }
            } catch (IOException ex) {
                throw new UncheckedIOException(ex);
            }
        }
        d = "sha256:" + Hashing.sha256Hex(sb.toString());
        codeDigest = d;
        return d;
    }

    static boolean hasFiles(Path dir, String rel, String suffix) {
        Path root = dir.resolve(rel);
        try {
            if (PathUtil.anyRegularFile(
                    root, MemberFolders.skip(root), f -> f.toString().endsWith(suffix))) return true;
        } catch (IOException e) {
            throw UnreadableDirectory.of(root, e);
        }
        UnreadableDirectory.requireKnown(root);
        return false;
    }

    /**
     * Where a member's Java and its resources are, member-relative: the main and the test roots whose
     * {@code .java} files javac compiles, Java's own first ({@link ModuleLayout#JAVA_DIRS}).
     */
    record Layout(List<String> mainJava, String mainResources, List<String> testJava, String testResources) {
        static Layout of(Members.Member m) {
            boolean simple = m.simpleLayout();
            Path dir = m.dir();
            List<String> tests = TestSuites.javaRoots(dir, simple, TestSuites.DEFAULT).stream()
                    .map(r -> dir.relativize(r).toString().replace('\\', '/'))
                    .toList();
            return simple
                    ? new Layout(ModuleLayout.mainJavaRoots(true), "resources", tests, "test/resources")
                    : new Layout(ModuleLayout.mainJavaRoots(false), "src/main/resources", tests, "src/test/resources");
        }

        /** Whether the tests of {@code m} declare a module of their own. */
        boolean modularTests(Members.Member m) {
            return testJava.stream().anyMatch(r -> TestModules.declared(m.dir().resolve(r)));
        }
    }
}
