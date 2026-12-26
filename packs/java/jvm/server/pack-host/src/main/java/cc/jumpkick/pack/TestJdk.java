// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.JavaRelease;
import cc.jumpkick.config.StampedMemo;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.TestJdkSpec;
import java.io.IOException;
import java.net.URI;
import java.nio.file.FileSystem;
import java.nio.file.FileSystems;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * The JDK a member's tests run on. A JDK is a soft preference: any JDK at or above the member's
 * level compiles it and takes its cache hits, and its tests run on an installed JDK of their own
 * line when there is one, as jk's engine ran them ({@code JdkResolution}'s level tier: an installed
 * JDK of exactly the module's major, else the nearest above it). The pack asks jkd for it as a
 * second request of the member's, role {@value #ROLE}: the tests' {@link #testRelease level} as a soft request,
 * which jkd binds to the nearest installed JDK at or above it, downloading that line only when
 * nothing installed is at or above it, and only for a job that runs the member's tests (the
 * request's stage {@code test}: a build that skips them fetches nothing). A {@code jdk} table's
 * version raises the level (a suggestion: {@code jdk = { version = "24" }}, as {@code jk import}
 * writes a Maven toolchain's, runs the tests on 24 when it is installed, else on the nearest newer
 * one); with {@code required = true} it is that line exactly, downloaded when absent. {@code [test]
 * jdk} names the tests' line apart from the {@code jdk} table (Surefire's {@code jdkToolchain} beside
 * a {@code <toolchains>} JDK, as {@code jk import} writes it): the table is then the compile's alone,
 * and the tests ask for that line softly. A JDK older
 * than the level is never taken: when nothing at or above it could be had (offline, or no JDK of
 * that line in the catalog), the plan says what the tests need, as an error.
 *
 * <p>The test class path raises a soft line: a jar on it built for a newer Java ({@link
 * ClassLevels}: Lucene for 21 under tests written for 17) cannot load on an older JDK, so the
 * plan asks jkd for the nearest JDK at or above that jar's line ({@link #raised}); one it could not
 * have leaves the tests to the bound JDK, the member's or the pack's, the first at or above it, and
 * the plan says which jar asked. A requirement is never widened:
 * a jar newer than its lines is an error naming the jar.
 */
final class TestJdk {

    private TestJdk() {}

    /** The role of the request ({@code ToolchainRequest.role}). */
    static final String ROLE = "test";

    /** The oldest JDK the test runner (the JUnit driver inside a test JVM) runs on: it is built for release 17. */
    static final int RUNNER_FLOOR = JavaRelease.FLOOR;

    /**
     * The newest JDK whose default let class-path code reflect into the JDK's own packages
     * ({@code --illegal-access=permit}, the default through 15; JEP 396 denied it from 16).
     */
    static final int PERMISSIVE_THROUGH = 15;

    /**
     * What {@code m}'s tests may run on. A {@code [java.test] jdk} requirement ({@code jdk = { version =
     * "17", through = "21", required = true }}, as {@code jk import} writes it for a folded {@code
     * <jdk>}-range profile) is those lines, never below the runner's floor; else a required {@code
     * jdk} table version is that line exactly; else a soft request for the newest of {@code [test]
     * jdk} (or, unset, the {@code jdk} table's suggested major), the tests' level and the runner's
     * floor.
     */
    static TestJdkSpec spec(Members.Member m) {
        TestJdkSpec own = TestJdkSpec.parse(m.build().build().testJdk()).orElse(null);
        if (own != null && own.required()) {
            int low = Math.max(own.low(), RUNNER_FLOOR);
            return TestJdkSpec.range(low, Math.max(own.high(), low));
        }
        int requiredMajor = Project.majorOf(m.project().jdkSpec().requiredVersion());
        if (own == null && requiredMajor > 0) {
            int line = Math.max(requiredMajor, RUNNER_FLOOR);
            return TestJdkSpec.range(line, line);
        }
        int suggested = own == null ? Project.majorOf(m.project().jdkSpec().suggestedVersion()) : own.low();
        return TestJdkSpec.soft(Math.max(Math.max(suggested, testRelease(m)), RUNNER_FLOOR));
    }

    /**
     * What {@code m}'s tests may run on, their class path needing {@code need}: {@link #spec},
     * its soft line raised to the class path's; a requirement as it is ({@link Runs#ran} refuses a
     * JDK below the class path's line).
     */
    static TestJdkSpec effective(Members.Member m, ClassLevels.Need need) {
        TestJdkSpec spec = spec(m);
        if (spec.required() || need.feature() <= spec.low()) return spec;
        return TestJdkSpec.soft(need.feature());
    }

    /** The language level {@code m}'s tests are compiled for. */
    static int testRelease(Members.Member m) {
        return m.build().javac().testRelease(m.release());
    }

    /**
     * {@code m}'s request for its tests' JDK: the {@link #testRelease level} as a soft request (the nearest
     * installed JDK at or above it), or a range ({@code >=17 <22}, {@code >=24 <25} for one line)
     * when they are held to one: an installed JDK in it, else a download of one.
     */
    static Map<String, Object> request(Members.Member m) {
        Map<String, Object> request = request(spec(m));
        // jkd downloads it (when nothing installed satisfies it) only for a job that runs the
        // member's tests (a build that skips them binds an installed one, or none).
        request.put("stage", "test");
        return request;
    }

    private static Map<String, Object> request(TestJdkSpec spec) {
        return J.obj(
                "kind",
                JdkToolchain.KIND,
                "role",
                ROLE,
                "request",
                spec.request(),
                "level",
                Integer.toString(spec.low()));
    }

    /**
     * What a plan that runs {@code m}'s tests on {@code jdk} asks jkd for ({@code PlanResult.needs}),
     * their class path needing {@code need}: the JDK nearest the raised line, which only the plan
     * knows; null when nothing raised it or {@code jdk} is of that line.
     */
    static @Nullable Map<String, Object> raised(Members.Member m, Planner.Jdk jdk, ClassLevels.Need need) {
        TestJdkSpec spec = effective(m, need);
        if (spec.equals(spec(m)) || Planner.feature(Path.of(jdk.home())) == spec.low()) return null;
        return J.obj("member", m.id(), "request", request(spec));
    }

    /**
     * Whether tests of {@code testRelease} running on a JDK of {@code feature} get the JDK's packages
     * opened to them: code written for a JDK that permitted reflection into its internals (8 to 15)
     * runs where it is denied. A Gradle build of such code runs its tests on its old toolchain; the
     * runner cannot, so jk gives the JDK the openness the level's JDKs had.
     */
    static boolean opensBase(int testRelease, int feature) {
        return testRelease <= PERMISSIVE_THROUGH && feature > PERMISSIVE_THROUGH;
    }

    /**
     * One plan's test JDKs: the role bindings jkd sent, which JDK each member's tests got, and the
     * plan's lines saying so (which JDK ran whose tests, whose run on a newer line than theirs,
     * whose line could not be had, whose got {@code java.base} opened).
     */
    static final class Runs {
        private final Map<String, Planner.Jdk> bound = new TreeMap<>();
        private final Map<String, List<String>> byJdk = new TreeMap<>();
        private final Map<Unmet, List<String>> unmet = new TreeMap<>();
        private final Map<String, List<String>> newer = new TreeMap<>();
        private final Map<String, List<String>> raised = new TreeMap<>();
        private final Map<String, List<String>> opened = new TreeMap<>();
        /** The jars whose Java line was not read, with why ({@link ClassLevels#of}). */
        final Map<String, String> unread = new TreeMap<>();

        /** Takes {@code b} when it is a test role's binding; false for the member's own. */
        boolean bound(Map<String, Object> b) {
            if (!ROLE.equals(J.str(b, "role", ""))) return false;
            String home = J.str(b, "home", "");
            if (!home.isEmpty()) bound.put(J.str(b, "member", ""), new Planner.Jdk(J.str(b, "toolchain", ""), home));
            return true;
        }

        /**
         * The JDK {@code m}'s tests run on, its test class path needing {@code need}: the one jkd
         * bound for them when it meets the tests' {@link #effective} line; else, of the member's own
         * ({@code member}) and the pack's ({@code pack}), the first that meets it (exactly its line
         * when required), never an older one; else (nothing meets it, which {@link #ran} says as an
         * error) the bound one, or the newer of the two.
         */
        Planner.Jdk forMember(Members.Member m, Planner.Jdk member, Planner.Jdk pack, ClassLevels.Need need) {
            TestJdkSpec spec = effective(m, need);
            Planner.Jdk b = bound.get(m.id());
            if (b != null && spec.admits(Planner.feature(Path.of(b.home())))) return b;
            for (Planner.Jdk j : List.of(member, pack)) {
                if (spec.admits(Planner.feature(Path.of(j.home())))) return j;
            }
            if (b != null) return b;
            return Planner.feature(Path.of(member.home())) >= Planner.feature(Path.of(pack.home())) ? member : pack;
        }

        /** Records that {@code m}'s tests run on {@code jdk}, their class path needing {@code need}. */
        void ran(Members.Member m, Planner.Jdk jdk, ClassLevels.Need need) {
            String name = identity(jdk.toolchain());
            byJdk.computeIfAbsent(name, k -> new ArrayList<>()).add(m.name());
            int feature = Planner.feature(Path.of(jdk.home()));
            TestJdkSpec own = spec(m);
            TestJdkSpec spec = effective(m, need);
            boolean classpath = need.feature() > own.low();
            int level = spec.low();
            if (!spec.admits(feature) || (classpath && feature < need.feature())) {
                boolean table = TestJdkSpec.parse(m.build().build().testJdk())
                        .map(TestJdkSpec::required)
                        .orElse(false);
                unmet.computeIfAbsent(
                                new Unmet(spec, table, classpath ? need : ClassLevels.Need.NONE),
                                k -> new ArrayList<>())
                        .add(m.name());
            } else if (classpath) {
                raised.computeIfAbsent(
                                "JDK " + need.feature() + " (" + need.jar() + " is built for Java " + need.feature()
                                        + "); they run on " + name,
                                k -> new ArrayList<>())
                        .add(m.name());
            } else if (feature != level && !spec.required()) {
                newer.computeIfAbsent("JDK " + level + "; they run on " + name, k -> new ArrayList<>())
                        .add(m.name());
            }
            int release = testRelease(m);
            if (opensBase(release, feature)) {
                opened.computeIfAbsent("[java] version = " + release + ", on JDK " + feature, k -> new ArrayList<>())
                        .add(m.name());
            }
        }

        /**
         * The plan's lines: an info per JDK and per newer line, an error per line nothing met (the
         * tests need it: installed, or downloadable), an info per opened level.
         */
        List<Object> diagnostics() {
            List<Object> out = new ArrayList<>();
            byJdk.forEach((jdk, ms) -> out.add(line("info", "tests run on " + jdk + ": " + names(ms))));
            unmet.forEach((u, ms) -> out.add(line("error", names(ms) + ": " + unmetText(u))));
            newer.forEach((what, ms) -> out.add(line(
                    "info",
                    names(ms) + ": no " + what + ", the nearest installed above it (jdk.required = true runs"
                            + " them on that line, downloaded when absent)")));
            raised.forEach((what, ms) -> out.add(line("info", names(ms) + ": their test class path needs " + what)));
            unread.forEach((jar, why) -> out.add(
                    line("info", "the Java line " + jar + " needs was not read, so no test's JDK follows it: " + why)));
            opened.forEach((what, ms) -> out.add(line(
                    "info",
                    names(ms) + ": java.base opened to the tests (" + what
                            + "), as the JDKs of their level allowed reflection into it")));
            return out;
        }

        /** Why a test line nothing met fails the plan, and what to do. */
        private static String unmetText(Unmet u) {
            String held =
                    u.ownTable() ? " ([java.test] jdk, required)" : u.spec().required() ? " (jdk.required)" : "";
            String jar = u.need().jar() + " is built for Java " + u.need().feature();
            if (u.need().feature() > 0 && u.spec().required()) {
                return "the tests are held to " + u.spec().describe() + held + ", and their class path's " + jar
                        + ": raise the requirement to " + u.need().feature() + " or later, or "
                        + (u.ownTable() ? "delete the [java.test] jdk requirement" : "jdk.required");
            }
            return "the tests need " + u.spec().describe()
                    + (u.need().feature() > 0 ? " (their class path's " + jar + ")" : held)
                    + ", and none is installed or could be downloaded (offline, toolchain-download refused, or none"
                    + " of that line in the catalog): install one with `jk toolchain install jdk "
                    + installArg(u.spec())
                    + "`"
                    + (u.need().feature() > 0
                            ? ""
                            : ", or "
                                    + (u.ownTable()
                                            ? "delete the [java.test] jdk requirement"
                                            : "lower the jdk table's version"));
        }

        /**
         * A test line nothing met: what the tests were held to, whether {@code [java.test] jdk} held
         * them, and the class path's jar that raised it ({@link ClassLevels.Need#NONE}: none did).
         */
        private record Unmet(TestJdkSpec spec, boolean ownTable, ClassLevels.Need need) implements Comparable<Unmet> {
            @Override
            public int compareTo(Unmet o) {
                int c = Integer.compare(spec.low(), o.spec.low());
                if (c != 0) return c;
                c = Integer.compare(spec.high(), o.spec.high());
                if (c != 0) return c;
                c = Boolean.compare(spec.required(), o.spec.required());
                if (c != 0) return c;
                c = Boolean.compare(ownTable, o.ownTable);
                if (c != 0) return c;
                c = Integer.compare(need.feature(), o.need.feature());
                return c != 0 ? c : need.jar().compareTo(o.need.jar());
            }
        }

        /** What {@code jk toolchain install jdk} takes for {@code spec}: its line, or its range quoted. */
        private static String installArg(TestJdkSpec spec) {
            if (!spec.required() || spec.high() == spec.low()) return Integer.toString(spec.low());
            return "'" + spec.request() + "'";
        }

        private static Map<String, Object> line(String severity, String message) {
            return J.obj("severity", severity, "code", "java:test-jdk", "message", message);
        }

        private static String names(List<String> ms) {
            if (ms.size() <= 4) return String.join(", ", ms);
            return String.join(", ", ms.subList(0, 3)) + " and " + (ms.size() - 3) + " more";
        }

        /** {@code temurin-17.0.21} of {@code toolchain:jdk:temurin-17.0.21}. */
        private static String identity(String toolchain) {
            int at = toolchain.lastIndexOf(':');
            return at < 0 ? toolchain : toolchain.substring(at + 1);
        }
    }

    /** The opens per JDK home, stamped by its runtime image's modification time (a JDK reinstalled in place). */
    private static final StampedMemo<Path, String, List<String>> OPENS = StampedMemo.bounded(16);

    /**
     * {@code --add-opens} of every package of the JDK at {@code home}'s {@code java.base} to the
     * class path, read from its runtime image; empty when the image cannot be read (a JDK 8 home,
     * which needs none). Other modules stay as the JDK has them: {@code java.base} is what such
     * code reflects into ({@code java.util}'s collections, {@code java.lang}, {@code java.io}).
     */
    static List<String> baseOpens(Path home) {
        Path h = home.toAbsolutePath().normalize();
        return OPENS.get(h, imageStamp(h), () -> readBaseOpens(h));
    }

    private static String imageStamp(Path home) {
        try {
            return Files.getLastModifiedTime(home.resolve("lib/modules")).toString();
        } catch (IOException e) {
            return "";
        }
    }

    private static List<String> readBaseOpens(Path home) {
        if (!Files.isRegularFile(home.resolve("lib/modules"))) return List.of();
        TreeSet<String> packages = new TreeSet<>();
        try (FileSystem jrt = FileSystems.newFileSystem(URI.create("jrt:/"), Map.of("java.home", home.toString()))) {
            PathUtil.forEachChild(jrt.getPath("/packages"), (pkg, attrs) -> {
                if (Files.exists(pkg.resolve("java.base"))) {
                    String name = pkg.getFileName().toString();
                    packages.add(name.endsWith("/") ? name.substring(0, name.length() - 1) : name);
                }
                return true;
            });
        } catch (IOException | RuntimeException e) {
            return List.of();
        }
        List<String> out = new ArrayList<>(packages.size());
        for (String p : packages) out.add("--add-opens=java.base/" + p + "=ALL-UNNAMED");
        return List.copyOf(out);
    }
}
