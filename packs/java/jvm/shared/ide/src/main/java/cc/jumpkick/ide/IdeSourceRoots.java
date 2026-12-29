// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.ide;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.UserConfigParseException;
import cc.jumpkick.layout.FixtureRoots;
import cc.jumpkick.layout.ModuleLayout;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DeclaredSuite;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * IDE/BSP view of {@link ModuleLayout} Mill-like SIMPLE). Thin adapter so
 * generators keep a stable type without depending on engine packages.
 */
public final class IdeSourceRoots {

    public enum Kind {
        SOURCE,
        TEST,
        RESOURCE,
        TEST_RESOURCE
    }

    public record Root(String relative, Kind kind) {
        public boolean test() {
            return kind == Kind.TEST || kind == Kind.TEST_RESOURCE;
        }

        public boolean resource() {
            return kind == Kind.RESOURCE || kind == Kind.TEST_RESOURCE;
        }
    }

    private IdeSourceRoots() {}

    public static List<Root> of(Path moduleDir) {
        Set<Root> out = new LinkedHashSet<>();
        for (ModuleLayout.Root r : ModuleLayout.diskRoots(moduleDir)) {
            out.add(new Root(r.relative(), map(r.kind())));
        }
        BuildBlock build = build(moduleDir);
        FixtureRoots fixtures = build == null ? null : FixtureRoots.of(build, ModuleLayout.isCompact(moduleDir));
        if (fixtures != null && fixtures.declared()) {
            if (Files.isDirectory(moduleDir.resolve(fixtures.sources()))) {
                out.add(new Root(fixtures.sources(), Kind.TEST));
            }
            if (Files.isDirectory(moduleDir.resolve(fixtures.resources()))) {
                out.add(new Root(fixtures.resources(), Kind.TEST_RESOURCE));
            }
        }
        if (build != null) {
            named(moduleDir, build.extraSrc(), Kind.SOURCE, out);
            named(moduleDir, build.testExtraSrc(), Kind.TEST, out);
        }
        // The guard suite is not a test suite, so discovery never lists it; the IDE still wants it as
        // a test root — a guard test needs a debugger like any test.
        boolean compact = ModuleLayout.isCompact(moduleDir);
        for (Path root : TestSuites.javaRoots(moduleDir, compact, TestSuites.GUARD)) {
            if (Files.isDirectory(root)) {
                out.add(new Root(moduleDir.relativize(root).toString().replace('\\', '/'), Kind.TEST));
            }
        }
        return List.copyOf(out);
    }

    /** The folders of {@code extra-src} in the module: a single file is no root, nor is a folder elsewhere. */
    private static void named(Path moduleDir, List<String> extra, Kind kind, Set<Root> out) {
        Path module = moduleDir.toAbsolutePath().normalize();
        for (String name : extra) {
            Path dir = module.resolve(name).normalize();
            if (dir.equals(module) || !dir.startsWith(module) || !Files.isDirectory(dir)) continue;
            String relative = module.relativize(dir).toString().replace('\\', '/');
            if (out.stream().noneMatch(r -> r.relative().equals(relative))) out.add(new Root(relative, kind));
        }
    }

    /**
     * The suites {@code jk test -s} can name in this module: the directory suites on disk, then
     * its {@code [test.suites]} declared suites. A manifest that does not parse adds none.
     */
    public static List<String> suites(Path moduleDir) {
        BuildBlock build = build(moduleDir);
        Map<String, DeclaredSuite> declared = build == null ? Map.of() : build.runSuites();
        return TestSuites.available(moduleDir, ModuleLayout.isCompact(moduleDir), declared);
    }

    /** What the module's manifest says of its build; null when it does not parse. */
    private static @Nullable BuildBlock build(Path moduleDir) {
        try {
            return JkBuildParser.parse(ManifestPaths.manifestIn(moduleDir)).build();
        } catch (UserConfigParseException unparsed) {
            throw unparsed; // config.toml's own error, with its position — never this site's fallback
        } catch (IOException | RuntimeException e) {
            return null;
        }
    }

    private static Kind map(ModuleLayout.Kind k) {
        return switch (k) {
            case SOURCE -> Kind.SOURCE;
            case RESOURCE -> Kind.RESOURCE;
            case TEST -> Kind.TEST;
            case TEST_RESOURCE -> Kind.TEST_RESOURCE;
        };
    }
}
