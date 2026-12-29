// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.MemberFolders;
import cc.jumpkick.config.TestSelection;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Profile;
import cc.jumpkick.model.Profiles;
import cc.jumpkick.model.SuiteSettings;
import cc.jumpkick.orchestrator.SuiteChoice;
import cc.jumpkick.orchestrator.TestClassMatch;
import cc.jumpkick.test.ForkSpec;
import cc.jumpkick.test.SourceClassNames;
import cc.jumpkick.test.SuiteFilter;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.function.Predicate;
import org.jspecify.annotations.Nullable;

/**
 * Which tests a plan request runs and the profile it builds under, read as jk's engine reads a
 * {@code jk test} command line: the request's neutral {@code tests} (suites, {@code allSuites},
 * include and exclude tags, containers and cases as {@code --class} patterns, the members whose
 * tests run, {@code guard}) as jk's {@link TestSelection}, and {@code profile} as a
 * {@code [profiles.<name>]} the module declares.
 *
 * <p>Per module, the selection is resolved against the module's suites ({@link SuiteChoice}), the
 * resolved suites are split into launches as jk's launcher splits them ({@link
 * SuiteFilter#launches}: the untagged suites in one, the tag suites in another, each suite with
 * settings of its own alone), and each launch's runner arguments come from jk's own {@link
 * ForkSpec#runnerArgs} over its {@link SuiteFilter}. With no selection the module's default suite
 * runs as before (every tag a declared suite claims left out), so the default plan and its keys
 * are unchanged.
 */
final class TestPick {

    /** jk's model of the selection; {@link TestSelection#DEFAULT} when the request carries none. */
    final TestSelection selection;
    /** Whether the request carried a selection. */
    final boolean given;
    /** The member ids whose tests run; empty for every member. */
    final List<String> onlyMembers;
    /** The profile the request names, or null. */
    final @Nullable String profile;
    /** What the request asked of the tests that this pack does not do, one phrase each. */
    final List<String> unsupported;
    /** jk test -T: the suites run under jk's JaCoCo agent and a report follows them (Coverage). */
    boolean coverage;
    /** jk test -U: the test JVM waits for a debugger at this address ({@code DebugJvm}), or null. */
    @Nullable
    String debug;

    private TestPick(
            TestSelection selection,
            boolean given,
            List<String> onlyMembers,
            @Nullable String profile,
            List<String> unsupported) {
        this.selection = selection;
        this.given = given;
        this.onlyMembers = List.copyOf(onlyMembers);
        this.profile = profile;
        this.unsupported = List.copyOf(unsupported);
    }

    /** The request's selection and profile ({@code request} is plan/actions' {@code request}). */
    static TestPick of(Map<String, Object> request) {
        String profile = Profiles.named(J.str(request, "profile"));
        Map<String, Object> t = J.map(request, "tests");
        if (t.isEmpty()) return new TestPick(TestSelection.DEFAULT, false, List.of(), profile, List.of());
        List<String> unsupported = new ArrayList<>();
        String debug = J.str(t, "debug");
        // Coverage and a debugger change how the suites run, not which: alone they select nothing.
        Map<String, Object> selects = new LinkedHashMap<>(t);
        selects.remove("coverage");
        selects.remove("debug");
        if (selects.values().stream()
                .allMatch(v -> v == null
                        || Boolean.FALSE.equals(v)
                        || (v instanceof List<?> l && l.isEmpty())
                        || "".equals(v))) {
            TestPick plain = new TestPick(TestSelection.DEFAULT, false, List.of(), profile, List.of());
            plain.coverage = J.bool(t, "coverage");
            plain.debug = debug == null || debug.isBlank() ? null : debug;
            return plain;
        }
        TestSelection sel = new TestSelection(
                J.strs(t, "suites"),
                J.bool(t, "allSuites"),
                J.strs(t, "includeTags"),
                J.strs(t, "excludeTags"),
                J.bool(t, "guard"),
                false,
                false,
                classPatterns(J.strs(t, "containers"), J.strs(t, "cases")),
                List.of());
        TestPick pick = new TestPick(sel, true, J.strs(t, "onlyMembers"), profile, unsupported);
        pick.coverage = J.bool(t, "coverage");
        pick.debug = debug == null || debug.isBlank() ? null : debug;
        return pick;
    }

    /**
     * The {@code --class} patterns of a request: each container (a class name or pattern, simple or
     * qualified, {@code *} wildcards, optionally {@code #method} or {@code <member>:} qualified, as
     * {@code jk test -S} took them), each with every case as its method; cases without a container
     * name those methods in any class.
     */
    static List<String> classPatterns(List<String> containers, List<String> cases) {
        LinkedHashSet<String> out = new LinkedHashSet<>();
        if (cases.isEmpty()) {
            out.addAll(containers);
            return List.copyOf(out);
        }
        List<String> owners = containers.isEmpty() ? List.of("*") : containers;
        for (String c : owners) {
            if (c.indexOf('#') >= 0) {
                out.add(c);
                continue;
            }
            for (String k : cases) out.add(c + "#" + k);
        }
        return List.copyOf(out);
    }

    /** jk test -g: the guard's suites run, and the guard lanes after them. */
    boolean guard() {
        return given && selection.guard();
    }

    /** Whether the request names suites, or asks for every one. */
    boolean asksForSuites() {
        return given && (!selection.suites().isEmpty() || selection.allSuites());
    }

    /** Whether {@code m}'s tests run in this request: every member's, or the listed ones'. */
    boolean runsTestsOf(Members.Member m) {
        return onlyMembers.isEmpty() || onlyMembers.contains(m.id());
    }

    /**
     * The selection as {@code m} runs it: a {@code <member>:} qualified pattern held to its member
     * ({@link TestSelection#forModule}), and under {@code guard} with no suites named, the guard's
     * suites of the workspace.
     */
    TestSelection forMember(Members.Member m) {
        TestSelection sel = selection.forModule(m.dir(), workspaceRoot(m));
        if (sel.guard() && sel.suites().isEmpty()) {
            Path root = workspaceRoot(m);
            sel = new TestSelection(
                    TestSelection.guardSuites(root),
                    false,
                    sel.includeTags(),
                    sel.excludeTags(),
                    true,
                    false,
                    false,
                    sel.classes(),
                    List.of());
        }
        return sel;
    }

    /** The directory of jkd's workspace root: the member's directory less its id. */
    static Path workspaceRoot(Members.Member m) {
        Path dir = m.dir().toAbsolutePath().normalize();
        if (m.id().equals(".")) return dir;
        int depth = m.id().split("/").length;
        Path root = dir;
        for (int i = 0; i < depth && root.getParent() != null; i++) root = root.getParent();
        return root;
    }

    /** The profile {@code m} builds under, or null; an unknown name is an error, as in jk. */
    @Nullable
    Profile profileOf(Members.Member m) {
        if (profile == null) return null;
        return m.build().profiles().resolve(profile);
    }

    /** {@code m}'s suites this selection runs ({@link SuiteChoice#resolve}). */
    TestSelection.Resolved suitesOf(Members.Member m, TestSelection sel) {
        return SuiteChoice.resolve(
                sel, m.dir(), m.simpleLayout(), m.build().build().runSuites());
    }

    /**
     * The suite directories other than the default suite's whose sources the test compile of
     * {@code m} takes under this selection: jk's {@link TestSuites#compiled}, the default suite
     * left to the compile's own glob. Each is a member-relative directory.
     */
    List<String> extraSuiteRoots(Members.Member m) {
        return extraSuiteRoots(m, TestSuites::javaRoots);
    }

    /**
     * The directories of those suites, whatever the language: what the test compile takes Kotlin,
     * Groovy and Scala from, beside the default suite's.
     */
    List<String> suiteRoots(Members.Member m) {
        return extraSuiteRoots(m, TestSuites::roots);
    }

    /** The directories of {@code suite} of {@code m}, member-relative, those that are there. */
    static List<String> rootsOf(Members.Member m, String suite) {
        return relative(m, TestSuites.roots(m.dir(), m.simpleLayout(), suite));
    }

    /** One suite's source roots for one language, or for all. */
    private interface SuiteRoots {
        List<Path> of(Path module, boolean simple, String suite);
    }

    private List<String> extraSuiteRoots(Members.Member m, SuiteRoots roots) {
        TestSelection sel = forMember(m);
        List<String> run = given ? suitesOf(m, sel).suites() : List.of(TestSuites.DEFAULT);
        if (run.isEmpty()) run = List.of(TestSuites.DEFAULT);
        LinkedHashSet<String> out = new LinkedHashSet<>();
        for (String suite : TestSuites.compiled(
                m.dir(), m.simpleLayout(), run, m.build().build().runSuites())) {
            if (TestSuites.DEFAULT.equals(suite)) continue;
            out.addAll(relative(m, roots.of(m.dir(), m.simpleLayout(), suite)));
        }
        return List.copyOf(out);
    }

    private static List<String> relative(Members.Member m, List<Path> roots) {
        List<String> out = new ArrayList<>();
        Path dir = m.dir().toAbsolutePath().normalize();
        for (Path root : roots) {
            Path r = root.toAbsolutePath().normalize();
            if (Files.isDirectory(r) && r.startsWith(dir))
                out.add(dir.relativize(r).toString().replace('\\', '/'));
        }
        return out;
    }

    /**
     * One launch of a member's tests: the suites it runs, their settings, the runner's selection
     * arguments, jk's fork spec for it and the selection its reads are recorded under.
     *
     * @param suffix what tells this launch's action and output apart from the member's first ("" for it)
     */
    record Launch(
            String suffix,
            Set<String> suites,
            SuiteSettings settings,
            ForkSpec fork,
            List<String> runnerArgs,
            TestSelection recorded,
            String describe) {}

    /**
     * The launches of {@code m}'s tests: with no selection, its default suite alone with every class
     * and tag a declared suite claims left out (an imported integration suite's {@code *IT}, as
     * Surefire leaves Failsafe's classes); else jk's launches of the resolved suites, none when the
     * module has none of the suites asked for.
     */
    List<Launch> launches(Members.Member m) {
        JkBuild b = m.build();
        if (!given) {
            ForkSpec fork = Planner.forkSpec(b, TestSelection.DEFAULT, Set.of(TestSuites.DEFAULT));
            Map<String, DeclaredSuite> declared = b.build().runSuites();
            SuiteFilter defaults = declared.isEmpty()
                    ? SuiteFilter.NONE
                    : SuiteFilter.of(m.dir(), m.simpleLayout(), List.of(TestSuites.DEFAULT), declared);
            return List.of(new Launch(
                    "",
                    Set.of(TestSuites.DEFAULT),
                    SuiteSettings.NONE,
                    fork,
                    fork.runnerArgs(defaults, Planner.defaultSuiteExcludes(b), notCompiled(m, declared)),
                    TestSelection.DEFAULT,
                    ""));
        }
        TestSelection sel = forMember(m);
        TestSelection.Resolved resolved = suitesOf(m, sel);
        List<String> suites = resolved.suites();
        if (suites.isEmpty()) return List.of();
        Map<String, DeclaredSuite> declared = b.build().runSuites();
        SuiteFilter all = SuiteFilter.of(m.dir(), m.simpleLayout(), suites, declared);
        boolean chosen = !selection.suites().isEmpty() || selection.allSuites() || selection.guard();
        List<Launch> out = new ArrayList<>();
        for (SuiteFilter.Launch l : SuiteFilter.launches(List.copyOf(new LinkedHashSet<>(suites)), declared)) {
            SuiteFilter f = all.only(l.suites());
            if (f == null) continue;
            ForkSpec fork = Planner.forkSpec(b, sel, l.suites());
            TestSelection recorded = new TestSelection(
                    List.copyOf(l.suites()),
                    false,
                    sel.includeTags(),
                    sel.excludeTags(),
                    false,
                    false,
                    false,
                    sel.classes(),
                    List.of());
            String suffix = out.isEmpty() ? "" : "-" + String.join("+", new TreeSet<>(l.suites()));
            String what = f.describe();
            out.add(new Launch(
                    suffix,
                    l.suites(),
                    l.settings(),
                    fork,
                    chosen ? fork.runnerArgs(f, List.of()) : fork.runnerArgs(f, List.of(), notCompiled(m, declared)),
                    recorded,
                    what == null ? "test suites: " + String.join(", ", l.suites()) : what));
        }
        return out;
    }

    /**
     * The suite directories of {@code m} a run of its default suite does not compile, and whose tests
     * it therefore cannot count: those with a source that names a test framework, so a source
     * set that holds none (benchmarks, a Java version's own classes) is not taken for a suite left
     * out.
     */
    private static List<String> notCompiled(Members.Member m, Map<String, DeclaredSuite> declared) {
        List<String> compiled = TestSuites.compiled(m.dir(), m.simpleLayout(), List.of(TestSuites.DEFAULT), declared);
        List<String> out = new ArrayList<>();
        for (String suite : TestSuites.discover(m.dir(), m.simpleLayout())) {
            if (compiled.contains(suite) || TestSuites.DEFAULT.equals(suite)) continue;
            if (TestSources.anyIn(m.dir(), m.simpleLayout(), suite)) out.add(suite);
        }
        return out;
    }

    /**
     * The pick that plans the whole suite {@code launch} of this selection runs part of: the
     * default suite as a request without a selection plans it, else the launch's suites with no
     * class, case or tag named; coverage, debugger and profile as this one's.
     */
    TestPick whole(Launch launch) {
        TestPick w = launch.suites().equals(Set.of(TestSuites.DEFAULT))
                ? new TestPick(TestSelection.DEFAULT, false, onlyMembers, profile, List.of())
                : new TestPick(
                        new TestSelection(
                                List.copyOf(new TreeSet<>(launch.suites())),
                                false,
                                List.of(),
                                List.of(),
                                false,
                                false,
                                false,
                                List.of(),
                                List.of()),
                        true,
                        onlyMembers,
                        profile,
                        List.of());
        w.coverage = coverage;
        w.debug = debug;
        return w;
    }

    /**
     * The launch of {@code m} this (whole) pick makes for the suites {@code launch} runs, under
     * {@code launch}'s suffix, so its action has the same id and outputs; {@code launch} itself
     * when this pick plans those suites otherwise.
     */
    Launch launchOf(Members.Member m, Launch launch) {
        for (Launch l : launches(m)) {
            if (l.suites().equals(launch.suites())) {
                return new Launch(
                        launch.suffix(),
                        l.suites(),
                        l.settings(),
                        l.fork(),
                        l.runnerArgs(),
                        l.recorded(),
                        l.describe());
            }
        }
        return launch;
    }

    /**
     * Whether a test source of {@code m} may declare a class the {@code --class} patterns select:
     * true when the selection names no class, or a pattern names a nested class ({@code $}), which
     * sources do not show. A false answer lets the plan leave the member's suite out, as jk's
     * engine skips a module whose compiled classes no pattern matches. {@code sources} are the
     * member's test sources ({@link CaseLaunches#testSourceRoots}), directories and single files: a
     * file below a Java root is named by its path, any other by the classes it declares.
     */
    boolean mayMatch(Members.Member m, TestSelection sel, List<String> sources) throws IOException {
        List<String> patterns = sel.classes();
        if (patterns.isEmpty()) return true;
        for (String p : patterns) {
            if (p.indexOf('$') >= 0) return true;
        }
        Predicate<String> selects = SuiteFilter.selects(patterns);
        Path dir = m.dir().toAbsolutePath().normalize();
        for (String source : sources) {
            Path r = dir.resolve(source).normalize();
            boolean one = Files.isRegularFile(r);
            if (one ? declaresOne(r.getParent(), r, selects) : declaresOneBelow(r, selects)) return true;
        }
        return false;
    }

    private static boolean declaresOneBelow(Path root, Predicate<String> selects) throws IOException {
        if (!Files.isDirectory(root)) return false;
        return PathUtil.anyRegularFile(root, MemberFolders.skip(root), f -> {
            if (!f.toString().endsWith(".java")) return declaresOne(root, f, selects);
            String rel = root.relativize(f).toString().replace('\\', '/');
            return selects.test(
                    rel.substring(0, rel.length() - ".java".length()).replace('/', '.'));
        });
    }

    private static boolean declaresOne(Path root, Path file, Predicate<String> selects) {
        String name = file.toString();
        if (SOURCES.stream().noneMatch(name::endsWith)) return false;
        return SourceClassNames.of(root, file).stream().anyMatch(selects);
    }

    /** The sources a test compile reads, by suffix. */
    private static final List<String> SOURCES = List.of(".java", ".kt", ".groovy", ".scala");

    /** What {@code tests} names that no member of the request matched: the patterns, as jk says it. */
    static String noMatch(List<String> patterns) {
        return TestClassMatch.noMatchMessage(patterns);
    }
}
