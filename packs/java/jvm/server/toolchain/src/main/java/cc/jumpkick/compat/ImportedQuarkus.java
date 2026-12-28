// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.util.MinimalYaml;
import java.io.IOException;
import java.io.StringReader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Properties;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;

/**
 * The {@code [java.quarkus]} table of a build that applies Quarkus's Maven or Gradle plugin: the
 * platform's version and the jar it packages, which jk takes from the table and not from Quarkus's
 * own configuration.
 */
public final class ImportedQuarkus {

    /** The oldest Quarkus the {@code [java.quarkus]} table takes ({@code min-version} in its manifest). */
    public static final int OLDEST = 4;

    /** The platform's BOM, and Quarkus's own without the platform: the version of either is the table's. */
    public static final List<String> BOMS = List.of("io.quarkus.platform:quarkus-bom", "io.quarkus:quarkus-bom");

    private static final String RESOURCES = "src/main/resources/";

    /** The keys that name the jar, the one Quarkus 4 reads first. */
    private static final List<String> JAR_TYPE = List.of("quarkus.package.jar.type", "quarkus.package.type");

    private ImportedQuarkus() {}

    /**
     * The table for {@code plugin} at the platform {@code version}, null with a row when that is not
     * known or older than jk supports. {@code settings} are the {@code quarkus.} properties the build
     * itself gives the plugin; those of the application's own configuration, under {@code moduleDir},
     * Quarkus still reads, all but the jar's type.
     */
    public static @Nullable PluginConfig table(
            String plugin,
            @Nullable String version,
            Map<String, String> settings,
            @Nullable Path moduleDir,
            ImportReport.Builder report) {
        if (version == null) {
            report.warning(plugin + ": no platform version found; add [java.quarkus] version by hand");
            return null;
        }
        if (majorOf(version) < OLDEST) {
            report.warning(plugin + " at Quarkus " + version + ": JumpKick supports Quarkus " + OLDEST
                    + " and later; no [java.quarkus] table. Upgrade, then add [java.quarkus] version");
            return null;
        }
        Map<String, Object> values = new LinkedHashMap<>();
        values.put("version", version);
        String type = jarType(settings);
        if (type == null && moduleDir != null) type = jarType(application(moduleDir, report));
        switch (type == null ? "" : type) {
            case "", "jar", "fast-jar" -> {}
            case "uber-jar" -> values.put("package", type);
            default ->
                report.warning(
                        plugin + ": quarkus.package.jar.type = " + type
                                + " not imported; [java.quarkus] package is fast-jar or uber-jar, and JumpKick builds the fast-jar");
        }
        reportSettings(plugin, settings, report);
        return new PluginConfig("quarkus", values);
    }

    /** The settings of the build that no key of the table takes. */
    private static void reportSettings(String plugin, Map<String, String> settings, ImportReport.Builder report) {
        List<String> other = new ArrayList<>();
        List<String> outputs = new ArrayList<>();
        for (String key : new TreeMap<>(settings).keySet()) {
            // Not configuration but the names the skeletons give the versions they use.
            if (!key.startsWith("quarkus.") || key.startsWith("quarkus.platform.") || key.endsWith(".version"))
                continue;
            if (key.equals("quarkus.version") || JAR_TYPE.contains(key)) continue;
            boolean output = key.startsWith("quarkus.native.")
                    || key.startsWith("quarkus.container-image.")
                    || key.startsWith("quarkus.package.");
            (output ? outputs : other).add(key);
        }
        if (!outputs.isEmpty()) {
            report.warning(plugin + ": " + String.join(", ", outputs)
                    + " not imported; jk build makes the jar and jk image the container image");
        }
        if (!other.isEmpty()) {
            report.warning(plugin + ": " + String.join(", ", other) + " set in the build, not imported; set "
                    + (other.size() == 1 ? "it" : "them") + " in " + RESOURCES + "application.properties");
        }
    }

    /** The jar's type as {@code settings} give it, the production profile's before the plain one. */
    private static @Nullable String jarType(Map<String, String> settings) {
        for (String key : JAR_TYPE) {
            for (String profile : List.of("%prod.", "")) {
                String type = settings.get(profile + key);
                if (type != null && !type.isBlank()) return type.strip().toLowerCase(Locale.ROOT);
            }
        }
        return null;
    }

    /** What the application's own configuration files say of the jar. */
    private static Map<String, String> application(Path moduleDir, ImportReport.Builder report) {
        Map<String, String> out = new LinkedHashMap<>();
        for (String yaml : List.of("application.yaml", "application.yml")) {
            String text = read(moduleDir, yaml, report);
            Map<String, String> jar = text == null ? null : MinimalYaml.keysAt(text, "quarkus.package.jar");
            String type = jar == null ? null : jar.get("type");
            if (type != null) out.put(JAR_TYPE.getFirst(), type);
        }
        String text = read(moduleDir, "application.properties", report);
        if (text == null) return out;
        Properties properties = new Properties();
        try {
            properties.load(new StringReader(text));
        } catch (IOException | IllegalArgumentException malformed) {
            report.warning("cannot read " + RESOURCES + "application.properties: " + malformed.getMessage());
        }
        for (String key : properties.stringPropertyNames()) out.put(key, properties.getProperty(key));
        return out;
    }

    private static @Nullable String read(Path moduleDir, String file, ImportReport.Builder report) {
        try {
            return Files.readString(moduleDir.resolve(RESOURCES + file), StandardCharsets.UTF_8);
        } catch (NoSuchFileException none) {
            return null;
        } catch (IOException unreadable) {
            report.warning("cannot read " + RESOURCES + file + "; if it sets quarkus.package.jar.type, set"
                    + " [java.quarkus] package");
            return null;
        }
    }

    /** The leading number of a version or selector ({@code 1.0.0.Final}, {@code ^3}); {@code MAX_VALUE} when none. */
    public static int majorOf(String version) {
        int i = 0;
        while (i < version.length() && !Character.isDigit(version.charAt(i))) i++;
        int start = i;
        while (i < version.length() && Character.isDigit(version.charAt(i))) i++;
        if (i == start || i - start > 6) return Integer.MAX_VALUE;
        return Integer.parseInt(version.substring(start, i));
    }
}
