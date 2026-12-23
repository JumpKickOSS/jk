// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.UserConfigParseException;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.JkBuild;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * Where a module's build output lives, for the output lane: the main jar, its sidecar POM, the
 * native binary, the coverage report the {@code coverage.*} measures read and the lint reports
 * the {@code lint.*} measures count. Derived from the manifest through {@link BuildLayout}, never
 * guessed from a directory listing; a path that does not exist is reported as such and never read.
 */
public final class OutputArtifacts {

    /** The coverage XML a module's test run leaves when nothing names another: in its JaCoCo report dir. */
    public static final String DEFAULT_COVERAGE = "jacoco.xml";

    private OutputArtifacts() {}

    /** The lint tools whose reports the {@code lint.*} measures read, as the lint table names them. */
    public static final List<String> LINT_TOOLS = List.of("checkstyle", "pmd", "spotbugs", "detekt");

    /**
     * One module's artefact paths; every path is where the artefact would be, whether or not it exists.
     *
     * @param module the workspace-relative module path, {@code ""} at the root
     * @param pluginDir the module's plugin scratch root, under which each lint step leaves its report
     * @param checkstyleRuns the {@code [java.lint.<name>]} entries, each a Checkstyle run with a report of its own
     */
    public record Module(
            String module,
            Path dir,
            Path jar,
            Path pom,
            Path nativeBinary,
            Path coverage,
            Path pluginDir,
            List<String> checkstyleRuns) {

        /** The XML report the {@code lint-<tool>} step writes: {@code plugin/lint-<tool>/lint/<tool>/<tool>.xml}. */
        public Path lintReport(String tool) {
            return lintReport(tool, null);
        }

        /** The report of one {@code [java.lint.<run>]} Checkstyle run: {@code plugin/lint-<tool>-<run>/lint/<tool>-<run>/<tool>.xml}. */
        public Path lintReport(String tool, @Nullable String run) {
            String step = tool + (run == null ? "" : "-" + run);
            return pluginDir
                    .resolve("lint-" + step)
                    .resolve("lint")
                    .resolve(step)
                    .resolve(tool + ".xml");
        }

        /** Every report {@code tool} leaves: the table's own, and for Checkstyle one per {@code [java.lint.<name>]} run. */
        public List<Path> lintReports(String tool) {
            List<Path> reports = new ArrayList<>();
            reports.add(lintReport(tool));
            if (tool.equals("checkstyle")) {
                for (String run : checkstyleRuns) reports.add(lintReport(tool, run));
            }
            return reports;
        }

        /** The reports of {@link #lintReports} that exist. */
        public List<Path> existingLintReports(String tool) {
            List<Path> existing = new ArrayList<>();
            for (Path report : lintReports(tool)) {
                if (Files.isRegularFile(report)) existing.add(report);
            }
            return existing;
        }

        public @Nullable Path existingJar() {
            return Files.isRegularFile(jar) ? jar : null;
        }

        public @Nullable Path existingPom() {
            return Files.isRegularFile(pom) ? pom : null;
        }

        public @Nullable Path existingNative() {
            return Files.isRegularFile(nativeBinary) ? nativeBinary : null;
        }

        public @Nullable Path existingCoverage() {
            return Files.isRegularFile(coverage) ? coverage : null;
        }

        public boolean any() {
            return existingJar() != null || existingPom() != null || existingNative() != null;
        }

        public String label() {
            return module.isEmpty() ? "root" : module;
        }
    }

    /**
     * The artefacts of every module the context covers (the root alone when it lists none). A module
     * whose manifest does not parse contributes nothing: the build has already said so.
     *
     * @param coverageReport {@code [guards] coverage-report}, workspace-relative, or {@code null}
     */
    public static List<Module> of(Path root, List<Path> modules, @Nullable String coverageReport) throws IOException {
        List<Path> dirs = new ArrayList<>();
        if (modules.isEmpty()) dirs.add(root);
        else dirs.addAll(modules);
        List<Module> out = new ArrayList<>();
        for (Path dir : dirs) {
            Path manifest = ManifestPaths.manifestIn(dir);
            if (!Files.isRegularFile(manifest)) continue;
            String rel = WorkspaceModel.rel(root, dir);
            JkBuild build;
            try {
                // the full parse, as the engine's own layout does: a member inherits its version from
                // the root, and the jar is named after the inherited one
                build = JkBuildParser.parse(manifest);
            } catch (UserConfigParseException unparsed) {
                throw unparsed; // config.toml's own error, with its position — never this site's fallback
            } catch (RuntimeException unparseable) {
                continue;
            }
            BuildLayout layout = BuildLayout.of(dir, build);
            Path jar = layout.mainJar();
            String name = jar.getFileName().toString();
            Path pom = jar.resolveSibling(
                    name.endsWith(".jar") ? name.substring(0, name.length() - 4) + ".pom" : name + ".pom");
            Path coverage = coverageReport != null
                    ? root.resolve(coverageReport)
                    : layout.jacocoReportDir().resolve(DEFAULT_COVERAGE);
            List<String> checkstyleRuns = build.pluginConfig("lint")
                    .map(lint -> List.copyOf(lint.entries().keySet()))
                    .orElse(List.of());
            out.add(new Module(
                    rel, dir, jar, pom, layout.nativeBinary(), coverage, layout.pluginDir(), checkstyleRuns));
        }
        return out;
    }

    /**
     * The modules of {@code modules} in {@code rule}'s scope: the ones an output-lane rule judges.
     * The lane reads every module once; a scoped rule asserts over its own.
     */
    static List<Module> judgedBy(Rule rule, List<Module> modules) {
        return modules.stream().filter(m -> rule.applies(m.module())).toList();
    }

    /**
     * The modules of {@code modules} with no jar, POM or native binary on disk, by label, in
     * workspace order: what a build scoped to fewer modules (or one not run yet) leaves the output
     * lane unable to see. Every member packages one of the three in a full build.
     */
    public static List<String> unbuilt(List<Module> modules) {
        List<String> out = new ArrayList<>();
        for (Module m : modules) if (!m.any()) out.add(m.label());
        return out;
    }

    /** {@code module/}-prefixed workspace-relative spelling of an artefact, for a site's file. */
    public static String rel(Path root, Path file) {
        return WorkspaceModel.rel(root, file);
    }
}
