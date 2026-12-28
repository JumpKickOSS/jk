// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.boot;

import cc.jumpkick.host.DeterministicZip;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.TreeContent;
import cc.jumpkick.plugin.build.PackageIo;
import cc.jumpkick.plugin.build.UniqueFileNames;
import java.io.IOException;
import java.io.OutputStream;
import java.io.Reader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Properties;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.jar.Attributes;
import java.util.jar.JarEntry;
import java.util.jar.JarFile;
import java.util.jar.JarOutputStream;
import java.util.jar.Manifest;
import org.jspecify.annotations.Nullable;

/**
 * Packages a Spring Boot executable jar ({@code JarLauncher} layout: loader, {@code
 * BOOT-INF/classes}, STORED nested libs, classpath/layers index), or an executable war ({@code
 * WarLauncher}, under {@code WEB-INF}). Sorted entries + fixed timestamps.
 */
public final class BootJarPackager {

    /** The packages of Boot's launchers, newest first: they moved to {@code .launch} in 3.2. */
    private static final List<String> LAUNCHER_PACKAGES =
            List.of("org.springframework.boot.loader.launch.", "org.springframework.boot.loader.");

    /** Where an archive has its parts, and what starts it. */
    public enum Layout {
        JAR("BOOT-INF/", "JarLauncher"),
        /** What is provided is in {@code lib-provided}, which the launcher reads and a servlet container does not. */
        WAR("WEB-INF/", "WarLauncher");

        private final String root;
        private final String launcher;

        Layout(String root, String launcher) {
            this.root = root;
            this.launcher = launcher;
        }

        String classes() {
            return root + "classes/";
        }

        String lib() {
            return root + "lib/";
        }

        String providedLib() {
            return root + "lib-provided/";
        }

        String classpathIndex() {
            return root + "classpath.idx";
        }

        String layersIndex() {
            return root + "layers.idx";
        }

        /** Classpath locations Boot's own readers use ({@code BuildProperties}, the sbom actuator). */
        String sbom() {
            return classes() + "META-INF/sbom/application.cdx.json";
        }

        String entry(Lib lib) {
            return (this == WAR && lib.provided() ? providedLib() : lib()) + lib.fileName();
        }
    }

    private static final String LOADER_PREFIX = "org/";

    /** The loader's service registrations that ride along with its classes ({@code nested:} URLs). */
    private static final String SERVICES_PREFIX = "META-INF/services/";

    public Path packageBootJar(BootJarRequest request) throws IOException {
        Layout layout = request.layout();
        String classes = layout.classes();
        String sbom = layout.sbom();
        Files.createDirectories(request.outputJar().getParent());
        Manifest manifest = buildManifest(request);
        DeterministicZip zip = new DeterministicZip(request.timestampEpochSeconds());
        Set<String> dirsWritten = new HashSet<>();

        try (OutputStream out = DeterministicZip.archiveStream(request.outputJar());
                JarOutputStream jos = new JarOutputStream(out)) {
            // The archive's own META-INF directory entry comes first, as Boot's plugins write it.
            zip.writeDir(jos, "META-INF/", dirsWritten);
            zip.writeManifest(jos, manifest);

            // 1. Loader classes exploded at the root — java -jar must find
            //    Main-Class before anything else is resolvable.
            Set<String> written = explodeLoader(jos, request.loaderJar(), zip, dirsWritten);

            // 2. Application classes + resources under BOOT-INF/classes/, then any AOT
            //    output roots (generated classes + GraalVM hint resources) — app files win
            //    on collision, AOT roots in the given order after that. A registration file
            //    several roots carry is merged instead: one root's services would vanish.
            Set<String> classEntries = new HashSet<>();
            List<Path> roots = new ArrayList<>();
            roots.add(request.classesDir());
            roots.addAll(request.aotDirs());
            Map<Path, List<Path>> filesByRoot = new LinkedHashMap<>();
            Map<String, List<Path>> descriptors = new HashMap<>();
            for (Path root : roots) {
                List<Path> files = collectFiles(root);
                files.sort(Comparator.comparing(p -> normalize(root, p)));
                filesByRoot.put(root, files);
                for (Path file : files) {
                    String name = normalize(root, file);
                    if (mergeKind(name) != Merge.NONE)
                        descriptors
                                .computeIfAbsent(name, k -> new ArrayList<>())
                                .add(file);
                }
            }
            for (Map.Entry<Path, List<Path>> rootFiles : filesByRoot.entrySet()) {
                Path root = rootFiles.getKey();
                for (Path file : rootFiles.getValue()) {
                    String name = normalize(root, file);
                    if (name.equals("META-INF/MANIFEST.MF")) continue;
                    if (!TreeContent.isContent(name)) continue;
                    // The SBOM the build renders replaces one a resource put at the same path.
                    if (request.sbom().length > 0 && sbom.equals(classes + name)) continue;
                    if (!classEntries.add(name)) continue;
                    zip.writeParentDirs(jos, classes + name, dirsWritten);
                    List<Path> sources = descriptors.getOrDefault(name, List.of());
                    if (sources.size() > 1) {
                        zip.writeEntry(jos, classes + name, merge(mergeKind(name), sources));
                    } else {
                        zip.writeEntryStreaming(jos, classes + name, Files.newInputStream(file));
                    }
                }
            }

            // 3. Boot-read metadata under BOOT-INF/classes/META-INF (classpath-visible: the sbom
            //    actuator resolves it as a resource; build-info.properties arrives with the classes).
            if (request.sbom().length > 0) {
                zip.writeParentDirs(jos, sbom, dirsWritten);
                zip.writeEntry(jos, sbom, request.sbom());
            }

            // 4. Nested dependency jars — STORED with a precomputed CRC. What Boot does not nest
            //    is no runtime entry here: the plugin's [packaging] table names it.
            List<Lib> nested = request.libs();
            zip.writeParentDirs(jos, layout.lib(), dirsWritten);
            for (Lib lib : nested) {
                String name = layout.entry(lib);
                zip.writeParentDirs(jos, name, dirsWritten);
                zip.writeStored(jos, name, lib.jar());
                written.add(name);
            }

            // 5. The two index files the manifest points at.
            zip.writeEntry(jos, layout.classpathIndex(), classpathIndex(layout, nested));
            zip.writeEntry(jos, layout.layersIndex(), layersIndex(layout, nested));

            // 6. A war's web files, where the build itself wrote nothing.
            if (request.webDir() != null) {
                for (String name : classEntries) written.add(classes + name);
                written.addAll(List.of(sbom, layout.classpathIndex(), layout.layersIndex(), "META-INF/MANIFEST.MF"));
                webFiles(jos, request.webDir(), zip, dirsWritten, written);
            }
        }
        return request.outputJar();
    }

    /** The files of {@code webDir} at the war's root, less those {@code written} already. */
    private static void webFiles(
            JarOutputStream jos, Path webDir, DeterministicZip zip, Set<String> dirsWritten, Set<String> written)
            throws IOException {
        List<Path> files = collectFiles(webDir);
        files.sort(Comparator.comparing(p -> normalize(webDir, p)));
        for (Path file : files) {
            String name = normalize(webDir, file);
            if (written.contains(name) || !TreeContent.isContent(name)) continue;
            zip.writeParentDirs(jos, name, dirsWritten);
            zip.writeEntryStreaming(jos, name, Files.newInputStream(file));
        }
    }

    /** How a registration file several roots carry is combined. */
    private enum Merge {
        NONE,
        LINES,
        FACTORIES
    }

    /**
     * {@code META-INF/services/*} and Spring's {@code META-INF/spring/*.imports} list one name per
     * line; {@code spring.factories} and {@code aot.factories} map a key to a comma list.
     */
    private static Merge mergeKind(String name) {
        if (name.startsWith(SERVICES_PREFIX) && name.indexOf('/', SERVICES_PREFIX.length()) < 0) return Merge.LINES;
        if (name.startsWith("META-INF/spring/") && name.endsWith(".imports")) return Merge.LINES;
        if (name.equals("META-INF/spring.factories") || name.equals("META-INF/spring/aot.factories"))
            return Merge.FACTORIES;
        return Merge.NONE;
    }

    /** Every root's registrations in root order, each once; comments and blank lines dropped. */
    private static byte[] merge(Merge kind, List<Path> sources) throws IOException {
        StringBuilder sb = new StringBuilder();
        if (kind == Merge.LINES) {
            Set<String> lines = new LinkedHashSet<>();
            for (Path source : sources) {
                for (String line : Files.readAllLines(source, StandardCharsets.UTF_8)) {
                    int hash = line.indexOf('#');
                    String entry = (hash < 0 ? line : line.substring(0, hash)).strip();
                    if (!entry.isEmpty()) lines.add(entry);
                }
            }
            for (String line : lines) sb.append(line).append('\n');
        } else {
            Map<String, Set<String>> factories = new TreeMap<>();
            for (Path source : sources) {
                Properties props = new Properties();
                try (Reader in = Files.newBufferedReader(source, StandardCharsets.UTF_8)) {
                    props.load(in);
                }
                for (String key : new TreeSet<>(props.stringPropertyNames())) {
                    Set<String> values = factories.computeIfAbsent(key.strip(), k -> new LinkedHashSet<>());
                    for (String value : props.getProperty(key).split(",")) {
                        if (!value.isBlank()) values.add(value.strip());
                    }
                }
            }
            factories.forEach((key, values) ->
                    sb.append(key).append('=').append(String.join(",", values)).append('\n'));
        }
        return sb.toString().getBytes(StandardCharsets.UTF_8);
    }

    /** {@code classpath.idx}: one {@code - "BOOT-INF/lib/…jar"} line per nested jar, in order. */
    private static byte[] classpathIndex(Layout layout, List<Lib> libs) {
        StringBuilder sb = new StringBuilder();
        for (Lib lib : libs) {
            sb.append("- \"").append(layout.entry(lib)).append("\"\n");
        }
        return sb.toString().getBytes(StandardCharsets.UTF_8);
    }

    /**
     * {@code layers.idx} in Boot's default layer order (least- to most-frequently changing):
     * dependencies, spring-boot-loader, snapshot-dependencies, application. Empty layers still
     * appear — {@code jarmode tools list-layers} prints every declared layer.
     */
    private static byte[] layersIndex(Layout layout, List<Lib> libs) {
        StringBuilder sb = new StringBuilder();
        sb.append("- \"dependencies\":\n");
        for (Lib lib : libs) {
            if (!lib.snapshot()) sb.append("  - \"").append(layout.entry(lib)).append("\"\n");
        }
        sb.append("- \"spring-boot-loader\":\n");
        sb.append("  - \"").append(LOADER_PREFIX).append("\"\n");
        sb.append("- \"snapshot-dependencies\":\n");
        for (Lib lib : libs) {
            if (lib.snapshot()) sb.append("  - \"").append(layout.entry(lib)).append("\"\n");
        }
        sb.append("- \"application\":\n");
        sb.append("  - \"").append(layout.classes()).append("\"\n");
        sb.append("  - \"").append(layout.classpathIndex()).append("\"\n");
        sb.append("  - \"").append(layout.layersIndex()).append("\"\n");
        sb.append("  - \"META-INF/\"\n");
        return sb.toString().getBytes(StandardCharsets.UTF_8);
    }

    /**
     * Copy the loader jar's classes and its {@code META-INF/services} registrations to the boot
     * jar's root, exactly the entries Boot's own plugins copy. The launcher registers a {@code
     * nested:} filesystem through {@code java.nio.file.spi.FileSystemProvider}, so that service
     * file is load-bearing; the loader's manifest, licence and notice are not and are dropped.
     * Answers the entries' names.
     */
    private static Set<String> explodeLoader(
            JarOutputStream jos, Path loaderJar, DeterministicZip zip, Set<String> dirsWritten) throws IOException {
        Set<String> names = new HashSet<>();
        try (JarFile jf = new JarFile(loaderJar.toFile(), false)) {
            List<JarEntry> entries = new ArrayList<>();
            jf.stream().filter(e -> !e.isDirectory()).forEach(entries::add);
            entries.sort(Comparator.comparing(JarEntry::getName));
            for (JarEntry e : entries) {
                String name = e.getName();
                if (!name.endsWith(".class") && !name.startsWith(SERVICES_PREFIX)) continue;
                zip.writeParentDirs(jos, name, dirsWritten);
                zip.writeEntryStreaming(jos, name, jf.getInputStream(e));
                names.add(name);
            }
        }
        return names;
    }

    /** The launcher the release's own loader holds. */
    private static String launcher(Path loaderJar, Layout layout) throws IOException {
        try (JarFile jf = new JarFile(loaderJar.toFile(), false)) {
            for (String of : LAUNCHER_PACKAGES) {
                String name = of + layout.launcher;
                if (jf.getEntry(name.replace('.', '/') + ".class") != null) return name;
            }
        }
        throw new IOException(loaderJar.getFileName() + " holds no " + layout.launcher + " of Spring Boot");
    }

    /**
     * Boot's launcher attributes in the order its plugins write them, then {@code [java.manifest]}
     * entries by name: the request holds them in a per-JVM iteration order, and the order is part
     * of the jar's bytes.
     */
    private static Manifest buildManifest(BootJarRequest request) throws IOException {
        Layout layout = request.layout();
        Manifest manifest = new Manifest();
        Attributes attrs = manifest.getMainAttributes();
        attrs.put(Attributes.Name.MANIFEST_VERSION, "1.0");
        attrs.put(Attributes.Name.MAIN_CLASS, launcher(request.loaderJar(), layout));
        attrs.put(new Attributes.Name("Start-Class"), request.startClass());
        attrs.put(new Attributes.Name("Spring-Boot-Version"), request.bootVersion());
        attrs.put(new Attributes.Name("Spring-Boot-Classes"), layout.classes());
        attrs.put(new Attributes.Name("Spring-Boot-Lib"), layout.lib());
        if (layout == Layout.WAR) attrs.put(new Attributes.Name("Spring-Boot-Lib-Provided"), layout.providedLib());
        attrs.put(new Attributes.Name("Spring-Boot-Classpath-Index"), layout.classpathIndex());
        attrs.put(new Attributes.Name("Spring-Boot-Layers-Index"), layout.layersIndex());
        if (request.sbom().length > 0) {
            attrs.put(new Attributes.Name("Sbom-Format"), "CycloneDX");
            attrs.put(new Attributes.Name("Sbom-Location"), layout.sbom());
        }
        for (Map.Entry<String, String> e : new TreeMap<>(request.attributes()).entrySet()) {
            if (e.getKey() == null || e.getKey().isBlank() || e.getValue() == null) continue;
            attrs.put(new Attributes.Name(e.getKey()), e.getValue());
        }
        return manifest;
    }

    private static List<Path> collectFiles(Path root) throws IOException {
        List<Path> result = new ArrayList<>();
        // // Attributes from the walk instead of a stat per entry (via's owner).
        PathUtil.forEachRegularFile(root, (file, attrs) -> result.add(file));
        return result;
    }

    private static String normalize(Path root, Path file) {
        return PathUtil.slashedUnder(root, file);
    }

    /**
     * One nested jar: its {@code BOOT-INF/lib} file name (original {@code artifact-version.jar},
     * never a CAS hash), the file to copy, whether it lands in the {@code snapshot-dependencies}
     * layer, and the coordinate group that disambiguates it from a same-named artifact in another
     * group ({@code ""} for a workspace sibling, which has no coordinate). {@code provided}: a war
     * has it apart ({@link Layout#WAR}).
     */
    public record Lib(String fileName, Path jar, boolean snapshot, String group, boolean provided) {

        public Lib(String fileName, Path jar, boolean snapshot, String group) {
            this(fileName, jar, snapshot, group, false);
        }

        public Lib {
            Objects.requireNonNull(fileName, "fileName");
            Objects.requireNonNull(jar, "jar");
            group = group == null ? "" : group;
        }
    }

    /**
     * Inputs for {@link #packageBootJar(BootJarRequest)}.
     *
     * @param sbom CycloneDX JSON bytes (see the engine's {@code CycloneDxSbom}); empty = no SBOM
     * @param aotDirs Spring AOT output roots (generated classes / hint resources) merged into
     *     {@code BOOT-INF/classes} after the app's own files
     * @param webDir the web files a war has at its root; null: none
     */
    public record BootJarRequest(
            Layout layout,
            Path classesDir,
            List<Lib> libs,
            Path loaderJar,
            Path outputJar,
            String startClass,
            String bootVersion,
            Map<String, String> attributes,
            byte[] sbom,
            List<Path> aotDirs,
            @Nullable Path webDir,
            long timestampEpochSeconds) {

        /** An executable jar. */
        public BootJarRequest(
                Path classesDir,
                List<Lib> libs,
                Path loaderJar,
                Path outputJar,
                String startClass,
                String bootVersion,
                Map<String, String> attributes,
                byte[] sbom,
                List<Path> aotDirs,
                long timestampEpochSeconds) {
            this(
                    Layout.JAR,
                    classesDir,
                    libs,
                    loaderJar,
                    outputJar,
                    startClass,
                    bootVersion,
                    attributes,
                    sbom,
                    aotDirs,
                    null,
                    timestampEpochSeconds);
        }

        /** This jar as {@code io} asks for it: a war over its web files where that is the artifact. */
        public BootJarRequest askedBy(PackageIo io) {
            if (!io.artifactPath().toString().endsWith(".war")) return this;
            return new BootJarRequest(
                    Layout.WAR,
                    classesDir,
                    libs,
                    loaderJar,
                    outputJar,
                    startClass,
                    bootVersion,
                    attributes,
                    sbom,
                    aotDirs,
                    io.extra("webapp").orElse(null),
                    timestampEpochSeconds);
        }

        public BootJarRequest {
            Objects.requireNonNull(classesDir, "classesDir");
            Objects.requireNonNull(loaderJar, "loaderJar");
            Objects.requireNonNull(outputJar, "outputJar");
            Objects.requireNonNull(startClass, "startClass");
            requireResolvedVersion(bootVersion);
            libs = libs == null ? List.of() : dedupeFileNames(libs);
            attributes = attributes == null ? Map.of() : Map.copyOf(attributes);
            aotDirs = aotDirs == null ? List.of() : List.copyOf(aotDirs);
        }

        /**
         * {@code Spring-Boot-Version} is a version a consumer reads, so a selector may not reach
         * it. The declared {@code version} key is a selector — {@code latest}, {@code ^4},
         * {@code =4.1.0} — and writing it verbatim shipped jars announcing
         * {@code Spring-Boot-Version: latest}. The resolved closure is the only admissible source
         * ({@link BootJarInputs}); this refuses the spellings that are unambiguously selectors.
         *
         * <p>It cannot refuse all of them: a bare major line ({@code 4}) is a caret floor to the
         * resolver and a legal Maven version to everyone else, and no shape check can separate the
         * two. That is precisely why the value must be resolved rather than validated.
         */
        private static void requireResolvedVersion(String bootVersion) {
            Objects.requireNonNull(bootVersion, "bootVersion");
            if (bootVersion.isBlank() || bootVersion.equals("latest") || !bootVersion.matches("[\\w.+-]+")) {
                throw new IllegalArgumentException(
                        "Spring-Boot-Version must be a resolved version, not \"" + bootVersion + "\"");
            }
        }

        /** {@code libs} under names of their own ({@link UniqueFileNames}): nested entries must be unique. */
        private static List<Lib> dedupeFileNames(List<Lib> libs) {
            UniqueFileNames names = new UniqueFileNames();
            List<Lib> out = new ArrayList<>(libs.size());
            for (Lib lib : libs) {
                String name = names.take(lib.fileName(), lib.group());
                out.add(
                        name.equals(lib.fileName())
                                ? lib
                                : new Lib(name, lib.jar(), lib.snapshot(), lib.group(), lib.provided()));
            }
            return List.copyOf(out);
        }
    }
}
