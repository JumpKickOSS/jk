// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.quarkus;

import cc.jumpkick.plugin.RuntimeEntry;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Enumeration;
import java.util.List;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import org.jspecify.annotations.Nullable;

/**
 * The workspace members whose beans the application does not find. Quarkus indexes the application's
 * own classes and only those jars that ask for it, whatever build tool it runs under: a library
 * whose beans it should see carries {@code META-INF/beans.xml} or a Jandex index, or the
 * application names it under {@code quarkus.index-dependency}. Without one its beans are left out
 * without a word, and Quarkus's own failure names the injection point, not the library.
 *
 * <p>Nothing here names a Quarkus type: the worker JVM loads it, and has none.
 */
final class UnindexedBeans {

    /** What makes Quarkus index a dependency's jar ({@code ApplicationArchiveBuildStep}, Arc's markers). */
    private static final List<String> MARKERS = List.of(
            "META-INF/jandex.idx", "META-INF/beans.xml", "META-INF/services/jakarta.enterprise.inject.spi.Extension");

    /** The annotations that make a class a bean, as a class file spells them. */
    private static final List<String> SCOPES = List.of(
            "Ljakarta/enterprise/context/ApplicationScoped;",
            "Ljakarta/enterprise/context/RequestScoped;",
            "Ljakarta/enterprise/context/SessionScoped;",
            "Ljakarta/enterprise/context/Dependent;",
            "Ljakarta/inject/Singleton;");

    /** Where an application configures {@code quarkus.index-dependency}, below its classes or its {@code config/}. */
    private static final List<String> CONFIGURATIONS =
            List.of("application.properties", "application.yaml", "application.yml");

    private static final String INDEX_DEPENDENCY = "index-dependency";

    private UnindexedBeans() {}

    /**
     * What to tell the user of the members among {@code entries} that declare beans and are not
     * indexed by the application of {@code classes} and {@code config}; null when there is none.
     */
    static @Nullable String notice(List<RuntimeEntry> entries, Path classes, Path config) throws IOException {
        List<String> members = new ArrayList<>();
        for (RuntimeEntry e : entries) {
            Path jar = e.jar();
            if (!e.member() || jar == null || !Files.isRegularFile(jar) || !beansUnindexed(jar)) continue;
            if (!indexedBy(e.artifact(), classes) && !indexedBy(e.artifact(), config)) members.add(e.artifact());
        }
        if (members.isEmpty()) return null;
        return "Quarkus does not see the CDI beans of " + String.join(", ", members)
                + ": it indexes a library only with a META-INF/beans.xml (an empty one will do) or a"
                + " META-INF/jandex.idx in its resources, or named under quarkus.index-dependency in"
                + " application.properties";
    }

    /** Whether {@code jar} holds a bean and none of the {@link #MARKERS}. */
    private static boolean beansUnindexed(Path jar) throws IOException {
        try (ZipFile zip = new ZipFile(jar.toFile())) {
            for (String marker : MARKERS) if (zip.getEntry(marker) != null) return false;
            Enumeration<? extends ZipEntry> all = zip.entries();
            while (all.hasMoreElements()) {
                ZipEntry entry = all.nextElement();
                if (!entry.getName().endsWith(".class")) continue;
                try (var in = zip.getInputStream(entry)) {
                    String constants = new String(in.readAllBytes(), StandardCharsets.ISO_8859_1);
                    for (String scope : SCOPES) if (constants.contains(scope)) return true;
                }
            }
            return false;
        }
    }

    /** Whether a configuration file in {@code dir} names {@code artifact} beside {@code index-dependency}. */
    private static boolean indexedBy(String artifact, Path dir) throws IOException {
        for (String name : CONFIGURATIONS) {
            Path file = dir.resolve(name);
            if (!Files.isRegularFile(file)) continue;
            String text = new String(Files.readAllBytes(file), StandardCharsets.ISO_8859_1);
            if (text.contains(INDEX_DEPENDENCY) && text.contains(artifact)) return true;
        }
        return false;
    }
}
