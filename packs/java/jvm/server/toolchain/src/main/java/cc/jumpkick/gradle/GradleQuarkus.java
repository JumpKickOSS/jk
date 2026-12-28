// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.ImportedQuarkus;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.model.PluginConfig;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * {@code [java.quarkus]} for a project that applies {@code io.quarkus}, its version the one the
 * build resolves the platform's BOM to: the plugin's own is Quarkus's, which the platform's need
 * not be.
 */
final class GradleQuarkus {

    static final String PLUGIN = "io.quarkus";

    private GradleQuarkus() {}

    static @Nullable PluginConfig map(GradleModel.Project p, Path moduleDir, ImportReport.Builder report) {
        if (!p.applies(PLUGIN)) return null;
        Map<String, Object> read = p.ruled().getOrDefault(PLUGIN, Map.of());
        Map<String, String> settings = new LinkedHashMap<>();
        if (read.get("properties") instanceof Map<?, ?> m) {
            m.forEach((k, v) -> settings.put(String.valueOf(k), String.valueOf(v)));
        }
        PluginConfig table = ImportedQuarkus.table(PLUGIN, version(p), settings, moduleDir, report);
        if (table != null && read.get("codegen") instanceof List<?> inputs) {
            for (Object input : inputs) reportCodegen(moduleDir, String.valueOf(input), report);
        }
        return table;
    }

    private static @Nullable String version(GradleModel.Project p) {
        for (String bom : ImportedQuarkus.BOMS) {
            String resolved = p.resolved().get(bom);
            if (resolved != null) return resolved;
        }
        for (String bom : ImportedQuarkus.BOMS) {
            for (String imported : p.importedBoms()) {
                if (imported.startsWith(bom + ":") && imported.indexOf('$') < 0)
                    return imported.substring(bom.length() + 1);
            }
        }
        return p.pluginVersions().get(PLUGIN);
    }

    /** The plugin's {@code quarkusGenerateCode} reads {@code input} beside main's and test's sources. */
    private static void reportCodegen(Path moduleDir, String input, ImportReport.Builder report) {
        for (String set : List.of("main", "test")) {
            String dir = "src/" + set + "/" + input;
            Path at = moduleDir.resolve(dir);
            try {
                if (!Files.isDirectory(at) || !PathUtil.anyRegularFile(at, d -> false, f -> true)) continue;
            } catch (IOException unreadable) {
                // said as if it held files: what it holds is not known
            }
            report.warning(PLUGIN + ": the sources Quarkus generates from " + dir
                    + " are not imported; generate them with a table of JumpKick's own ([java.protobuf], [java.avro])");
        }
    }
}
