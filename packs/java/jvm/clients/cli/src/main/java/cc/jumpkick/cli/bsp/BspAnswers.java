// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.cli.bsp;

import cc.jumpkick.ide.BspConnectionFile;
import cc.jumpkick.ide.IdeSourceRoots;
import cc.jumpkick.jsonl.JsonFields;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.wire.protocol.IdeWireModel;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * Every answer {@link BspServer} gives about a model, computed at once, for a BSP server that is
 * not this one (jkd's, in Go, which knows no language): the {@code build/initialize} result, the
 * {@code workspace/buildTargets} result and, per request method, each target's item, made by the
 * same builders this server uses ({@link BspTargets}, {@link BspSources}, {@link
 * BspTargetOptions}). Also each target's module directory and source roots, so that server can
 * route a compile and answer {@code buildTarget/inverseSources} itself.
 */
public final class BspAnswers {

    private BspAnswers() {}

    /** The answers as one JSON object: {@code initialize}, {@code buildTargets}, {@code items}, {@code modules}, {@code sourceRoots}. */
    public static String json(IdeWireModel model, Path projectDir) {
        String rootUri = BspServer.pathUri(projectDir);
        Map<String, Map<String, String>> items = new LinkedHashMap<>();
        Map<String, String> modules = new LinkedHashMap<>();
        Map<String, List<String>> roots = new LinkedHashMap<>();
        for (int i = 0; i < BspTargetOptions.moduleCount(model); i++) {
            String tid = rootUri + "#" + BspTargetOptions.targetName(model, i);
            Path dir = BspTargetOptions.moduleDir(model, i, projectDir);
            modules.put(tid, dir.toString());
            put(items, "buildTarget/sources", tid, BspSources.sourcesItem(tid, dir, model, i));
            put(items, "buildTarget/resources", tid, BspSources.resourcesItem(tid, dir));
            put(items, "buildTarget/dependencySources", tid, BspTargetOptions.dependencySourcesItem(tid, model, i));
            put(items, "buildTarget/dependencyModules", tid, BspServer.dependencyModulesItem(tid, model, i));
            put(items, "buildTarget/outputPaths", tid, BspServer.outputPathsItem(tid, model, i));
            put(items, "buildTarget/javacOptions", tid, BspTargetOptions.javacOptionsItem(tid, model, i));
            put(
                    items,
                    "buildTarget/jvmRunEnvironment",
                    tid,
                    BspTargetOptions.jvmEnvironmentItem(tid, model, i, dir, false));
            put(
                    items,
                    "buildTarget/jvmTestEnvironment",
                    tid,
                    BspTargetOptions.jvmEnvironmentItem(tid, model, i, dir, true));
            if (model.scalaVersionOf(i) != null) {
                put(items, "buildTarget/scalacOptions", tid, BspTargetOptions.scalacOptionsItem(tid, model, i));
                put(
                        items,
                        "buildTarget/scalaMainClasses",
                        tid,
                        BspTargetOptions.scalaMainClassesItem(tid, model, i, dir));
                put(items, "buildTarget/scalaTestClasses", tid, BspTargetOptions.scalaTestClassesItem(tid));
            }
            for (String suite : IdeSourceRoots.suites(dir)) {
                if (TestSuites.DEFAULT.equals(suite)) continue;
                String sid = tid + BspTargets.SUITE_SEPARATOR + suite;
                modules.put(sid, dir.toString());
                put(
                        items,
                        "buildTarget/jvmTestEnvironment",
                        sid,
                        BspTargetOptions.jvmEnvironmentItem(sid, model, i, dir, true));
            }
            List<String> r = new ArrayList<>();
            for (IdeSourceRoots.Root root : IdeSourceRoots.of(dir)) {
                if (!root.resource()) r.add(dir.resolve(root.relative()).toString());
            }
            roots.put(tid, r);
        }
        JsonFields itemsJson = JsonFields.object();
        items.forEach((method, byTarget) -> {
            JsonFields t = JsonFields.object();
            byTarget.forEach(t::token);
            itemsJson.token(method, t.finish());
        });
        JsonFields modulesJson = JsonFields.object();
        modules.forEach(modulesJson::string);
        JsonFields rootsJson = JsonFields.object();
        roots.forEach(rootsJson::array);
        return JsonFields.object()
                .token("initialize", BspServer.initializeResultJson(BspConnectionFile.languages(model)))
                .token("buildTargets", BspTargets.json(model, projectDir, model.rootName()))
                .array("languages", BspConnectionFile.languages(model))
                .token("items", itemsJson.finish())
                .token("modules", modulesJson.finish())
                .token("sourceRoots", rootsJson.finish())
                .finish();
    }

    private static void put(Map<String, Map<String, String>> items, String method, String tid, String item) {
        items.computeIfAbsent(method, k -> new LinkedHashMap<>()).put(tid, item);
    }
}
