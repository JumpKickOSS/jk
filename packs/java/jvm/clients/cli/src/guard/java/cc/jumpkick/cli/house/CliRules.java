// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.cli.house;

import cc.jumpkick.guard.api.Blank;
import cc.jumpkick.guard.api.Guard;
import cc.jumpkick.guard.api.GuardSuite;
import cc.jumpkick.guard.api.Scope;
import cc.jumpkick.guard.api.Text;
import cc.jumpkick.guard.api.TextSite;
import cc.jumpkick.guard.api.Violations;
import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * House rules whose corpus is {@code clients/cli}. They were module tests; as guards they keep
 * their arms and their self-fail checks (an implausibly small scan throws, so a blind arm is
 * {@code scanner-failed}, never clean) and gain a {@code code}, the baseline and the {@code ##
 * Guards} rendering.
 */
@GuardSuite(scope = Scope.MODULE)
final class CliRules {

    private static final String MAIN = "clients/cli/src/main/java/**/*.java";

    /** Types that drag the TOML parser or ANTLR into the native image's reachability graph. */
    private static final List<String> BANNED_PARSE_TYPES = List.of(
            "JkBuildParser",
            "PluginDescriptor",
            "PluginTableRegistry",
            "org.tomlj",
            "TomlValues",
            "LockFreshness",
            "LockManifestDigest",
            "PluginContributions",
            "Giter8LocalApply",
            "Giter8Apply",
            "Giter8ShortNames",
            "Giter8TemplateIndex",
            "org.stringtemplate",
            "org.antlr.runtime");

    private static String raw(Text text, String path) {
        return text.blanked(path, Blank.NONE);
    }

    @Guard(
            id = "cli-no-parse-types",
            why =
                    "every parser or plugin-schema type named in CLI main drags tomlj or ANTLR into the native image's reachability graph",
            instead =
                    "ask the engine over the wire; TomlScan and MinimalToml are the line scanner and scalar codec the image is supposed to reach")
    void cliNamesNoParserOrPluginSchemaType(Text text, Violations v) {
        List<String> main = text.files(MAIN);
        if (main.size() < 200)
            throw new IllegalStateException(
                    "scan of clients/cli/src/main/java: " + main.size() + " files; measured against 274");
        for (String rel : main) {
            String code = raw(text, rel);
            for (String banned : BANNED_PARSE_TYPES) {
                if (code.contains(banned)) v.add(new TextSite(rel, 0, banned), rel + " names " + banned);
            }
        }
        v.population(main.size());
    }

    @Guard(
            id = "cli-engine-package-cycle",
            why =
                    "cc.jumpkick.cli.engine is the client half of the wire and depends on nothing that depends on it; an import of cli.run or cc.jumpkick.command closes a package cycle",
            instead = "whatever needs the import belongs on the other side of the line")
    void cliEngineImportsNeitherCliRunNorCommand(Text text, Violations v) {
        List<String> engine = text.files("clients/cli/src/main/java/cc/jumpkick/cli/engine/**/*.java");
        if (engine.size() < 20)
            throw new IllegalStateException(
                    "scan of cc/jumpkick/cli/engine: " + engine.size() + " files; measured against 27");
        Pattern edge = Pattern.compile(
                "^import (?:static )?cc\\.jumpkick\\.(cli\\.run|command)\\.[\\w.]+;", Pattern.MULTILINE);
        for (String rel : engine) {
            Matcher m = edge.matcher(raw(text, rel));
            while (m.find()) v.add(new TextSite(rel, 0, m.group()), rel + ": " + m.group());
        }
        v.population(engine.size());
    }

    @Guard(
            id = "cli-stdio-handoff-owner",
            why =
                    "handing this terminal to a child means restoring it out of jk's mode first, and that pair has one owner: CliOutput.handOffTerminal(pb); a child that inherits jk's raw mode gets no line editing of its own",
            instead = "CliOutput.handOffTerminal(pb)")
    void stdioIsInheritedOnlyByTheTerminalHandoffOwner(Text text, Violations v) {
        List<String> main = text.files(MAIN);
        if (main.size() < 200)
            throw new IllegalStateException(
                    "scan of clients/cli/src/main/java: " + main.size() + " files; measured against 285");
        String owner = null;
        for (String rel : main) if (rel.endsWith("/CliOutput.java")) owner = rel;
        if (owner == null)
            throw new IllegalStateException(
                    "CliOutput.java is the owner this rule exempts; it is not under src/main/java any more");
        if (!text.blanked(owner, Blank.COMMENTS).contains("inheritIO()")) {
            throw new IllegalStateException(
                    "CliOutput no longer calls inheritIO(), so handOffTerminal has stopped being the handoff and this rule exempts a file that does nothing");
        }
        for (String rel : main) {
            if (rel.equals(owner)) continue;
            if (text.blanked(rel, Blank.COMMENTS).contains("inheritIO("))
                v.add(new TextSite(rel, 0, "inheritIO("), rel + " inherits stdio outside the terminal handoff owner");
        }
        v.population(main.size());
    }

    @Guard(
            id = "cli-handoff-awaited",
            why =
                    "a child given this terminal is waited for through ProcessTrees.awaitExit, which stops its tree when jk is signalled; a bare waitFor() leaves it running after an IDE stop button, a kill or a timeout ends jk",
            instead = "ProcessTrees.awaitExit(CliOutput.handOffTerminal(pb))")
    void aHandedOffChildIsAwaitedThroughProcessTrees(Text text, Violations v) {
        List<String> main = text.files(MAIN);
        if (main.size() < 200)
            throw new IllegalStateException(
                    "scan of clients/cli/src/main/java: " + main.size() + " files; measured against 285");
        int handOffs = 0;
        for (String rel : main) {
            if (rel.endsWith("/CliOutput.java")) continue;
            String code = text.blanked(rel, Blank.COMMENTS);
            if (!code.contains("handOffTerminal(")) continue;
            handOffs++;
            if (code.contains(".waitFor()"))
                v.add(
                        new TextSite(rel, 0, ".waitFor()"),
                        rel + " hands the terminal to a child and waits with a bare waitFor()");
        }
        if (handOffs < 8)
            throw new IllegalStateException(
                    "found " + handOffs + " files that call CliOutput.handOffTerminal; measured against 13");
        v.population(handOffs);
    }
}
