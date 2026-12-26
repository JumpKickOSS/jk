// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.JavacLevel;
import cc.jumpkick.host.ModuleDescriptors;
import cc.jumpkick.host.ModulePath;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.java.compiler.JavaCompileJob;
import cc.jumpkick.java.compiler.ZincJavaCompiler;
import java.io.IOException;
import java.lang.module.ModuleDescriptor;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.function.IntFunction;
import java.util.jar.Attributes;
import org.jspecify.annotations.Nullable;

/**
 * A multi-release module's versioned classes ({@code [java.multi-release]}, jk's {@code
 * compile-versions}): each entry's sources compiled after the main classes, at its {@code
 * --release} raised to the module's, against the lower releases' classes and the main classes,
 * into {@code META-INF/versions/<release>/} of the classes tree, as Maven's compiler plugin lays
 * out a multi-release build. The jar is then a multi-release jar as it is; the tests and the
 * compiles that read the tree read it as a JDK reads such a jar ({@link #classpath}). Each
 * entry's graph facts join the main compile's report ({@link GraphFacts.Session#beside}).
 */
final class Versions {

    static final String VERSIONS_DIR = "META-INF/versions";

    /** The jar attribute a JDK needs before it reads {@code META-INF/versions/}. */
    static final String MULTI_RELEASE = Attributes.Name.MULTI_RELEASE.toString();

    private Versions() {}

    /** One entry's compile, failed: its diagnostics are the compile's. */
    record Result(boolean ok, List<ZincJavaCompiler.Diag> diagnostics, int compiled) {}

    /**
     * Compile every entry of {@code versions} (the plan's spec: release, compileRelease) into
     * {@code classes}, lowest release first; stops at the first that fails. {@code sources} gives
     * each release's sources (its input role), {@code spec} the compile's.
     */
    static Result compile(
            List<Map<String, Object>> versions,
            IntFunction<List<Path>> sources,
            Path classes,
            List<Path> classpath,
            List<String> args,
            Map<String, Object> spec,
            List<Path> processorPath,
            Path scratch,
            PackWorkerMain.Exec x)
            throws IOException {
        Path root = classes.resolve(VERSIONS_DIR);
        PathUtil.deleteRecursively(root);
        List<ZincJavaCompiler.Diag> diags = new ArrayList<>();
        List<Path> lower = new ArrayList<>();
        int compiled = 0;
        List<Map<String, Object>> ordered = new ArrayList<>(versions);
        ordered.sort((a, b) -> Long.compare(J.num(a, "release", 0), J.num(b, "release", 0)));
        for (Map<String, Object> v : ordered) {
            int release = (int) J.num(v, "release", 0);
            int at = (int) J.num(v, "compileRelease", release);
            List<Path> srcs = sources.apply(release);
            if (srcs.isEmpty()) {
                x.event(
                        "diagnostic",
                        J.obj(
                                "diagnostic",
                                J.obj(
                                        "severity",
                                        "warning",
                                        "code",
                                        "java:multi-release",
                                        "message",
                                        "[java.multi-release] " + release + " finds no .java sources; the jar gets no "
                                                + VERSIONS_DIR + "/" + release)));
                continue;
            }
            List<Path> cp = new ArrayList<>(lower.reversed());
            cp.add(classes);
            cp.addAll(classpath);
            // Each entry compiles at its own --release, whatever level the main compile's args set.
            List<String> options = new ArrayList<>(stamped(JavacLevel.withoutLevel(args), srcs, spec));
            Path moduleInfo = moduleInfo(srcs);
            ModulePath.Declared module = moduleInfo == null ? null : ModulePath.declared(moduleInfo);
            if (module != null) {
                // The entry's descriptor is the module the main classes form: they patch it (with
                // the descriptor's own root, where javac looks for the module's sources, as
                // Maven's -sourcepath gives it), and it reads the classpath the main classes were
                // compiled against.
                options.add("--patch-module");
                options.add(module.name() + "=" + classes.toAbsolutePath() + Classpaths.SEPARATOR
                        + moduleInfo.toAbsolutePath().getParent());
                options.add("--add-reads");
                options.add(module.name() + "=ALL-UNNAMED");
                cp = modularSiblings(cp, at, options);
            }
            Path out = scratch.resolve("versions-" + release);
            PathUtil.deleteRecursively(out);
            Files.createDirectories(out);
            ZincJavaCompiler.Result r;
            GraphFacts.Session facts = GraphFacts.Session.beside(x, out);
            try {
                r = ZincJavaCompiler.compileResident(new JavaCompileJob(
                        srcs,
                        cp,
                        out,
                        scratch.resolve("state-" + release),
                        scratch.resolve("gen-" + release),
                        at,
                        options,
                        processorPath));
                if (facts != null && r.success()) facts.passed(srcs);
            } finally {
                if (facts != null) facts.close();
            }
            diags.addAll(r.diagnostics());
            if (!r.success()) return new Result(false, diags, compiled);
            compiled += r.compiledSources().size();
            Path into = root.resolve(Integer.toString(release));
            PathUtil.copyTree(out, into);
            lower.add(into);
        }
        return new Result(true, diags, compiled);
    }

    /** The spec's item and the key's: the version javac stamps into a compile's module descriptor. */
    static final String MODULE_VERSION = "moduleVersion";

    private static final String MODULE_VERSION_FLAG = "--module-version";

    /**
     * The version a module descriptor under one of {@code roots} (member-relative) is stamped with:
     * the member's, as Maven's compiler plugin stamps it and {@code Module.getDescriptor().version()}
     * then says. Null without a descriptor (so a version alone compiles nothing again), when {@code
     * args} name one, or for a version no module may have. Where it looked goes to {@code picked}.
     */
    static @Nullable String moduleVersion(
            Members.Member m, List<String> roots, List<String> args, Planner.Picked picked) {
        boolean declared = false;
        for (String root : roots) {
            Path descriptor = m.dir().resolve(root).resolve(MemberActions.MODULE_INFO);
            picked.readFiles.add(descriptor.normalize().toString());
            declared |= Files.isRegularFile(descriptor);
        }
        if (!declared) return null;
        for (String a : args) if (a.startsWith(MODULE_VERSION_FLAG)) return null;
        try {
            return ModuleDescriptor.Version.parse(m.version()).toString();
        } catch (IllegalArgumentException none) {
            return null;
        }
    }

    /**
     * {@code args}, with the spec's {@link #MODULE_VERSION} when {@code sources} hold a module
     * descriptor: javac refuses the flag at a release without modules, where a multi-release
     * module's main sources may be compiled.
     */
    static List<String> stamped(List<String> args, List<Path> sources, Map<String, Object> spec) {
        String version = J.str(spec, MODULE_VERSION);
        if (version == null || moduleInfo(sources) == null) return args;
        List<String> out = new ArrayList<>(args);
        out.add(MODULE_VERSION_FLAG);
        out.add(version);
        return out;
    }

    /** The {@code module-info.java} among {@code sources}, or null when they have none. */
    static @Nullable Path moduleInfo(List<Path> sources) {
        for (Path s : sources) {
            Path name = s.getFileName();
            if (name != null && name.toString().equals(MemberActions.MODULE_INFO)) return s;
        }
        return null;
    }

    /**
     * {@code cp} for a modular compile at {@code release}: a classes tree whose module descriptor
     * is a versioned one (a multi-release sibling: {@code META-INF/versions/<n>/module-info.class})
     * is read as javac reads such a jar, the versioned tree in its place (so the module is found)
     * patched by the tree (so its classes are).
     */
    static List<Path> modularSiblings(List<Path> cp, int release, List<String> options) {
        List<Path> out = new ArrayList<>();
        for (Path entry : cp) {
            Path versioned = Files.isRegularFile(entry.resolve("module-info.class"))
                    ? null
                    : versionedDescriptor(entry, release);
            if (versioned == null) {
                out.add(entry);
                continue;
            }
            ModulePath.Declared d = compiledName(versioned);
            out.add(versioned);
            if (d != null) {
                options.add("--patch-module");
                options.add(d.name() + "=" + entry.toAbsolutePath());
            }
            out.add(entry);
        }
        return out;
    }

    /** The highest {@code META-INF/versions/<n>} of {@code tree} at or below {@code release} holding a module descriptor. */
    static @Nullable Path versionedDescriptor(Path tree, int release) {
        for (Map.Entry<Integer, Path> e :
                versionDirs(tree, release).descendingMap().entrySet()) {
            if (Files.isRegularFile(e.getValue().resolve("module-info.class"))) return e.getValue();
        }
        return null;
    }

    /**
     * The module a compiled descriptor directory names (read from its {@code module-info.class}:
     * the directory holds no packages of its own, so it is no module a finder would accept).
     */
    private static ModulePath.@Nullable Declared compiledName(Path dir) {
        return ModuleDescriptors.of(dir)
                .map(d -> new ModulePath.Declared(d.name(), Set.of()))
                .orElse(null);
    }

    /** {@code tree}'s {@code META-INF/versions/<n>} directories with {@code n <= release}, by n. */
    static TreeMap<Integer, Path> versionDirs(Path tree, int release) {
        TreeMap<Integer, Path> out = new TreeMap<>();
        Path root = tree.resolve(VERSIONS_DIR);
        if (!Files.isDirectory(root)) return out;
        try {
            PathUtil.forEachChild(root, (c, attrs) -> {
                try {
                    int n = Integer.parseInt(String.valueOf(c.getFileName()));
                    if (n <= release && attrs.isDirectory()) out.put(n, c);
                } catch (NumberFormatException notARelease) {
                    // not a release directory
                }
                return true;
            });
        } catch (IOException unreadable) {
            return out;
        }
        return out;
    }

    /**
     * A test JVM's classpath on a JDK of {@code feature}: each classes tree's versioned
     * directories that JDK would read from the jar ahead of the tree, highest release first. A
     * directory on a classpath has no {@code META-INF/versions} lookup of its own, so the order
     * gives the suite the classes the packaged jar would (jk's PlannerVersions.launchClasspath).
     */
    static List<String> classpath(List<String> cp, int feature) {
        List<String> out = new ArrayList<>();
        for (String e : cp) {
            Path p = Path.of(e);
            if (Files.isDirectory(p)) {
                for (Path v : versionDirs(p, feature).descendingMap().values()) {
                    if (!out.contains(v.toString())) out.add(v.toString());
                }
            }
            if (!out.contains(e)) out.add(e);
        }
        return out;
    }

    /** Whether a classes tree has versioned classes, so its jar is a multi-release jar. */
    static boolean multiRelease(Path classes) {
        return !versionDirs(classes, Integer.MAX_VALUE).isEmpty();
    }
}
