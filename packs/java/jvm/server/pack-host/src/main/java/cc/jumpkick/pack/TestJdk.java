// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.JavaRelease;
import cc.jumpkick.config.StampedMemo;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.model.Project;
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

/**
 * The JDK a member's tests run on. A JDK is a soft preference: any JDK at or above the member's
 * level compiles it and takes its cache hits, and its tests run on an installed JDK of their own
 * line when there is one, as jk's engine ran them ({@code JdkResolution}'s level tier: an installed
 * JDK of exactly the module's major, else the nearest above it). The pack asks jkd for it as a
 * second request of the member's, role {@value #ROLE}: the tests' {@link #level} as a soft request,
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
     * The Java line {@code m}'s tests run on: a required {@code jdk} version's major; else the
     * newest of {@code [test] jdk} (or, unset, the {@code jdk} table's suggested major), the tests'
     * level and the runner's floor.
     */
    static int level(Members.Member m) {
        if (required(m)) return Math.max(Project.majorOf(m.project().jdkSpec().requiredVersion()), RUNNER_FLOOR);
        String own = m.build().build().testJdk();
        int suggested =
                own.isEmpty() ? Project.majorOf(m.project().jdkSpec().suggestedVersion()) : Integer.parseInt(own);
        return Math.max(Math.max(suggested, testRelease(m)), RUNNER_FLOOR);
    }

    /** The language level {@code m}'s tests are compiled for. */
    static int testRelease(Members.Member m) {
        return m.build().javac().testRelease(m.release());
    }

    /**
     * Whether {@code m}'s {@code jdk} table requires a version ({@code required = true}): its tests
     * then want that line exactly, unless {@code [test] jdk} names their own line.
     */
    static boolean required(Members.Member m) {
        return m.build().build().testJdk().isEmpty()
                && Project.majorOf(m.project().jdkSpec().requiredVersion()) > 0;
    }

    /**
     * {@code m}'s request for its tests' JDK: the {@link #level} as a soft request (the nearest
     * installed JDK at or above it), or any build of exactly that line when the {@code jdk} table
     * requires it.
     */
    static Map<String, Object> request(Members.Member m) {
        int level = level(m);
        return J.obj(
                "kind",
                JdkToolchain.KIND,
                "role",
                ROLE,
                "request",
                required(m) ? ">=" + level + " <" + (level + 1) : Integer.toString(level),
                "level",
                Integer.toString(level),
                // jkd downloads it (when nothing installed satisfies it) only for a job that
                // runs the member's tests (a build that skips them binds an installed one, or none).
                "stage",
                "test");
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
        private final Map<String, List<String>> opened = new TreeMap<>();

        /** Takes {@code b} when it is a test role's binding; false for the member's own. */
        boolean bound(Map<String, Object> b) {
            if (!ROLE.equals(J.str(b, "role", ""))) return false;
            String home = J.str(b, "home", "");
            if (!home.isEmpty()) bound.put(J.str(b, "member", ""), new Planner.Jdk(J.str(b, "toolchain", ""), home));
            return true;
        }

        /**
         * The JDK {@code m}'s tests run on: the one jkd bound for them; else, of the member's own
         * ({@code member}) and the pack's ({@code pack}), the first that meets the tests' {@link
         * #level} (exactly its line when required), never an older one; else (nothing meets it,
         * which {@link #ran} says as an error) the newer of the two.
         */
        Planner.Jdk forMember(Members.Member m, Planner.Jdk member, Planner.Jdk pack) {
            Planner.Jdk b = bound.get(m.id());
            if (b != null) return b;
            int level = level(m);
            boolean exact = required(m);
            for (Planner.Jdk j : List.of(member, pack)) {
                int f = Planner.feature(Path.of(j.home()));
                if (exact ? f == level : f >= level) return j;
            }
            return Planner.feature(Path.of(member.home())) >= Planner.feature(Path.of(pack.home())) ? member : pack;
        }

        /** Records that {@code m}'s tests run on {@code jdk}. */
        void ran(Members.Member m, Planner.Jdk jdk) {
            String name = identity(jdk.toolchain());
            byJdk.computeIfAbsent(name, k -> new ArrayList<>()).add(m.name());
            int feature = Planner.feature(Path.of(jdk.home()));
            int level = level(m);
            if (required(m) ? feature != level : feature < level) {
                unmet.computeIfAbsent(new Unmet(level, required(m)), k -> new ArrayList<>())
                        .add(m.name());
            } else if (feature != level) {
                newer.computeIfAbsent("JDK " + level + "; they run on " + name, k -> new ArrayList<>())
                        .add(m.name());
            }
            int release = testRelease(m);
            if (opensBase(release, feature)) {
                opened.computeIfAbsent("java = " + release + ", on JDK " + feature, k -> new ArrayList<>())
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
            unmet.forEach((u, ms) -> out.add(line(
                    "error",
                    names(ms) + ": the tests need JDK " + u.level() + (u.exact() ? " (jdk.required)" : " or later")
                            + ", and none is installed or could be downloaded (offline, or none of that line"
                            + " in the catalog): install one with `jk toolchain install jdk " + u.level()
                            + "`, or lower the jdk table's version")));
            newer.forEach((what, ms) -> out.add(line(
                    "info",
                    names(ms) + ": no " + what + ", the nearest installed above it (jdk.required = true runs"
                            + " them on that line, downloaded when absent)")));
            opened.forEach((what, ms) -> out.add(line(
                    "info",
                    names(ms) + ": java.base opened to the tests (" + what
                            + "), as the JDKs of their level allowed reflection into it")));
            return out;
        }

        /** A test line nothing met: its major, and whether it was required exactly. */
        private record Unmet(int level, boolean exact) implements Comparable<Unmet> {
            @Override
            public int compareTo(Unmet o) {
                int c = Integer.compare(level, o.level);
                return c != 0 ? c : Boolean.compare(exact, o.exact);
            }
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
