// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.WorkingDirectory;
import cc.jumpkick.jsonl.JsonFields;
import cc.jumpkick.model.JkVersion;
import cc.jumpkick.wire.protocol.IdeWireModel;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * The JSON pieces of the Build Server Protocol answers {@link BspAnswers} computes for jkd's BSP
 * server: the identifier envelopes, the {@code build/initialize} result, and the per-target items
 * that need no more than the model.
 */
final class BspJson {

    /** BSP's {@code SourceItemKind} and {@code OutputPathItemKind} for a directory; 1 is a file. */
    static final int DIRECTORY = 2;

    private BspJson() {}

    /** The {@code build/initialize} result: server identity and what it serves beyond the core requests. */
    static String initializeResultJson(List<String> languages) {
        String provider = JsonFields.object().array("languageIds", languages).finish();
        return JsonFields.object()
                .string("displayName", "jk")
                .string("version", JkVersion.VERSION)
                .string("bspVersion", "2.1.0")
                .token(
                        "capabilities",
                        JsonFields.object()
                                .token("compileProvider", provider)
                                .token("testProvider", provider)
                                .token("runProvider", provider)
                                .bool("inverseSourcesProvider", true)
                                .bool("resourcesProvider", true)
                                .bool("jvmRunEnvironmentProvider", true)
                                .bool("jvmTestEnvironmentProvider", true)
                                .bool("canReload", true)
                                .finish())
                .finish();
    }

    /** A per-target result item opened with its {@code target} identifier, for the fields that follow. */
    static JsonFields itemFor(String tid) {
        return JsonFields.object().token("target", uriJson(tid));
    }

    /** {@code {"uri":…}} — the BSP identifier envelope every target and document carries. */
    static String uriJson(String uri) {
        return JsonFields.object().string("uri", uri).finish();
    }

    /** A JSON array of already-encoded objects. */
    static String arrayOf(List<String> encodedObjects) {
        return "[" + String.join(",", encodedObjects) + "]";
    }

    static String pathUri(Path p) {
        return WorkingDirectory.resolve(p).toUri().toString();
    }

    /** {@code DependencyModulesItem}: module {@code i}'s own libraries, each with its sources jar when the model holds one. */
    static String dependencyModulesItem(String tid, IdeWireModel model, int i) {
        List<String> names = model.libNames() != null ? model.libNames() : List.of();
        List<String> sources = model.libSources() != null ? model.libSources() : List.of();
        List<String> modules = new ArrayList<>();
        for (int j : BspTargetOptions.libraries(model, i)) {
            Path p = BspTargetOptions.libraryJar(model, j);
            String name =
                    j < names.size() && names.get(j) != null && !names.get(j).isBlank()
                            ? names.get(j)
                            : p.getFileName().toString();
            List<String> artifacts = new ArrayList<>();
            artifacts.add(artifactJson(pathUri(p), ""));
            String src = j < sources.size() ? sources.get(j) : null;
            if (src != null && !src.isBlank()) artifacts.add(artifactJson(pathUri(Path.of(src)), "sources"));
            modules.add(JsonFields.object()
                    .string("name", name)
                    .string("version", "")
                    .string("dataKind", "maven")
                    .token(
                            "data",
                            JsonFields.object()
                                    .token("artifacts", arrayOf(artifacts))
                                    .finish())
                    .finish());
        }
        return itemFor(tid).token("modules", arrayOf(modules)).finish();
    }

    private static String artifactJson(String uri, String classifier) {
        return JsonFields.object()
                .string("uri", uri)
                .string("classifier", classifier)
                .finish();
    }

    /** {@code OutputPathsItem}: module {@code i}'s main and test class directories. */
    static String outputPathsItem(String tid, IdeWireModel model, int i) {
        List<String> outs = new ArrayList<>();
        addOutput(outs, model.classesDirs(), i);
        addOutput(outs, model.testClassesDirs(), i);
        return JsonFields.object()
                .token("target", uriJson(tid))
                .token("outputPaths", arrayOf(outs))
                .finish();
    }

    private static void addOutput(List<String> outs, @Nullable List<String> dirs, int index) {
        if (dirs == null || index < 0 || index >= dirs.size()) return;
        String d = dirs.get(index);
        if (d == null || d.isBlank()) return;
        outs.add(JsonFields.object()
                .string("uri", pathUri(Path.of(d)))
                .number("kind", DIRECTORY)
                .finish());
    }
}
