// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.PathUtil;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.layout.ResourceFilter;
import cc.jumpkick.model.BuildBlock;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;

/**
 * A member's {@code [java.resources] source-templates} (Maven's templating-maven-plugin {@code
 * filter-sources}, a replacer execution writing a {@code .java} from a {@code .java.in}; {@link
 * BuildBlock.SourceTemplate}) as one action ahead of the main compile, {@code java:source-templates}:
 * keyed by the templates' files, the entries and the values they expand to, its output a tree of
 * Java sources the compile takes as generated sources.
 */
final class SourceTemplates {

    static final String KIND = "java:source-templates";

    /** The worker op. */
    static final String OP = "source-templates";

    /** The input role of a template's files. */
    private static final String ROLE = "template";

    /** The output: the generated sources' root. */
    private static final String OUTPUT = "java";

    private SourceTemplates() {}

    /**
     * The action, added to {@code out}, and its tree as a generated-sources input of the compile
     * (added to {@code compileInputs}); nothing when the member declares no templates.
     */
    static void plan(
            Members.Member m,
            String prefix,
            String code,
            String toolchain,
            List<Object> compileInputs,
            List<Object> out) {
        BuildBlock.Resources r = m.build().build().resources();
        if (r.sourceTemplates().isEmpty()) return;
        List<Object> ins = new ArrayList<>();
        List<Object> entries = new ArrayList<>();
        for (BuildBlock.SourceTemplate t : r.sourceTemplates()) {
            String from = slashed(t.from());
            ins.add(J.obj("role", ROLE, "glob", t.to() == null ? from + "/**" : from));
            entries.add(J.obj("from", from, "to", t.to(), "replace", new LinkedHashMap<String, Object>(t.replace())));
        }
        Map<String, Object> spec = J.obj(
                "op",
                OP,
                "templates",
                entries,
                "values",
                new LinkedHashMap<String, Object>(ResourceFilter.values(m.build())),
                "delimiters",
                new ArrayList<Object>(r.delimiters()));
        String id = prefix + KIND;
        out.add(J.obj(
                "id",
                id,
                "member",
                m.id(),
                "kind",
                KIND,
                "label",
                "source templates",
                "stage",
                "generate",
                "inputs",
                ins,
                "outputs",
                J.list(J.obj("name", OUTPUT, "path", "source-templates", "kind", "dir")),
                "toolchain",
                toolchain,
                "key",
                Planner.key(code, "templates", MiniJson.write(spec)),
                "run",
                J.obj("worker", J.obj("pool", PackWorkerMain.POOL_JAVAC, "spec", spec))));
        compileInputs.add(J.obj("role", Plugins.ROLE_GENERATED_SOURCES, "action", id, "output", OUTPUT));
    }

    /** The op: every template expanded below the output, and a warning per name left unexpanded. */
    static PackWorkerMain.Outcome run(PackWorkerMain.Exec x, Map<String, Object> spec) throws IOException {
        Path root = x.output(OUTPUT);
        Files.createDirectories(root);
        Map<String, String> values = new LinkedHashMap<>();
        J.map(spec, "values").forEach((k, v) -> values.put(k, String.valueOf(v)));
        ResourceFilter filter = ResourceFilter.of(J.strs(spec, "delimiters"));
        Path cwd = x.cwd().normalize();
        List<Path> files = x.inputs(ROLE);
        Set<Path> unclaimed = new LinkedHashSet<>(files);
        Set<String> unresolved = new TreeSet<>();
        for (Map<String, Object> t : J.maps(spec, "templates")) {
            Path from = PathUtil.resolveSlashed(cwd, J.str(t, "from", "")).normalize();
            String to = J.str(t, "to");
            Map<String, String> replace = new LinkedHashMap<>();
            J.map(t, "replace").forEach((k, v) -> replace.put(k, String.valueOf(v)));
            for (Path f : files) {
                Path file = f.normalize();
                Path rel;
                if (to != null) {
                    if (!file.equals(from)) continue;
                    rel = root.relativize(PathUtil.resolveSlashed(root, to));
                } else {
                    if (!file.startsWith(from)) continue;
                    rel = from.relativize(file);
                }
                unclaimed.remove(f);
                byte[] bytes = Files.readAllBytes(file);
                byte[] text = replace.isEmpty()
                        ? filter.filter(String.valueOf(file.getFileName()), bytes, values, unresolved)
                        : replaced(bytes, replace, filter, values, unresolved);
                Path dest = root.resolve(rel).normalize();
                if (!dest.startsWith(root)) {
                    return failed(
                            x,
                            "source template " + J.str(t, "from", "") + ": " + rel
                                    + " lands outside the generated sources");
                }
                Files.createDirectories(dest.getParent());
                Files.write(dest, text);
            }
            if (to != null && !Files.isRegularFile(from)) {
                return failed(
                        x,
                        "source template " + J.str(t, "from", "") + " is not a file; [java.resources] source-templates"
                                + " names a file with to = and a directory without it");
            }
        }
        if (!unclaimed.isEmpty()) {
            return failed(x, "source template files under none of the templates: " + unclaimed);
        }
        if (!unresolved.isEmpty()) {
            x.event(
                    "diagnostic",
                    J.obj(
                            "diagnostic",
                            J.obj(
                                    "severity", "warning",
                                    "code", "java:source-templates",
                                    "message",
                                            "source templates: no value for " + String.join(", ", unresolved)
                                                    + "; left as written (set them under [java.resources.properties])")));
        }
        return new PackWorkerMain.Outcome("succeeded", 0, J.list(J.obj("name", OUTPUT)), 0);
    }

    /** {@code bytes} with each token replaced literally by its value, the value expanded first. */
    private static byte[] replaced(
            byte[] bytes,
            Map<String, String> replace,
            ResourceFilter filter,
            Map<String, String> values,
            Set<String> unresolved) {
        String text = new String(bytes, StandardCharsets.UTF_8);
        for (Map.Entry<String, String> e : replace.entrySet()) {
            String value = new String(
                    filter.filter("value.txt", e.getValue().getBytes(StandardCharsets.UTF_8), values, unresolved),
                    StandardCharsets.UTF_8);
            text = text.replace(e.getKey(), value);
        }
        return text.getBytes(StandardCharsets.UTF_8);
    }

    private static PackWorkerMain.Outcome failed(PackWorkerMain.Exec x, String message) {
        x.event(
                "diagnostic",
                J.obj("diagnostic", J.obj("severity", "error", "code", "java:source-templates", "message", message)));
        return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
    }

    private static String slashed(String rel) {
        String r = rel.replace('\\', '/');
        while (r.endsWith("/")) r = r.substring(0, r.length() - 1);
        return r;
    }
}
