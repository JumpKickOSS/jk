// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static cc.jumpkick.config.TomlTableReader.optionalArray;
import static cc.jumpkick.config.TomlTableReader.optionalBool;
import static cc.jumpkick.config.TomlTableReader.optionalString;
import static cc.jumpkick.config.TomlTableReader.optionalTable;
import static cc.jumpkick.config.TomlTableReader.rejectUnknownKeys;

import cc.jumpkick.model.ImageTable;
import cc.jumpkick.model.JkBuild;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.tomlj.TomlArray;
import org.tomlj.TomlTable;

/**
 * The {@code [image]} table, what any language's image has, with {@code [java.image]}, what only a
 * JVM's has → {@link ImageTable}. A table parser, not a reader: the project
 * document comes from {@link JkBuildParser}, which carries the result as {@link JkBuild#image()},
 * and the user-global one from {@link GlobalConfig#image()}; each owns its file's read and error
 * policy.
 */
public final class ManifestImage {

    private ManifestImage() {}

    /**
     * Merge two {@link ImageTable} layers: {@code project} wins over {@code global} for every
     * field. String fields use the project value when non-blank; list fields use the project value
     * when non-empty; map fields are union-merged with project keys overriding global keys.
     */
    public static ImageTable merge(ImageTable project, ImageTable global) {
        String base = nonBlank(project.base()) != null ? project.base() : global.base();
        String name = nonBlank(project.name()) != null ? project.name() : global.name();
        String user = nonBlank(project.user()) != null ? project.user() : global.user();
        String registry = nonBlank(project.registry()) != null ? project.registry() : global.registry();
        String tag = nonBlank(project.tag()) != null ? project.tag() : global.tag();
        String main = nonBlank(project.main()) != null ? project.main() : global.main();
        List<Integer> ports = !project.ports().isEmpty() ? project.ports() : global.ports();
        List<String> platforms = !project.platforms().isEmpty() ? project.platforms() : global.platforms();
        Map<String, String> env = new LinkedHashMap<>(global.env());
        env.putAll(project.env());
        Map<String, String> trainingEnv = new LinkedHashMap<>(global.trainingEnv());
        trainingEnv.putAll(project.trainingEnv());
        Map<String, String> labels = new LinkedHashMap<>(global.labels());
        labels.putAll(project.labels());
        String dockerExecutable =
                nonBlank(project.dockerExecutable()) != null ? project.dockerExecutable() : global.dockerExecutable();
        String dockerFile = nonBlank(project.dockerFile()) != null ? project.dockerFile() : global.dockerFile();
        Boolean aotCache = project.aotCache() != null ? project.aotCache() : global.aotCache();
        Boolean referrers = project.referrers() != null ? project.referrers() : global.referrers();
        Boolean sigstore = project.sigstore() != null ? project.sigstore() : global.sigstore();
        return new ImageTable(
                base,
                name,
                user,
                ports,
                Map.copyOf(env),
                Map.copyOf(trainingEnv),
                Map.copyOf(labels),
                registry,
                tag,
                platforms,
                main,
                dockerExecutable,
                dockerFile,
                aotCache,
                referrers,
                sigstore);
    }

    /**
     * A workspace member's table over the root's shared keys. The root answers for what is a
     * workspace fact — {@code base}, {@code user}, {@code registry}, {@code tag}, {@code env}, {@code training-env},
     * {@code labels}, {@code platforms}, {@code engine}, {@code aot-cache}, {@code
     * referrers}, {@code sigstore} — and the member's own value wins per key, as it does over the user-global table.
     * What names one image never flows down: {@code name}, {@code main}, {@code ports} and {@code
     * docker-file} stay the member's, so two members cannot inherit one image name and push over
     * each other. A {@code nodeModule} takes neither the root's {@code base} nor its {@code
     * aot-cache}.
     */
    public static ImageTable inheritFromRoot(ImageTable member, ImageTable root, boolean nodeModule) {
        if (root.isEmpty()) return member;
        // A node module's image runs Node.js: the root's JRE base and JVM AOT cache are not its.
        ImageTable shared = new ImageTable(
                nodeModule ? null : root.base(),
                null,
                root.user(),
                List.of(),
                root.env(),
                root.trainingEnv(),
                root.labels(),
                root.registry(),
                root.tag(),
                root.platforms(),
                null,
                root.dockerExecutable(),
                null,
                nodeModule ? null : root.aotCache(),
                root.referrers(),
                root.sigstore());
        return merge(member, shared);
    }

    private static @Nullable String nonBlank(@Nullable String s) {
        return (s != null && !s.isBlank()) ? s : null;
    }

    /** The keys of {@code [image]}: every language's. {@code files} is the core's to read. */
    static final List<String> KEYS = List.of(
            "base",
            "name",
            "user",
            "ports",
            "env",
            "labels",
            "registry",
            "tag",
            "platforms",
            "engine",
            "files",
            "referrers");

    /** The keys of {@code [java.image]}: a JVM image's alone. */
    static final List<String> JAVA_KEYS = List.of("main", "aot-cache", "training-env", "docker-file", "sigstore");

    /** {@link ImageTable#EMPTY} when the document has neither table. */
    static ImageTable parse(TomlTable root) {
        TomlTable image = optionalTable(root, "image", "`image`");
        TomlTable java = optionalTable(JavaTable.of(root), "image", "`java.image`");
        if (image == null && java == null) return ImageTable.EMPTY;
        if (java != null) {
            refuseCoreKeys(java);
            rejectUnknownKeys(java, JAVA_KEYS, "[java.image]");
        }
        if (image != null) rejectUnknownKeys(image, KEYS, "[image]");
        TomlTable core = image == null ? JavaTable.EMPTY : image;
        TomlTable jvm = java == null ? JavaTable.EMPTY : java;
        return new ImageTable(
                optionalString(core, "base", "image.base"),
                optionalString(core, "name", "image.name"),
                user(core),
                optionalIntList(core, "ports"),
                optionalStringMap(core, "env", "image.env"),
                optionalStringMap(jvm, "training-env", "java.image.training-env"),
                optionalStringMap(core, "labels", "image.labels"),
                optionalString(core, "registry", "image.registry"),
                optionalString(core, "tag", "image.tag"),
                optionalStringList(core, "platforms"),
                optionalString(jvm, "main", "java.image.main"),
                optionalString(core, "engine", "image.engine"),
                optionalString(jvm, "docker-file", "java.image.docker-file"),
                optionalBool(jvm, "aot-cache", "java.image.aot-cache"),
                optionalBool(core, "referrers", "image.referrers"),
                optionalBool(jvm, "sigstore", "java.image.sigstore"));
    }

    /** A key every language's image has is written under {@code [image]}. */
    private static void refuseCoreKeys(TomlTable java) {
        for (String key : java.keySet()) {
            String core = key.equals("docker-executable") ? "engine" : key;
            if (KEYS.contains(core)) {
                throw JkBuildParseException.at(
                        java,
                        key,
                        "[java.image] `" + key + "`: every language's image has it; write `" + core
                                + "` under [image]");
            }
        }
    }

    /** {@code image.user}: a name, or a number as TOML writes one. */
    private static @Nullable String user(TomlTable image) {
        return image.get(List.of("user")) instanceof Long uid
                ? uid.toString()
                : optionalString(image, "user", "image.user");
    }

    private static List<String> optionalStringList(TomlTable table, String key) {
        TomlArray arr = optionalArray(table, key, "image." + key);
        if (arr == null) return List.of();
        List<String> result = new ArrayList<>(arr.size());
        for (int i = 0; i < arr.size(); i++) {
            Object element = arr.get(i);
            if (!(element instanceof String s)) {
                throw new JkBuildParseException("expected `image." + key + "` to be a list of strings");
            }
            result.add(s);
        }
        return List.copyOf(result);
    }

    private static List<Integer> optionalIntList(TomlTable table, String key) {
        TomlArray arr = optionalArray(table, key, "image." + key);
        if (arr == null) return List.of();
        List<Integer> result = new ArrayList<>(arr.size());
        for (int i = 0; i < arr.size(); i++) {
            Object element = arr.get(i);
            if (!(element instanceof Long l)) {
                throw new JkBuildParseException("expected `image." + key + "` to be a list of integers");
            }
            result.add(l.intValue());
        }
        return List.copyOf(result);
    }

    private static Map<String, String> optionalStringMap(TomlTable parent, String key, String path) {
        TomlTable t = optionalTable(parent, key, path);
        if (t == null) return Map.of();
        Map<String, String> out = new LinkedHashMap<>();
        for (String k : t.keySet()) {
            Object v = t.get(List.of(k));
            out.put(k, v == null ? "" : v.toString());
        }
        return out;
    }
}
