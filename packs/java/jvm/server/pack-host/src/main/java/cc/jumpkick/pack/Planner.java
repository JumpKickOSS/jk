// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.compile.JavacDefaults;
import cc.jumpkick.config.FormatStyles;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.config.TestSelection;
import cc.jumpkick.config.WorkspaceClasspath;
import cc.jumpkick.config.WorkspaceModules;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Profile;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.TestJvm;
import cc.jumpkick.orchestrator.SuiteChoice;
import cc.jumpkick.orchestrator.TestClassMatch;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.plugin.manifest.PluginModule;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.run.TaskNames;
import cc.jumpkick.runtime.CoverageTools;
import cc.jumpkick.runtime.InstallPlans;
import cc.jumpkick.runtime.PackagedClasses;
import cc.jumpkick.runtime.PackagingKeys;
import cc.jumpkick.runtime.PlannerTails;
import cc.jumpkick.runtime.SelfHostEngine;
import cc.jumpkick.runtime.TestStampInputs;
import cc.jumpkick.test.ForkSpec;
import cc.jumpkick.test.SuiteEnvReads;
import java.io.IOException;
import java.io.InterruptedIOException;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Base64;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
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
    static final String REPORT_FORMAT = "jk-test-results";
    /** A compile's diagnostics, one JSON object per line: replayed by test/collect on a cache hit. */
    static final String DIAGNOSTICS_FORMAT = "jk-diagnostics";
    /** javac's plugin syntax is one argument: the name and its options, space-separated. */
    static final String PLUGIN_FLAG = "-Xplugin:";
    /** Where jk's fat jar carries its bill of materials. */
    static final String SBOM_ENTRY = "META-INF/sbom/application.cdx.json";

    private final Members members;
    private final Resolutions resolutions;
    private volatile @Nullable String codeDigest;

    Planner(Members members, Resolutions resolutions) {
        this.members = members;
        this.resolutions = resolutions;
    }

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

    /** Whether {@code kind} matches {@code pattern}: the same text, or a glob where {@code *} is any run. */
    static boolean globMatches(String pattern, String kind) {
        if (pattern.indexOf('*') < 0) return pattern.equals(kind);
        List<String> parts = new ArrayList<>();
        for (String part : pattern.split("\\*", -1)) parts.add(Pattern.quote(part));
        return kind.matches(String.join(".*", parts));
    }

    Map<String, Object> plan(Map<String, Object> p, PackHostMain.Events ev) throws Exception {
        Map<String, String> bound = new TreeMap<>();
        Map<String, String> homes = new TreeMap<>();
        for (Map<String, Object> b : J.maps(p, "toolchains")) {
            bound.put(J.str(b, "member", ""), J.str(b, "toolchain", ""));
            homes.put(J.str(b, "member", ""), J.str(b, "home", ""));
        }
        if ("format".equals(J.str(p, "verb", ""))) return format(p);
        if (Quality.LOCK_VERBS.contains(J.str(p, "verb", ""))) return lockVerb(p);
        if (Uninstall.VERB.equals(J.str(p, "verb", ""))) return Uninstall.plan(p, members, codeDigest());
        Want want = Want.of(J.str(p, "verb", "build"), J.map(p, "request"));
        List<Object> actions = new ArrayList<>();
        List<Object> diags = new ArrayList<>();
        // The tests the request selects and the profile it builds under, as jk's engine reads them.
        Picked picked = new Picked(TestPick.of(J.map(p, "request")), diags);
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
        Map<Path, SiblingOutput> outputs = siblingOutputs();
        // jk run starts a member nothing else in the plan depends on: a dependency's own main
        // (the engine under the CLI) is not the program asked for.
        Set<String> dependedOn = new TreeSet<>();
        if (want.program()) {
            for (Map<String, Object> in : J.maps(p, "members")) {
                String id = J.str(in, "member", ".");
                for (Members.Member s : members.closure(id, false)) {
                    if (!s.id().equals(id)) dependedOn.add(s.id());
                }
            }
        }
        List<Quality.Planned> guarded = new ArrayList<>();
        for (Map<String, Object> in : J.maps(p, "members")) {
            String id = J.str(in, "member", ".");
            Path dir = Path.of(J.str(in, "dir", ".")).toAbsolutePath().normalize();
            // jk assemble's one-off --fat or --minified, applied to the member's model (Bundles).
            Members.Member m = Bundles.override(members.require(id, dir), J.str(p, "verb", ""), J.map(p, "request"));
            Resolutions.Resolved r = resolutions.get(id);
            if (r == null) {
                // A host restarted between resolve and plan, or a pack without deps/resolve calls.
                r = resolutions.resolveMember(m, null, "lock", Resolutions.offlineByEnv());
            }
            String toolchain = bound.getOrDefault(id, "");
            String home = homes.getOrDefault(id, "");
            Path own = Path.of(System.getProperty("java.home"));
            String ownToolchain = "toolchain:" + JdkToolchain.KIND + ":" + JdkToolchain.identityOf(own);
            if (toolchain.isEmpty() || home.isEmpty()) {
                home = own.toString();
                toolchain = ownToolchain;
            }
            // What the tests and jk run run on: the member's JDK, unless it is older than the one
            // the pack compiles with. Then [java] version is a language level (compiled with
            // --release), and the suite runs on the compiler's JDK, as under jk's engine.
            Jdk runs = feature(Path.of(home)) >= Runtime.version().feature()
                    ? new Jdk(toolchain, home)
                    : new Jdk(ownToolchain, own.toString());
            ev.emit("label", J.obj("text", "planning " + m.name()));
            // What the module asks for that the pack does not do: a language, generator or battery
            // leaves it unbuilt (never plain Java in silence); a missing artifact or check is said.
            boolean notBuilt = false;
            for (Unsupported.Finding f : Unsupported.findings(m)) {
                if (f.table().equals("native") && "native".equals(J.str(p, "verb", "")))
                    continue; // jk native builds it
                if (f.table().equals("image") && "image".equals(J.str(p, "verb", ""))) continue; // jk image builds it
                boolean skip = f.effect() == Unsupported.Effect.NOT_BUILT;
                notBuilt |= skip;
                // A language's sources the pack does not compile fail the job: a green build or
                // test run would claim code that was never compiled (or tests never run).
                diags.add(J.obj(
                        "severity",
                        skip && Unsupported.isLanguage(f) ? "error" : "warning",
                        "code",
                        "java:unsupported",
                        "message",
                        m.name() + (skip ? ": not built: " : ": built without " + f.table() + ": ") + f.message(),
                        "location",
                        J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString())));
            }
            if (notBuilt) continue;
            String nothing = Bundles.nothingToAssemble(m, J.str(p, "verb", ""));
            if (nothing != null) {
                diags.add(J.obj(
                        "severity",
                        "error",
                        "code",
                        "java:assemble",
                        "message",
                        nothing,
                        "location",
                        J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString())));
                continue;
            }
            Want wantHere = dependedOn.contains(id) ? want.withoutProgram() : want;
            if (wantHere.runTests() && !picked.pick().runsTestsOf(m)) wantHere = wantHere.withoutTestRun();
            Profile profile;
            try {
                profile = picked.pick().profileOf(m);
            } catch (IllegalArgumentException | IllegalStateException e) {
                diags.add(J.obj(
                        "severity",
                        "error",
                        "code",
                        "java:profile",
                        "message",
                        m.name() + ": " + e.getMessage(),
                        "location",
                        J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString())));
                continue;
            }
            List<Object> planned = member(m, r, toolchain, runs, wantHere, outputs, picked, profile, diags);
            actions.addAll(planned);
            if ("guard".equals(J.str(p, "verb", ""))) guarded.add(new Quality.Planned(m, planned));
            // What the member ships beside its jar, and jk install / jk publish (Shipping).
            if (wantHere.jar())
                actions.addAll(
                        shipping(m, r, runs, planned, J.str(p, "verb", "build"), J.map(p, "request"), outputs, diags));
        }
        if ("guard".equals(J.str(p, "verb", "")) && !guarded.isEmpty()) {
            actions.addAll(
                    Quality.guard(guarded, members.all(), workspaceRoot(p), J.map(p, "request"), codeDigest(), diags));
        }
        // A --class selection no member's tests could match is a typo, never a green run (jk's
        // TestClassMatch): judged over the whole request, since most members lack the class.
        if (want.runTests()
                && picked.pick().given
                && !picked.pick().selection.classes().isEmpty()
                && !picked.matched) {
            diags.add(J.obj(
                    "severity",
                    "error",
                    "code",
                    TestClassMatch.NO_TESTS_MATCHED,
                    "message",
                    TestPick.noMatch(picked.pick().selection.classes())));
        }
        // A suite no member of the request has: jk's "unknown test suite".
        if (want.runTests() && picked.pick().given && !picked.missing.isEmpty() && !picked.anySuite) {
            diags.add(J.obj(
                    "severity",
                    "error",
                    "code",
                    "java:test-suite",
                    "message",
                    "unknown test suite " + String.join(", ", picked.missing)
                            + (picked.known.isEmpty() ? "" : "; the members have " + String.join(", ", picked.known))));
        }
        soften(actions);
        actions = skipKinds(actions, J.strs(J.map(p, "request"), "skipKinds"));
        // The parts of request.tests this plan honoured (PlanResult.appliedTests): jkd fails a job
        // whose selection sets a part a pack planning tests did not list.
        List<Object> applied = new ArrayList<>();
        if (picked.pick().given && picked.pick().unsupported.isEmpty()) {
            applied.addAll(List.of("suites", "allSuites", "includeTags", "excludeTags", "containers", "cases"));
        }
        return J.obj(
                "actions",
                actions,
                "diagnostics",
                diags,
                "appliedTests",
                applied.isEmpty() ? null : applied,
                "reads",
                picked.readFiles.isEmpty() && picked.readListings.isEmpty()
                        ? null
                        : J.obj(
                                "files", new ArrayList<Object>(picked.readFiles),
                                "listings", new ArrayList<Object>(picked.readListings)));
    }

    /** One plan request's selection, and what planning its members found of it. */
    static final class Picked {
        private final TestPick pick;
        final List<Object> diags;
        /** Whether a member's test sources may hold a class the --class patterns name. */
        boolean matched;
        /** Whether a member has one of the suites asked for. */
        boolean anySuite;

        final Set<String> missing = new TreeSet<>();
        final Set<String> known = new TreeSet<>();
        /**
         * What the plan's test actions read besides the manifests and trees the descriptor's
         * planCache names (PlanReads): files, absent ones included, and single directories' entries.
         */
        final Set<String> readFiles = new TreeSet<>();

        final Set<String> readListings = new TreeSet<>();

        Picked(TestPick pick, List<Object> diags) {
            this.pick = pick;
            this.diags = diags;
        }

        TestPick pick() {
            return pick;
        }
    }

    /** The step kind of {@code jk format}. */
    static final String KIND_FORMAT = "java:format";

    /**
     * {@code jk format}: one action per jk workspace the request's members are in, formatting
     * every Java source jk's walk finds under its root on the tools host, as jk's engine formats a
     * tree from its root, with the root manifest's {@code [format]} styles. It writes the sources
     * in place, so it is never cached; with the request's {@code check}, it only reports.
     */
    Map<String, Object> format(Map<String, Object> p) {
        boolean check = J.bool(J.map(p, "request"), "check");
        Map<Path, Members.Member> roots = new LinkedHashMap<>();
        for (Map<String, Object> in : J.maps(p, "members")) {
            String id = J.str(in, "member", ".");
            Path dir = Path.of(J.str(in, "dir", ".")).toAbsolutePath().normalize();
            Members.Member m = members.require(id, dir);
            Path root = m.javaWorkspace() ? m.javaRoot() : m.dir();
            Members.Member at = roots.get(root);
            // The action belongs to the member at the root when there is one.
            if (at == null || (!at.dir().equals(root) && m.dir().equals(root))) roots.put(root, m);
        }
        List<Object> actions = new ArrayList<>();
        for (Map.Entry<Path, Members.Member> e : roots.entrySet()) {
            Members.Member m = e.getValue();
            JkBuild.FormatConfig cfg = m.dir().equals(e.getKey()) ? m.build().format() : null;
            FormatStyles.Resolved styles = formatStyles(J.str(J.map(J.map(p, "request"), "format"), "style"), cfg);
            actions.add(J.obj(
                    "id",
                    prefix(m) + KIND_FORMAT,
                    "member",
                    m.id(),
                    "kind",
                    KIND_FORMAT,
                    "label",
                    check ? "format --check" : "format",
                    "stage",
                    "check",
                    "inputs",
                    J.list(),
                    "outputs",
                    J.list(),
                    "key",
                    key(codeDigest(), "check", String.valueOf(check)),
                    "cacheable",
                    false,
                    "state",
                    true,
                    "run",
                    J.obj(
                            "worker",
                            J.obj(
                                    "pool",
                                    PackWorkerMain.POOL_JAVAC,
                                    "spec",
                                    J.obj(
                                            "op", "format",
                                            "root", e.getKey().toString(),
                                            "check", check,
                                            "javaStyle", styles.java(),
                                            "kotlinStyle", styles.kotlin(),
                                            "optimizeImports", styles.optimizeImports(),
                                            "importOrder", styles.importOrder(),
                                            "removeUnusedImports", styles.removeUnusedImports())))));
        }
        return J.obj("actions", actions, "diagnostics", J.list());
    }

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
     * {@code jk audit} and {@code jk deny}: the members' locks, judged by {@link Quality}'s
     * actions (no compile: they read the lock). Audit asks the advisory database, so it is refused
     * offline, as jk's.
     */
    Map<String, Object> lockVerb(Map<String, Object> p) throws Exception {
        String verb = J.str(p, "verb", "");
        Map<String, Object> request = J.map(p, "request");
        if ("audit".equals(verb) && J.bool(request, "offline")) {
            return J.obj(
                    "actions",
                    J.list(),
                    "diagnostics",
                    J.list(J.obj(
                            "severity", "error",
                            "code", "java:audit-offline",
                            "message", "jk audit asks the advisory database (OSV) and cannot run offline")));
        }
        List<Quality.Locked> locked = new ArrayList<>();
        for (Map<String, Object> in : J.maps(p, "members")) {
            String id = J.str(in, "member", ".");
            Path dir = Path.of(J.str(in, "dir", ".")).toAbsolutePath().normalize();
            Members.Member m = members.require(id, dir);
            Resolutions.Resolved r = resolutions.get(id);
            if (r == null) r = resolutions.resolveMember(m, null, "lock", Resolutions.offlineByEnv());
            locked.add(new Quality.Locked(m, r.lock()));
        }
        List<Object> actions = "audit".equals(verb)
                ? Quality.audit(locked, request, codeDigest())
                : Quality.deny(locked, codeDigest());
        return J.obj("actions", actions, "diagnostics", J.list());
    }

    /**
     * jk format's styles, {@code --style} over {@code [format]}: a preset ({@code standard}) is jk's
     * {@code --style}, a Java style name ({@code palantir}, {@code aosp}) its {@code --java-style}, a
     * Kotlin one ({@code kotlinlang}, {@code meta}) its {@code --kotlin-style}; {@code google}, a
     * style of both, is both.
     */
    static FormatStyles.Resolved formatStyles(@Nullable String style, JkBuild.@Nullable FormatConfig cfg) {
        if (style == null || style.isBlank()) return FormatStyles.resolve(null, null, null, null, null, null, cfg);
        String s = style.trim().toLowerCase(Locale.ROOT);
        boolean java = List.of(FormatStyles.PALANTIR, FormatStyles.GOOGLE, FormatStyles.AOSP)
                .contains(s);
        boolean kotlin = List.of(FormatStyles.KOTLINLANG, FormatStyles.GOOGLE, FormatStyles.META)
                .contains(s);
        if (!java && !kotlin) return FormatStyles.resolve(null, null, s, null, null, null, cfg);
        return FormatStyles.resolve(java ? s : null, kotlin ? s : null, null, null, null, null, cfg);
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

    /** {@link Shipping#actions} for a member whose jar {@code planned} holds. */
    private List<Object> shipping(
            Members.Member m,
            Resolutions.Resolved r,
            Jdk jdk,
            List<Object> planned,
            String verb,
            Map<String, Object> request,
            Map<Path, SiblingOutput> outputs,
            List<Object> diags)
            throws IOException {
        String jar = prefix(m) + "java:jar";
        boolean jarHasPom = false;
        String toolchain = jdk.toolchain();
        for (Object o : planned) {
            if (!(o instanceof Map<?, ?> a) || !jar.equals(a.get("id"))) continue;
            if (a.get("toolchain") instanceof String t) toolchain = t;
            if (a.get("outputs") instanceof List<?> outs) {
                for (Object d : outs) {
                    if (d instanceof Map<?, ?> decl && "pom".equals(decl.get("name"))) jarHasPom = true;
                }
            }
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
        List<String> siblings = new ArrayList<>();
        for (String id : m.mainSiblings()) {
            Members.Member s = members.all().get(id);
            if (s != null) siblings.add(s.group() + ":" + s.name() + ":" + s.version());
        }
        Shipping.Context c = new Shipping.Context(
                m,
                r,
                toolchain,
                jdk,
                codeDigest(),
                prefix(m) + "java:compile",
                jar,
                jarHasPom,
                Shipping.readsRuntime(m.build(), verb) || Bundles.readsRuntime(m.build(), verb)
                        ? runtimeDeps(m, r, outputs)
                        : List.of(),
                mainClass(m),
                siblings,
                gates);
        List<Object> out = new ArrayList<>(Shipping.actions(c, verb, request, diags));
        // The minified jar, the war and the OCI image (Bundles).
        try {
            out.addAll(Bundles.actions(
                    c,
                    new Bundles.Seams(
                            members, resolutions.repositories(resolutions.effective(m), JkStores.storeCas()), m.dir()),
                    verb,
                    request,
                    diags));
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

    /**
     * Where jk's engine puts each member's outputs (its {@code BuildLayout}), mapped to the action
     * output that stands for it here: jk's {@code WorkspaceClasspath} answers a member's sibling
     * closure as those paths.
     */
    private Map<Path, SiblingOutput> siblingOutputs() {
        Map<Path, SiblingOutput> out = new HashMap<>();
        for (Members.Member s : members.all().values()) {
            if (!s.javaWorkspace()) continue;
            String pre = prefix(s);
            for (BuildLayout l : layouts(s)) {
                out.put(norm(l.classesDir()), new SiblingOutput(pre + "java:compile", "classes", true));
                out.put(
                        norm(l.testFixturesClassesDir()),
                        new SiblingOutput(pre + "java:compile-fixtures", "classes", true));
                out.put(norm(l.testClassesDir()), new SiblingOutput(pre + "java:compile-test", "test-classes", false));
                out.put(norm(l.mainJar()), new SiblingOutput(pre + "java:jar", "jar", false));
                if (s.build().assembly())
                    out.put(norm(l.assemblyJar()), new SiblingOutput(pre + "java:assemble", "jar", false));
            }
        }
        return out;
    }

    private static List<BuildLayout> layouts(Members.Member s) {
        List<BuildLayout> l = new ArrayList<>();
        l.add(BuildLayout.of(s.dir(), s.build()));
        if (s.javaRoot() != null) l.add(BuildLayout.of(s.javaRoot(), s.dir(), s.build()));
        return l;
    }

    private static Path norm(Path p) {
        return p.toAbsolutePath().normalize();
    }

    /**
     * The sibling outputs a member's compile, test compile or test run reads, in jk's order: jk's
     * own {@code WorkspaceClasspath} closure over {@code scopes}, its classes trees ({@code jars}
     * false) or its jars and test outputs ({@code jars} true), each mapped to the sibling action's
     * output. A member outside a jk workspace takes its sibling edges from member/read.
     */
    private List<SiblingOutput> siblings(
            Members.Member m, Set<Scope> scopes, boolean jars, Map<Path, SiblingOutput> outputs) throws IOException {
        List<SiblingOutput> out = new ArrayList<>();
        if (!m.javaWorkspace()) {
            // jkd's own workspaces: sibling edges from member/read, main edges for the compile,
            // main and test edges for the tests, none on a processor path.
            boolean test = scopes.contains(Scope.TEST);
            if (!test && !scopes.contains(Scope.MAIN)) return out;
            for (Members.Member s : members.closure(m.id(), test)) {
                out.add(
                        jars
                                ? new SiblingOutput(prefix(s) + "java:compile", "classes", false)
                                : new SiblingOutput(prefix(s) + "java:compile", "classes", true));
            }
            return out;
        }
        WorkspaceClasspath.Result r = closure(m, scopes);
        for (Path p : jars ? r.siblingClosureJars() : r.siblingClosureClasses()) {
            SiblingOutput o = outputs.get(norm(p));
            if (o == null) {
                throw new Rpc.Failure(
                        Rpc.REQUEST_FAILED,
                        m.name() + ": the sibling output " + p
                                + " belongs to no member jkd listed; build the workspace, not a part of it");
            }
            // A jar input of the test run stands for the sibling's classes: the same types, and
            // ready before the jar is written.
            if (jars && o.output().equals("jar"))
                o = new SiblingOutput(o.action().replace(":java:jar", ":java:compile"), "classes", false);
            if (!out.contains(o)) out.add(o);
        }
        return out;
    }

    private record ClosureKey(String member, Set<Scope> scopes) {}

    private record Closure(String fingerprint, WorkspaceClasspath.Result result) {}

    /** jk's sibling closures, kept while the workspace's manifests are as they were. */
    private final Map<ClosureKey, Closure> closures = new ConcurrentHashMap<>();

    private WorkspaceClasspath.Result closure(Members.Member m, Set<Scope> scopes) throws IOException {
        Path root = m.javaRoot();
        Path lock = root == null ? null : root.resolve(ManifestNames.LOCK);
        String fp = lock == null
                ? ""
                : JavaWorkspace.fingerprint(lock, members.all().values());
        ClosureKey k = new ClosureKey(m.id(), Set.copyOf(scopes));
        Closure c = closures.get(k);
        if (c != null && !fp.isEmpty() && c.fingerprint().equals(fp)) return c.result();
        WorkspaceClasspath.Result r = WorkspaceClasspath.resolve(m.dir(), m.build(), scopes);
        closures.put(k, new Closure(fp, r));
        return r;
    }

    /** What a jk workspace member's jar action carries besides its classes: jk's POM, the vendored sibling classes. */
    record JarExtras(String pom, List<Path> contributes) {}

    private record JarMemo(String fingerprint, JarExtras extras) {}

    /** {@link JarExtras} per member, kept while the workspace's lock and manifests are as they were. */
    private final Map<String, JarMemo> jarMemos = new ConcurrentHashMap<>();

    private JarExtras jarExtras(Members.Member m) throws IOException {
        Path root = m.javaRoot() == null ? m.dir() : m.javaRoot();
        String fp = JavaWorkspace.fingerprint(
                root.resolve(ManifestNames.LOCK), members.all().values());
        JarMemo memo = jarMemos.get(m.id());
        if (memo != null && memo.fingerprint().equals(fp)) return memo.extras();
        JarExtras extras = new JarExtras(sidecarPom(m), vendoredSiblings(m, root, fp));
        jarMemos.put(m.id(), new JarMemo(fp, extras));
        return extras;
    }

    private record RootMemo(String fingerprint, JkBuild root, Map<Path, JkBuild> members) {}

    private volatile @Nullable RootMemo rootMemo;

    /**
     * The sibling classes jk vendors into a worker module's jar ({@code
     * PackagedClasses.workerCodecClassDirs}) over the members this host has read, so the siblings are
     * not parsed again for every worker; empty for a module that is no worker.
     */
    private List<Path> vendoredSiblings(Members.Member m, Path root, String fp) throws IOException {
        if (!PluginModule.isWorker(m.dir())) return List.of();
        RootMemo r = rootMemo;
        if (r == null || !r.fingerprint().equals(fp)) {
            JkBuild rootBuild = JkBuildParser.parse(ManifestPaths.manifestIn(root));
            Map<Path, JkBuild> byDir = new HashMap<>();
            for (Members.Member s : members.all().values()) {
                if (s.javaWorkspace()) byDir.put(norm(s.dir()), s.build());
            }
            Map<Path, JkBuild> ordered = new LinkedHashMap<>();
            for (Path dir : WorkspaceModules.memberDirs(root, rootBuild)) {
                JkBuild b = byDir.get(norm(dir));
                if (b != null) ordered.put(dir, b);
            }
            r = new RootMemo(fp, rootBuild, ordered);
            rootMemo = r;
        }
        return PackagedClasses.workerCodecClassDirs(m.build(), root, r.root(), r.members());
    }

    /** A JDK: its toolchain id and its home on this machine. */
    record Jdk(String toolchain, String home) {}

    /**
     * How jk's launcher forks {@code b}'s default suite: {@code TestLaunch.forkSpec} for the
     * default selection (assertions, failure snapshots, the idle timeout, a home per JVM for a
     * suite that runs engines, serial tags, excluded classes, the fast tier's walls).
     */
    static ForkSpec forkSpec(JkBuild b) {
        return forkSpec(b, TestSelection.DEFAULT, Set.of(DEFAULT_SUITE));
    }

    /** jk's {@code TestLaunch.forkSpec}: how a launch of {@code suites} under {@code selection} forks. */
    static ForkSpec forkSpec(JkBuild b, TestSelection selection, Set<String> suites) {
        BuildBlock build = b.build();
        return new ForkSpec(
                build.testAssertions(),
                build.testFailureSnapshot(),
                build.testIdleTimeoutMs(),
                SelfHostEngine.needsNestedEngineIsolation(b),
                build.testSerialTags(),
                selection.includeTags(),
                selection.excludeTags(),
                selection.classes(),
                build.testExcludeClasses(),
                SuiteChoice.fastTier(suites, selection, b));
    }

    /** jk's default suite, the one {@code jk test} runs. */
    static final String DEFAULT_SUITE = "test";

    /** A module's {@code [env]} policy for its test JVMs as key material. */
    static String policyToken(SuiteEnvReads.Policy p) {
        return (p.strict() ? "strict" : "open") + " scope=" + String.join(",", p.scope()) + " declared="
                + String.join(",", new TreeSet<>(p.declared()));
    }

    /** The files under {@code dir/rel} ending in {@code suffix}; 0 when there is no such directory. */
    static int countFiles(Path dir, String rel, String suffix) {
        int[] n = {0};
        try {
            Path root = dir.resolve(rel);
            if (!Files.isDirectory(root)) return 0;
            PathUtil.forEachRegularFile(root, (f, a) -> {
                if (f.toString().endsWith(suffix)) n[0]++;
            });
        } catch (IOException e) {
            return n[0];
        }
        return n[0];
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
     * One member's actions. {@code toolchain} is the member's JDK, which names every compile and
     * jar softly; {@code jdk} the one its tests and its program run on, named exactly.
     */
    private List<Object> member(
            Members.Member m,
            Resolutions.Resolved r,
            String toolchain,
            Jdk jdk,
            Want want,
            Map<Path, SiblingOutput> outputs,
            Picked picked,
            @Nullable Profile profile,
            List<Object> diags)
            throws IOException {
        String prefix = prefix(m);
        Layout l = Layout.of(m);
        JkBuild b = m.build();
        JavacConfig javac = b.javac();
        // The active profile's javac arguments after jk's defaults (SetupSteps.effectiveJavacArgs).
        List<String> base = JavacDefaults.effectiveArgs(
                b.build().lint(), b.build().debug(), List.of(), profile == null ? List.of() : profile.javacArgs());
        List<String> mainArgs = javacOptions(base, javac);
        // What the module's carried plugins add to javac ([[contribute.compiler-args]]: Spring
        // Boot's -parameters), as jk's SetupSteps adds them.
        boolean plugged = Plugins.anyActive(b, m.dir());
        if (plugged) {
            mainArgs = new ArrayList<>(mainArgs);
            for (String a : PluginContributions.javacArgs(b, m.dir(), r.lock().classpathModules())) {
                if (!mainArgs.contains(a)) mainArgs.add(a);
            }
        }
        List<String> testArgs = javacOptions(base, javac.forTests());
        int release = m.release();
        int testRelease = javac.testRelease(release);
        String code = codeDigest();

        String compile = prefix + "java:compile";
        String compileFixtures = prefix + "java:compile-fixtures";
        String compileTest = prefix + "java:compile-test";
        String test = prefix + "java:test";
        String jar = prefix + "java:jar";
        List<Object> out = new ArrayList<>();
        // The suite directories beside the default suite's that the selection compiles (jk's
        // TestSuites.compiled); none for the default suite alone.
        List<String> suiteRoots = want.tests() ? picked.pick().extraSuiteRoots(m) : List.of();
        boolean testsHere = want.tests()
                && (hasFiles(m.dir(), l.testRoot, ".java")
                        || anyFiles(m, suiteRoots)
                        || Langs.mix(m, true).any());
        boolean fixtures = want.tests()
                && b.build().fixtures() != null
                && hasFiles(m.dir(), b.build().fixtures(), ".java");
        // A module without main sources still compiles (to an empty tree) when a sibling or its
        // own tests read its classes; it is cheap and keeps every edge uniform.

        List<Object> ins = new ArrayList<>();
        ins.add(J.obj("role", "source", "glob", l.mainSources));
        List<Object> outsideMain = extraSources(ins, m, b.build().extraSrc());
        Resources mainRes = Resources.main(m, l);
        mainRes.addInputs(ins);
        List<Object> siblingClasspath = new ArrayList<>();
        for (SiblingOutput s : siblings(m, WorkspaceClasspath.COMPILE_SCOPES, false, outputs)) {
            classpath(ins, s.action(), s.output(), s.classes());
            siblingClasspath.add(J.obj("role", "classpath", "action", s.action(), "output", s.output()));
        }
        addPackages(ins, r.compileMain(), "classpath");
        addPackages(ins, r.processors(), "processorpath");
        for (SiblingOutput s : siblings(m, Set.of(Scope.PROCESSOR), false, outputs)) {
            ins.add(J.obj("role", "processorpath", "action", s.action(), "output", s.output()));
        }
        // The steps of the jk build plugins the member's tables turn on (Plugins): generated
        // sources the compile reads.
        Plugins.Planned steps;
        Plugins.Packaging packaging = null;
        try {
            if (plugged && want.jar()) {
                packaging = Plugins.packager(
                        m,
                        b,
                        r,
                        jdk.home(),
                        members,
                        resolutions.repositories(resolutions.effective(m), JkStores.storeCas()));
            }
            steps = plugged
                    ? Plugins.plan(
                            m,
                            b,
                            r,
                            toolchain,
                            jdk.home(),
                            code,
                            members,
                            resolutions.repositories(resolutions.effective(m), JkStores.storeCas()),
                            siblingClasspath)
                    : Plugins.Planned.NONE;
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new InterruptedIOException("planning " + m.name() + "'s plugin steps");
        }
        out.addAll(steps.actions());
        ins.addAll(steps.compileInputs());
        for (String error : steps.errors()) {
            diags.add(J.obj(
                    "severity",
                    "error",
                    "code",
                    "java:plugin",
                    "message",
                    m.name() + ": " + error,
                    "location",
                    J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString())));
        }
        for (String problem : steps.problems()) {
            diags.add(J.obj(
                    "severity",
                    "warning",
                    "code",
                    "java:unsupported",
                    "message",
                    m.name() + ": built without " + problem,
                    "location",
                    J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString())));
        }
        // Kotlin, Groovy or Scala sources beside the Java (Langs): a compile ahead of javac, or a
        // joint Scala compile in its place.
        Langs.Tool scalaMain = langs(m, r, false, prefix, code, toolchain, jdk, release, ins, null, out, diags);
        Map<String, Object> compileAction = J.obj(
                "id",
                compile,
                "member",
                m.id(),
                "kind",
                KIND_COMPILE,
                "label",
                "compile",
                "stage",
                "compile",
                "inputs",
                ins,
                "outputs",
                J.list(
                        J.obj(
                                "name",
                                "classes",
                                "path",
                                "classes",
                                "kind",
                                "dir",
                                "interface",
                                J.obj("from", "reported")),
                        J.obj("name", "diagnostics", "path", "compile-diagnostics.jsonl", "kind", "file"),
                        GraphFacts.output("compile-graph.jsonl")),
                "toolchain",
                toolchain,
                "key",
                key(
                        code,
                        "release",
                        Integer.toString(release),
                        "args",
                        MiniJson.write(mainArgs),
                        "resources",
                        mainRes.keyText()),
                "run",
                J.obj(
                        "worker",
                        J.obj(
                                "pool",
                                PackWorkerMain.POOL_JAVAC,
                                "spec",
                                mainRes.into(J.obj(
                                        "op",
                                        "compile",
                                        "release",
                                        release,
                                        "args",
                                        new ArrayList<Object>(mainArgs),
                                        "discoverProcessors",
                                        !r.declaredProcessors(),
                                        "extraSources",
                                        outsideMain.isEmpty() ? null : outsideMain)))),
                "reports",
                J.list(J.obj("output", "diagnostics", "format", DIAGNOSTICS_FORMAT), GraphFacts.REPORT),
                "state",
                true);
        if (scalaMain != null) Langs.scalaCompile(compileAction, m, false, scalaMain);
        out.add(compileAction);

        if (want.jar()) {
            // Beside a jk workspace member's jar, the POM jk's packaging writes there
            // (PackageSteps.writeSidecarPom): a sibling that launches this jar as a worker reads
            // its runtime classpath from it (PomRuntimeClasspath).
            // And what jk lays into the jar over the member's classes
            // (PackagingKeys.packagedContributions): a worker module vendors the classes of the
            // workspace siblings it runs on (plugin-sdk, host), which its POM leaves out.
            JarExtras extras = m.javaWorkspace() ? jarExtras(m) : null;
            String pom = extras == null ? null : extras.pom();
            List<Object> jarIns = new ArrayList<>();
            jarIns.add(J.obj("role", "classes", "action", compile, "output", "classes"));
            if (extras != null) {
                for (Path c : extras.contributes()) {
                    SiblingOutput o = outputs.get(norm(c));
                    if (o != null && o.classes())
                        jarIns.add(J.obj("role", "contributes", "action", o.action(), "output", o.output()));
                }
            }
            List<Object> jarOuts = new ArrayList<>();
            jarOuts.add(J.obj("name", "jar", "path", m.name() + "-" + m.version() + ".jar", "kind", "file"));
            if (pom != null)
                jarOuts.add(J.obj("name", "pom", "path", m.name() + "-" + m.version() + ".pom", "kind", "file"));
            if (packaging != null) {
                // A plugin packages the main artifact (Spring Boot's boot jar): jk's packager runs
                // in place of the plain jar, over the classes and the runtime entries.
                jarIns.addAll(packaging.inputs());
                Map<String, Object> jarAction = J.obj(
                        "id",
                        jar,
                        "member",
                        m.id(),
                        "kind",
                        KIND_JAR,
                        "label",
                        packaging.plugin() + " jar",
                        "stage",
                        "package",
                        "inputs",
                        jarIns,
                        "outputs",
                        jarOuts,
                        "toolchain",
                        toolchain,
                        "key",
                        key(code, "packager", packaging.key(), "pom", pom == null ? "" : Hashing.sha256Hex(pom)),
                        "cost",
                        J.obj("childBytes", Plugins.STEP_CHILD_BYTES),
                        "run",
                        packaging.withPom(pom).run());
                if (want.program() && packaging.program() && !mainClass(m).isEmpty()) {
                    // The artifact is the whole program: jk run starts it with java -jar.
                    jarAction.put("program", J.obj("name", ".", "output", "jar", "argv", launchArgv(b)));
                }
                out.add(jarAction);
            } else
                out.add(J.obj(
                        "id",
                        jar,
                        "member",
                        m.id(),
                        "kind",
                        KIND_JAR,
                        "label",
                        "jar",
                        "stage",
                        "package",
                        "inputs",
                        jarIns,
                        "outputs",
                        jarOuts,
                        "toolchain",
                        toolchain,
                        "key",
                        key(code, "main", mainClass(m), "pom", pom == null ? "" : Hashing.sha256Hex(pom)),
                        "run",
                        J.obj(
                                "worker",
                                J.obj(
                                        "pool",
                                        PackWorkerMain.POOL_JAVAC,
                                        "spec",
                                        J.obj(
                                                "op",
                                                "jar",
                                                "mainClass",
                                                mainClass(m).isEmpty() ? null : mainClass(m),
                                                "pom",
                                                pom)))));
        }

        JkBuild.Application app = b.application();
        if (want.program() && !mainClass(m).isEmpty() && !(packaging != null && packaging.program())) {
            // jk run: the thin jar with every runtime jar laid out beside it, its manifest naming
            // them and the main class, started on the member's JDK.
            List<Object> ins2 = new ArrayList<>();
            ins2.add(J.obj("role", "jar", "action", jar, "output", "jar"));
            ins2.addAll(runtimeDeps(m, r, outputs));
            out.add(J.obj(
                    "id",
                    prefix + "java:launch",
                    "member",
                    m.id(),
                    "kind",
                    KIND_JAR,
                    "label",
                    "launch",
                    "stage",
                    "package",
                    "inputs",
                    ins2,
                    "outputs",
                    J.list(
                            J.obj("name", "jar", "path", "launch/" + m.name() + ".jar", "kind", "file"),
                            J.obj("name", "lib", "path", "launch/lib", "kind", "dir")),
                    "toolchain",
                    jdk.toolchain(),
                    "key",
                    key(code, "main", mainClass(m), "dir", "lib"),
                    "run",
                    J.obj(
                            "worker",
                            J.obj(
                                    "pool",
                                    PackWorkerMain.POOL_JAVAC,
                                    "spec",
                                    J.obj("op", "lib-dir", "mainClass", mainClass(m), "dir", "lib"))),
                    "program",
                    J.obj("name", ".", "output", "jar", "argv", launchArgv(b))));
        }
        if (want.jar() && app != null && (app.assembly() || app.libDir() != null)) {
            List<Object> deps = runtimeDeps(m, r, outputs);
            String main = mainClass(m);
            if (app.assembly()) {
                Map<String, String> attrs = new TreeMap<>(PackagingKeys.assemblyAttributes(m.dir(), b));
                Map<String, String> relocate = PackagingKeys.relocate(b);
                // jk's CycloneDX bill of materials of the bundled jars, read off the lock.
                Path lockFile = m.javaRoot() == null ? null : JavaWorkspace.lockFile(m.javaRoot());
                byte[] sbom = lockFile == null ? null : PackagingKeys.assemblySbom(b, m.dir(), lockFile);
                Map<String, Object> extra = new LinkedHashMap<>();
                if (sbom != null) {
                    attrs.put("Sbom-Format", "CycloneDX");
                    attrs.put("Sbom-Location", SBOM_ENTRY);
                    extra.put(SBOM_ENTRY, Base64.getEncoder().encodeToString(sbom));
                }
                List<Object> ins2 = new ArrayList<>();
                ins2.add(J.obj("role", "classes", "action", compile, "output", "classes"));
                ins2.addAll(deps);
                out.add(J.obj(
                        "id",
                        prefix + "java:assemble",
                        "member",
                        m.id(),
                        "kind",
                        KIND_JAR,
                        "label",
                        "assemble",
                        "stage",
                        "package",
                        "inputs",
                        ins2,
                        "outputs",
                        J.list(J.obj("name", "jar", "path", m.name() + "-" + m.version() + "-all.jar", "kind", "file")),
                        "toolchain",
                        toolchain,
                        "key",
                        key(
                                code,
                                "main",
                                main,
                                "attributes",
                                MiniJson.write(new LinkedHashMap<String, Object>(attrs)),
                                "relocate",
                                MiniJson.write(new LinkedHashMap<String, Object>(relocate)),
                                "entries",
                                sbom == null ? "" : Hashing.sha256Hex(new String(sbom, StandardCharsets.UTF_8))),
                        "run",
                        J.obj(
                                "worker",
                                J.obj(
                                        "pool",
                                        PackWorkerMain.POOL_JAVAC,
                                        "spec",
                                        J.obj(
                                                "op",
                                                "assemble",
                                                "mainClass",
                                                main.isEmpty() ? null : main,
                                                "attributes",
                                                new LinkedHashMap<String, Object>(attrs),
                                                "relocate",
                                                new LinkedHashMap<String, Object>(relocate),
                                                "entries",
                                                extra)))));
            }
            if (app.libDir() != null) {
                String dirName = app.libDir().dir();
                List<Object> ins2 = new ArrayList<>();
                ins2.add(J.obj("role", "jar", "action", jar, "output", "jar"));
                ins2.addAll(Shipping.libDirDeps(deps, app.libDir()));
                out.add(J.obj(
                        "id",
                        prefix + "java:lib-dir",
                        "member",
                        m.id(),
                        "kind",
                        KIND_JAR,
                        "label",
                        "lib-dir",
                        "stage",
                        "package",
                        "inputs",
                        ins2,
                        "outputs",
                        J.list(
                                J.obj("name", "jar", "path", m.name() + ".jar", "kind", "file"),
                                J.obj("name", "lib", "path", dirName, "kind", "dir")),
                        "toolchain",
                        toolchain,
                        "key",
                        key(
                                code,
                                "main",
                                main,
                                "dir",
                                dirName,
                                "exclude",
                                String.join(",", app.libDir().exclude())),
                        "run",
                        J.obj(
                                "worker",
                                J.obj(
                                        "pool",
                                        PackWorkerMain.POOL_JAVAC,
                                        "spec",
                                        J.obj("op", "lib-dir", "mainClass", main, "dir", dirName)))));
            }
        }

        if (!want.tests()) return out;
        List<SiblingOutput> testSiblings = siblings(m, WorkspaceClasspath.TEST_SCOPES, false, outputs);

        if (fixtures) {
            // compile-test-fixtures: main classes and the test compile classpath; the main [javac]
            // plugins (fixtures are production code for the suites that take them).
            ins = new ArrayList<>();
            ins.add(J.obj("role", "source", "glob", sourceGlob(b.build().fixtures())));
            classpath(ins, compile, "classes", true);
            for (SiblingOutput s : testSiblings) classpath(ins, s.action(), s.output(), s.classes());
            addPackages(ins, r.compileTest(), "classpath");
            addPackages(ins, r.processors(), "processorpath");
            out.add(J.obj(
                    "id",
                    compileFixtures,
                    "member",
                    m.id(),
                    "kind",
                    KIND_COMPILE,
                    "label",
                    "compile-fixtures",
                    "stage",
                    "compile",
                    "inputs",
                    ins,
                    "outputs",
                    J.list(
                            J.obj(
                                    "name",
                                    "classes",
                                    "path",
                                    "test-fixtures",
                                    "kind",
                                    "dir",
                                    "interface",
                                    J.obj("from", "reported")),
                            J.obj("name", "diagnostics", "path", "compile-fixtures-diagnostics.jsonl", "kind", "file"),
                            GraphFacts.output("compile-fixtures-graph.jsonl")),
                    "toolchain",
                    toolchain,
                    "key",
                    key(code, "release", Integer.toString(release), "args", MiniJson.write(mainArgs)),
                    "run",
                    J.obj(
                            "worker",
                            J.obj(
                                    "pool",
                                    PackWorkerMain.POOL_JAVAC,
                                    "spec",
                                    J.obj(
                                            "op",
                                            "compile",
                                            "release",
                                            release,
                                            "args",
                                            new ArrayList<Object>(mainArgs),
                                            "discoverProcessors",
                                            !r.declaredProcessors()))),
                    "reports",
                    J.list(J.obj("output", "diagnostics", "format", DIAGNOSTICS_FORMAT), GraphFacts.REPORT),
                    "state",
                    true));
        }

        if (!testsHere) return out;

        ins = new ArrayList<>();
        ins.add(J.obj("role", "source", "glob", l.testSources));
        for (String root : suiteRoots) ins.add(J.obj("role", "source", "glob", sourceGlob(root)));
        List<Object> outsideTest = extraSources(ins, m, b.build().testExtraSrc());
        Resources testRes = Resources.test(m, l);
        testRes.addInputs(ins);
        classpath(ins, compile, "classes", true);
        for (SiblingOutput s : testSiblings) classpath(ins, s.action(), s.output(), s.classes());
        if (fixtures) classpath(ins, compileFixtures, "classes", true);
        addPackages(ins, r.compileTest(), "classpath");
        addPackages(ins, r.testProcessors(), "processorpath");
        List<String> testCompileArgs = testArgs;
        Langs.Tool scalaTest = langs(m, r, true, prefix, code, toolchain, jdk, testRelease, ins, compile, out, diags);
        Map<String, Object> compileTestAction = J.obj(
                "id",
                compileTest,
                "member",
                m.id(),
                "kind",
                KIND_COMPILE,
                "label",
                TaskNames.COMPILE_TEST,
                "stage",
                "compile",
                "inputs",
                ins,
                "outputs",
                J.list(
                        J.obj("name", "test-classes", "path", "test-classes", "kind", "dir"),
                        J.obj("name", "diagnostics", "path", "compile-test-diagnostics.jsonl", "kind", "file"),
                        GraphFacts.output("compile-test-graph.jsonl")),
                "toolchain",
                toolchain,
                "key",
                key(
                        code,
                        "release",
                        Integer.toString(testRelease),
                        "args",
                        MiniJson.write(testCompileArgs),
                        "resources",
                        testRes.keyText()),
                "run",
                J.obj(
                        "worker",
                        J.obj(
                                "pool",
                                PackWorkerMain.POOL_JAVAC,
                                "spec",
                                testRes.into(J.obj(
                                        "op",
                                        "compile",
                                        "release",
                                        testRelease,
                                        "args",
                                        new ArrayList<Object>(testCompileArgs),
                                        "discoverProcessors",
                                        !r.declaredProcessors(),
                                        "extraSources",
                                        outsideTest.isEmpty() ? null : outsideTest)))),
                "reports",
                J.list(J.obj("output", "diagnostics", "format", DIAGNOSTICS_FORMAT), GraphFacts.REPORT),
                "state",
                true);
        if (scalaTest != null) Langs.scalaCompile(compileTestAction, m, true, scalaTest);
        out.add(compileTestAction);

        if (!want.runTests()) return out;
        // The launches of the member's tests under the request's selection (TestPick): its default
        // suite alone when the request selects nothing; none when it has none of the suites asked
        // for, or its test sources declare no class the --class patterns name.
        TestPick pick = picked.pick();
        List<TestPick.Launch> launches = pick.launches(m);
        if (pick.given) {
            TestSelection sel = pick.forMember(m);
            TestSelection.Resolved resolved = pick.suitesOf(m, sel);
            picked.missing.addAll(resolved.missing());
            picked.known.addAll(resolved.discovered());
            if (!resolved.suites().isEmpty()) picked.anySuite = true;
            List<String> roots = new ArrayList<>(List.of(l.testRoot));
            roots.addAll(suiteRoots);
            if (!pick.mayMatch(m, sel, roots)) launches = List.of();
            else if (!sel.classes().isEmpty()) picked.matched = true;
        }
        if (launches.isEmpty()) return out;
        ins = new ArrayList<>();
        ins.add(J.obj("role", "test-classes", "action", compileTest, "output", "test-classes"));
        ins.add(J.obj("role", "classpath", "action", compile, "output", "classes"));
        if (fixtures) ins.add(J.obj("role", "classpath", "action", compileFixtures, "output", "classes"));
        for (SiblingOutput s : siblings(m, WorkspaceClasspath.TEST_SCOPES, true, outputs)) {
            ins.add(J.obj("role", "classpath", "action", s.action(), "output", s.output()));
        }
        addPackages(ins, r.testRuntime(), "classpath");
        // The worker jars jk's launcher names to the suite (-Djk.<worker>.plugin.jar): a sibling's
        // jar as an input, else (a worker no member builds) the jar jk's store holds, by digest.
        Map<String, Object> workerJars = new LinkedHashMap<>();
        if (m.javaWorkspace()) {
            for (Map.Entry<String, String> w :
                    TestStampInputs.testStampWorkerJars(m.dir(), b).entrySet()) {
                SiblingOutput o = outputs.get(norm(Path.of(w.getValue())));
                if (o != null) {
                    ins.add(J.obj(
                            "role", "worker-jar", "name", w.getKey(), "action", o.action(), "output", o.output()));
                    // and the POM beside it, which the suite's worker launch reads
                    if (o.action().endsWith(":" + KIND_JAR) && o.output().equals("jar"))
                        ins.add(J.obj("role", "worker-pom", "name", w.getKey(), "action", o.action(), "output", "pom"));
                    workerJars.put(w.getKey(), "");
                } else {
                    picked.readFiles.add(norm(Path.of(w.getValue())).toString());
                }
                if (o == null && Files.isRegularFile(Path.of(w.getValue()))) {
                    ins.add(J.obj(
                            "role",
                            "worker-jar",
                            "name",
                            w.getKey(),
                            "digest",
                            "sha256:" + Hashing.sha256Hex(Path.of(w.getValue()))));
                    workerJars.put(w.getKey(), w.getValue());
                }
            }
        }
        List<Object> common = ins;
        List<String> testIds = new ArrayList<>();
        CoverageTools.@Nullable Jacoco jacoco = null;
        for (TestPick.Launch launch : launches) {
            ins = new ArrayList<>(common);
            String testId = test + launch.suffix();
            String resultsDir = "test-results" + launch.suffix();
            // What the tests read besides their classes: the caller's variables by name (keyed by
            // jkd, value or unset), the files a run was found to read, the environment jk fixes. A
            // launch of a selection records its reads apart from the default suite's, as jk does.
            TestInputs.Plan reads = TestInputs.of(m, launch.recorded());
            reads.addReads(picked.readFiles, picked.readListings);
            for (String name : reads.callerNames()) ins.add(J.obj("role", "env", "env", name));
            // How jk's launcher forks the launch (TestLaunch.forkSpec: -ea, the fast tier's walls, a
            // home per JVM for a suite that runs engines), and over how many JVMs.
            ForkSpec fork = launch.fork();
            List<String> jvmArgs = new ArrayList<>(fork.leading());
            // [test] jvm-args and system properties, the profile's jvm-args, the suite's own flags.
            List<String> moduleJvm = new ArrayList<>(testJvmArgs(b));
            if (profile != null) moduleJvm.addAll(profile.jvmArgs());
            moduleJvm.addAll(launch.settings().forkArgs());
            jvmArgs.addAll(moduleJvm);
            Path wallsFile = TestJvms.wallsFile(reads.readsFile());
            // The split the last run recorded (a count), not its walls: those move with every run.
            int split = TestJvms.readSplit(TestJvms.splitFile(reads.readsFile()));
            TestJvms.Plan jvms = TestJvms.planSplit(
                    jvmArgs,
                    split,
                    split == 0 ? countFiles(m.dir(), l.testRoot, ".java") : 0,
                    Runtime.getRuntime().availableProcessors());
            Map<String, Object> fixedEnv = new LinkedHashMap<>(reads.fixedEnv());
            // A suite's env over the module's, the profile's over both (jk's TestLaunch and Profile).
            fixedEnv.putAll(launch.settings().env());
            if (profile != null) fixedEnv.putAll(profile.env());
            fork.env().forEach(fixedEnv::putIfAbsent);
            SuiteEnvReads.Policy policy = SuiteEnvReads.Policy.of(b);
            out.add(J.obj(
                    "id",
                    testId,
                    "member",
                    m.id(),
                    "kind",
                    KIND_TEST,
                    "label",
                    "test",
                    "stage",
                    "test",
                    "inputs",
                    ins,
                    "outputs",
                    J.list(J.obj("name", "test-results", "path", resultsDir, "kind", "dir")),
                    // The JDK the tests run on, exactly: an update re-runs them.
                    "toolchain",
                    jdk.toolchain(),
                    "toolchainExact",
                    true,
                    "cacheable",
                    reads.uncacheable() == null ? null : false,
                    // Run slots per test JVM (TestJvms.SLOTS_PER_JVM), and the memory they and the
                    // worker driving them are leased: jkd admits the suite against the host's budget.
                    "cost",
                    J.obj("threads", jvms.slots(), "childBytes", jvms.childBytes()),
                    // The test JVMs start with the job's environment (the caller's), as far as the
                    // module's [env] policy lets them see it; what they read of it is keyed.
                    "jobEnv",
                    true,
                    "key",
                    key(
                            code,
                            "excludeTags",
                            String.join(",", defaultSuiteExcludes(b)),
                            // A selection's runner arguments and suites; absent for the default suite,
                            // whose key is what it was before selections were read.
                            "selection",
                            pick.given
                                    ? String.join(",", launch.suites()) + " " + String.join(" ", launch.runnerArgs())
                                    : null,
                            "jvm",
                            MiniJson.write(new ArrayList<Object>(moduleJvm)),
                            "fork",
                            fork.token(),
                            "envPolicy",
                            policyToken(policy),
                            "env",
                            TestInputs.envToken(fixedEnv),
                            "reads",
                            reads.readsKey(),
                            "network",
                            Boolean.toString(reads.networkAllowed())),
                    "run",
                    J.obj(
                            "worker",
                            J.obj(
                                    "pool",
                                    PackWorkerMain.POOL_JUNIT,
                                    "spec",
                                    J.obj(
                                            "op",
                                            "test",
                                            "runnerArgs",
                                            new ArrayList<Object>(launch.runnerArgs()),
                                            "failWhenEmpty",
                                            pick.given && TestClassMatch.namesClasses(pick.forMember(m))
                                                    ? TestPick.noMatch(
                                                            pick.forMember(m).classes())
                                                    : null,
                                            "jvmArgs",
                                            new ArrayList<Object>(jvmArgs),
                                            "trailingJvmArgs",
                                            new ArrayList<Object>(fork.trailing()),
                                            "jvms",
                                            jvms.jvms(),
                                            "heapBytes",
                                            jvms.heapBytes() > 0 ? jvms.heapBytes() : null,
                                            "workerHomes",
                                            fork.workerHomes(),
                                            "wallsFile",
                                            wallsFile.toString(),
                                            "envPolicy",
                                            J.obj(
                                                    "strict",
                                                    policy.strict(),
                                                    "scope",
                                                    new ArrayList<Object>(policy.scope()),
                                                    "declared",
                                                    new ArrayList<Object>(policy.declared())),
                                            "env",
                                            fixedEnv,
                                            "callerEnv",
                                            new ArrayList<Object>(reads.callerNames()),
                                            "javaHome",
                                            jdk.home(),
                                            "workspace",
                                            (m.javaRoot() == null ? m.dir() : m.javaRoot()).toString(),
                                            "reads",
                                            reads.readsToken(),
                                            "readsFile",
                                            reads.readsFile().toString(),
                                            "readsWorkspace",
                                            reads.readsWorkspace().toString(),
                                            "networkAllowed",
                                            reads.networkAllowed(),
                                            "workerJars",
                                            workerJars.isEmpty() ? null : workerJars))),
                    "reports",
                    J.list(J.obj("output", "test-results", "format", REPORT_FORMAT)),
                    "tests",
                    J.obj("results", "native")));
            if (pick.coverage || pick.debug != null) {
                if (pick.coverage && jacoco == null) jacoco = Coverage.jacoco(resolutions, m);
                underAgents(out.getLast(), m, pick, jacoco);
                testIds.add(testId);
            }
        }
        if (pick.coverage && jacoco != null && !testIds.isEmpty()) {
            out.add(Coverage.reportAction(
                    m,
                    jacoco,
                    compile,
                    testIds,
                    PlannerTails.sourceJarRoots(b, m.dir(), m.simpleLayout()),
                    jdk.home(),
                    code));
        }
        return out;
    }

    /**
     * A test action under jk test -T or -U ({@link Coverage}): the agents in its spec and its key,
     * and it runs rather than replays, as under jk's engine; a debugged one is a single JVM.
     */
    @SuppressWarnings("unchecked")
    private static void underAgents(
            Object action, Members.Member m, TestPick pick, CoverageTools.@Nullable Jacoco jacoco) {
        Map<String, Object> a = (Map<String, Object>) action;
        Map<String, Object> spec = J.map(J.map(J.map(a, "run"), "worker"), "spec");
        if (pick.coverage && jacoco != null) spec.put("coverage", Coverage.testSpec(m, jacoco));
        if (pick.debug != null) {
            spec.put("debug", pick.debug);
            spec.put("jvms", 1);
        }
        a.put("cacheable", false);
        List<Object> material = (List<Object>) J.map(a, "key").get("material");
        material.add(J.obj(
                "name",
                "agents",
                "value",
                (pick.coverage && jacoco != null ? "jacoco " + jacoco.version() : "")
                        + (pick.debug != null ? " debug " + pick.debug : "")));
    }

    /**
     * The POM jk's engine writes beside a member's jar ({@code InstallPlans.renderedPomBytes}: the
     * model, the sibling coordinates, the lock's pins and runtime closure).
     */
    static String sidecarPom(Members.Member m) {
        Path root = m.javaRoot() == null ? m.dir() : m.javaRoot();
        BuildLayout layout = BuildLayout.of(root, m.dir(), m.build());
        return new String(InstallPlans.renderedPomBytes(m.build(), layout), StandardCharsets.UTF_8);
    }

    /**
     * The runtime classpath jk packages, as dependency inputs: the lock's runtime rows, then the
     * siblings' jars (jk's {@code WorkspaceClasspath} closure in a jk workspace, else the
     * member's main sibling edges).
     */
    private List<Object> runtimeDeps(Members.Member m, Resolutions.Resolved r, Map<Path, SiblingOutput> outputs)
            throws IOException {
        List<Object> deps = new ArrayList<>();
        addPackages(deps, r.runtime(), "dependency");
        if (!m.javaWorkspace()) {
            for (Members.Member s : members.closure(m.id(), false)) {
                deps.add(J.obj("role", "dependency", "action", prefix(s) + "java:jar", "output", "jar"));
            }
            return deps;
        }
        for (Path p : closure(m, WorkspaceClasspath.RUNTIME_SCOPES).siblingClosureJars()) {
            SiblingOutput o = outputs.get(norm(p));
            if (o == null)
                throw new Rpc.Failure(
                        Rpc.REQUEST_FAILED, m.name() + ": the sibling jar " + p + " belongs to no member jkd listed");
            deps.add(J.obj("role", "dependency", "action", o.action(), "output", o.output()));
        }
        return deps;
    }

    /**
     * The javac argv of a compile: {@code base} (debug info, lint), then one {@code -Xplugin:}
     * element per {@code [javac.plugins]} entry, then {@code [javac] args} verbatim, as jk's engine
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

    /** {@code [test] jvm-args}, then {@code [test] system-properties} as {@code -D} flags. */
    static List<String> testJvmArgs(JkBuild b) {
        TestJvm jvm = b.build().testJvm();
        List<String> out = new ArrayList<>(jvm.jvmArgs());
        jvm.systemProperties().forEach((k, v) -> out.add("-D" + k + "=" + v));
        return out;
    }

    /**
     * {@code [build] extra-src} or {@code [test] extra-src} entries as source inputs: a glob for
     * one under the member; for one outside it (jkd takes inputs under the member only), each Java
     * file by digest, its path returned for the spec, which the worker compiles with the rest.
     */
    private static List<Object> extraSources(List<Object> ins, Members.Member m, List<String> extras)
            throws IOException {
        List<Object> outside = new ArrayList<>();
        Path dir = norm(m.dir());
        for (String extra : extras) {
            Path p = norm(dir.resolve(extra));
            if (p.startsWith(dir)) {
                ins.add(J.obj("role", "source", "glob", sourceGlob(extra)));
                continue;
            }
            List<Path> files = new ArrayList<>();
            if (Files.isRegularFile(p)) {
                files.add(p);
            } else if (Files.isDirectory(p)) {
                PathUtil.forEachRegularFile(p, (f, a) -> {
                    if (f.toString().endsWith(".java")) files.add(f);
                });
            }
            files.sort(null);
            for (Path f : files) {
                ins.add(J.obj(
                        "role",
                        "source",
                        "name",
                        "outside:" + dir.relativize(f).toString().replace('\\', '/'),
                        "digest",
                        "sha256:" + Hashing.sha256Hex(f)));
                outside.add(f.toString());
            }
        }
        return outside;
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
     * The digest of the code that produces this pack's outputs: every jar and directory on the
     * host's classpath (the workers run the same set), by content, so a rebuilt pack re-keys
     * every action it plans.
     */
    String codeDigest() {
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

    private static boolean anyFiles(Members.Member m, List<String> roots) {
        for (String root : roots) {
            if (hasFiles(m.dir(), root, ".java")) return true;
        }
        return false;
    }

    /**
     * The Kotlin or Groovy compile ahead of a javac compile, added to {@code out} with its classes
     * as an input of the javac compile ({@code javacInputs}); the Scala compiler when the javac
     * compile is to be a joint Scala compile; null otherwise. A language the pack cannot compile
     * here (its compiler does not resolve, Kotlin compiler plugins) is an error in {@code diags}.
     */
    private Langs.@Nullable Tool langs(
            Members.Member m,
            Resolutions.Resolved r,
            boolean test,
            String prefix,
            String code,
            String toolchain,
            Jdk jdk,
            int release,
            List<Object> javacInputs,
            @Nullable String friend,
            List<Object> out,
            List<Object> diags)
            throws IOException {
        // Offline by the pack's setting (JK_PACK_JAVA_OFFLINE), a closure whose POMs name soft
        // versions with no version listing in the stores asked for one the gate refused (KSP's,
        // Scala's): planned again under an offline session, it resolves as jk resolves offline,
        // from the versions the stores hold. Online first: the cached listings serve the rest.
        List<Object> outHere = new ArrayList<>();
        List<Object> diagsHere = new ArrayList<>();
        List<Object> inputsBefore = new ArrayList<>(javacInputs);
        Langs.Tool tool =
                langsHere(m, r, test, prefix, code, toolchain, jdk, release, javacInputs, friend, outHere, diagsHere);
        if (Resolutions.offlineByEnv()
                && !SessionContext.current().config().offlineOr(false)
                && diagsHere.stream().anyMatch(d -> String.valueOf(d).contains("offline: refusing outbound request"))) {
            javacInputs.clear();
            javacInputs.addAll(inputsBefore);
            Session s = SessionContext.current();
            try {
                return SessionContext.where(
                        s.withConfig(s.config().withOffline(true)),
                        () -> langsHere(
                                m, r, test, prefix, code, toolchain, jdk, release, javacInputs, friend, out, diags));
            } catch (IOException | RuntimeException e) {
                throw e;
            } catch (Exception e) {
                throw new IOException(e);
            }
        }
        out.addAll(outHere);
        diags.addAll(diagsHere);
        return tool;
    }

    private Langs.@Nullable Tool langsHere(
            Members.Member m,
            Resolutions.Resolved r,
            boolean test,
            String prefix,
            String code,
            String toolchain,
            Jdk jdk,
            int release,
            List<Object> javacInputs,
            @Nullable String friend,
            List<Object> out,
            List<Object> diags)
            throws IOException {
        Langs.Mix mix = Langs.mix(m, test);
        if (!mix.any()) return null;
        String what = mix.kotlin() ? "Kotlin" : mix.groovy() ? "Groovy" : "Scala";
        try {
            if (mix.kotlin() && mix.groovy()) {
                throw new IllegalStateException(
                        "Kotlin and Groovy sources in one compile are not built by the Java pack");
            }
            RepoGroup repos = resolutions.repositories(resolutions.effective(m), JkStores.storeCas());
            String lang = mix.kotlin() ? "kotlin" : "groovy";
            // KSP ahead of the Kotlin compile when the member declares processors (Langs.ksp).
            Map<String, Object> kspRound = mix.kotlin() && !r.processors().isEmpty()
                    ? Langs.ksp(
                            m,
                            r,
                            repos,
                            test,
                            prefix + "java:ksp" + (test ? "-test" : ""),
                            code,
                            toolchain,
                            jdk,
                            release,
                            javacInputs)
                    : null;
            Map<String, Object> ahead = Langs.ahead(
                    m,
                    r,
                    repos,
                    mix,
                    test,
                    prefix + "java:compile-" + (test ? "test-" : "") + lang,
                    code,
                    toolchain,
                    jdk,
                    release,
                    javacInputs,
                    friend);
            if (kspRound != null && ahead != null) {
                out.add(kspRound);
                Object kid = kspRound.get("id");
                @SuppressWarnings("unchecked")
                List<Object> aheadInputs = (List<Object>) ahead.get("inputs");
                aheadInputs.add(J.obj("role", Langs.ROLE_KSP_KOTLIN, "action", kid, "output", "kotlin"));
                aheadInputs.add(J.obj("role", Langs.ROLE_KSP_JAVA, "action", kid, "output", "java"));
                aheadInputs.add(J.obj("role", "classpath", "action", kid, "output", "classes"));
                javacInputs.add(J.obj("role", Plugins.ROLE_GENERATED_SOURCES, "action", kid, "output", "java"));
                javacInputs.add(J.obj("role", Plugins.ROLE_GENERATED_RESOURCES, "action", kid, "output", "resources"));
                javacInputs.add(J.obj("role", Langs.ROLE_CLASSES, "action", kid, "output", "classes"));
            }
            if (ahead != null) {
                out.add(ahead);
                javacInputs.add(J.obj("role", Langs.ROLE_CLASSES, "action", ahead.get("id"), "output", "classes"));
                // Their sources, read (not compiled) for the graph facts the javac compile reports (LangFacts).
                javacInputs.addAll(Langs.globs(m, test, LangFacts.ROLE_SOURCE, mix.kotlin() ? ".kt" : ".groovy"));
            }
            if (mix.scala()) {
                what = "Scala";
                return Langs.scala(m, r, repos);
            }
            return null;
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new InterruptedIOException("planning " + m.name() + "'s " + what + " compile");
        } catch (IOException | RuntimeException e) {
            diags.add(J.obj(
                    "severity",
                    "error",
                    "code",
                    "java:unsupported",
                    "message",
                    m.name() + ": not built: " + what + (test ? " tests" : "") + ": " + e.getMessage(),
                    "location",
                    J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString())));
            return null;
        }
    }

    static boolean hasFiles(Path dir, String rel, String suffix) {
        try {
            return PathUtil.anyRegularFile(
                    dir.resolve(rel), d -> false, f -> f.toString().endsWith(suffix));
        } catch (IOException e) {
            return false;
        }
    }

    /** Where a member's sources and resources are, as member-relative globs. */
    record Layout(String mainSources, String mainResources, String testRoot, String testSources, String testResources) {
        static Layout of(Members.Member m) {
            if (m.simpleLayout()) {
                return new Layout("src/**/*.java", "resources", "test/src", "test/src/**/*.java", "test/resources");
            }
            return new Layout(
                    "src/main/java/**/*.java",
                    "src/main/resources",
                    "src/test/java",
                    "src/test/java/**/*.java",
                    "src/test/resources");
        }
    }
}
