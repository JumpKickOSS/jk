// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.DeterministicProperties;
import cc.jumpkick.host.GitCommand;
import cc.jumpkick.host.Processes;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.task.BuildInfoKeys;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.time.format.DateTimeFormatter;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The files {@code [java.build-info]} puts among a member's main classes: {@code git.properties},
 * and Boot's {@code META-INF/build-info.properties} when the member is a Spring Boot application.
 * The plan spells them from the checkout's {@code HEAD} and the manifest and hands them to the main
 * compile, whose key holds their text: a new commit writes them anew, and nothing else does.
 *
 * <p>Every time in them is the commit's, never the clock's, so one commit's builds are byte-identical
 * and are answered from the cache, as Boot's own plugin does under {@code
 * project.build.outputTimestamp}. Whether the tree has uncommitted changes is left out: the plan
 * cannot say it of a build answered from the cache. Outside a checkout Boot's file has no {@code
 * build.time} (Boot reads that as unknown) and there is no {@code git.properties}.
 */
final class BuildInfoFiles {

    /** The spelling Boot's {@code GitProperties} and {@code BuildProperties} parse. */
    private static final DateTimeFormatter TIME =
            DateTimeFormatter.ofPattern("yyyy-MM-dd'T'HH:mm:ssZ", Locale.ROOT).withZone(ZoneOffset.UTC);

    private static final Duration LIMIT = Duration.ofSeconds(30);

    private static final int ABBREVIATED = 7;

    /**
     * A checkout's {@code HEAD}, or why there is none to name; {@code failed} when git should have
     * said and did not, not where a new folder has no commit yet.
     */
    record Checkout(@Nullable Head head, String missing, boolean failed) {}

    /** The commit at {@code HEAD}: {@code branch} is the commit itself when no branch is checked out. */
    record Head(
            String commit,
            Instant time,
            String branch,
            @Nullable String tag) {}

    private BuildInfoFiles() {}

    /** The files of {@code m}, by their path below its classes; what they were read from is reported to {@code picked}. */
    static Map<String, String> of(Members.Member m, Planner.Picked picked, List<Object> diags) throws IOException {
        BuildBlock.BuildInfo info = m.build().build().buildInfo();
        if (info == null) return Map.of();
        Checkout checkout = checkout(m.dir(), picked);
        Head head = checkout.head();
        boolean boot = m.build().isSpringBoot();
        if (head == null) {
            // Boot's file is still written, so the table did something; and a project outside git, or
            // before its first commit, has nothing to mend.
            diags.add(J.obj(
                    "severity",
                    boot || !checkout.failed() ? "info" : "warning",
                    "code",
                    "java:build-info",
                    "message",
                    m.name() + ": [java.build-info] wrote no " + info.file() + ": " + checkout.missing()));
        }
        Map<String, String> out = new LinkedHashMap<>();
        if (head != null) out.put(info.file(), DeterministicProperties.render(git(m, head)));
        if (boot) out.put(BuildInfoKeys.BOOT_ENTRY, DeterministicProperties.render(boot(m, head)));
        return out;
    }

    private static Map<String, String> git(Members.Member m, Head head) {
        Map<String, String> out = new LinkedHashMap<>();
        out.put("git.branch", head.branch());
        out.put("git.build.time", TIME.format(head.time()));
        out.put("git.build.version", m.version());
        out.put("git.commit.id", head.commit());
        out.put("git.commit.id.abbrev", head.commit().substring(0, ABBREVIATED));
        out.put("git.commit.time", TIME.format(head.time()));
        if (head.tag() != null) out.put("git.closest.tag.name", head.tag());
        return out;
    }

    private static Map<String, String> boot(Members.Member m, @Nullable Head head) {
        Map<String, String> out = new LinkedHashMap<>();
        out.put("build.artifact", m.project().name());
        out.put("build.group", m.group());
        out.put("build.name", m.project().name());
        if (head != null) out.put("build.time", TIME.format(head.time()));
        out.put("build.version", m.version());
        return out;
    }

    /** The checkout {@code dir} is in, read once a plan however many members share it. */
    private static Checkout checkout(Path dir, Planner.Picked picked) throws IOException {
        for (Path top = dir.toAbsolutePath().normalize(); top != null; top = top.getParent()) {
            Path git = top.resolve(".git");
            // A checkout made here later is another answer.
            picked.readFiles.add(git.resolve("HEAD").toString());
            if (!Files.exists(git)) continue;
            Checkout known = picked.checkouts.get(top);
            if (known == null) {
                known = read(top, picked);
                picked.checkouts.put(top, known);
            }
            return known;
        }
        return new Checkout(null, "the project is in no git checkout", false);
    }

    private static Checkout read(Path top, Planner.Picked picked) throws IOException {
        Processes.Captured dirs = git(top, "rev-parse", "--absolute-git-dir", "--git-common-dir");
        if (dirs == null) return new Checkout(null, "git could not be started", true);
        if (!dirs.ok()) return new Checkout(null, said(dirs), true);
        List<String> lines = dirs.output().lines().toList();
        Path own = Path.of(lines.get(0));
        Path common = top.resolve(lines.get(1)).normalize();
        // Each move of HEAD (a commit, a checkout, a reset) is a line of its log, where git keeps one.
        for (String file : List.of("HEAD", "logs/HEAD"))
            picked.readFiles.add(own.resolve(file).toString());
        picked.readFiles.add(common.resolve("packed-refs").toString());
        picked.readTrees.add(common.resolve("refs/tags").toString());

        Processes.Captured commit = git(top, "-c", "log.showSignature=false", "log", "-1", "--format=%H %ct");
        if (commit == null || !commit.ok()) {
            Processes.Captured head = git(top, "rev-parse", "--verify", "--quiet", "HEAD");
            boolean none = head != null && head.exit() == 1 && !head.timedOut();
            return none
                    ? new Checkout(null, "the checkout has no commit yet", false)
                    : new Checkout(null, commit == null ? "git could not be started" : said(commit), true);
        }
        String[] at = commit.output().strip().split(" ");
        Processes.Captured branch = git(top, "symbolic-ref", "--quiet", "HEAD");
        String ref = branch != null && branch.ok() ? branch.output().strip() : null;
        if (ref != null) picked.readFiles.add(common.resolve(ref).toString());
        Processes.Captured tag = git(top, "describe", "--tags", "--abbrev=0");
        return new Checkout(
                new Head(
                        at[0],
                        Instant.ofEpochSecond(Long.parseLong(at[1])),
                        ref == null ? at[0] : ref.replaceFirst("^refs/heads/", ""),
                        tag != null && tag.ok() ? tag.output().strip() : null),
                "",
                false);
    }

    /** What git answers in {@code top}, or null where there is no git to start. */
    private static Processes.@Nullable Captured git(Path top, String... args) throws IOException {
        // Named outright: a git hook that runs jk sets GIT_DIR to the hook's repository.
        List<String> command = new ArrayList<>(List.of("--git-dir=" + top.resolve(".git")));
        command.addAll(List.of(args));
        ProcessBuilder pb = new ProcessBuilder(GitCommand.of(command)).directory(top.toFile());
        Process child;
        try {
            child = ChildEnv.start(pb);
        } catch (IOException noGit) {
            return null;
        }
        return Processes.capture(pb, child, LIMIT);
    }

    private static String said(Processes.Captured ran) {
        if (ran.timedOut()) return "git did not answer within " + LIMIT.toSeconds() + " s";
        String error = ran.error().strip();
        return error.isEmpty()
                ? "git ended with exit " + ran.exit()
                : error.lines().findFirst().orElse(error);
    }
}
