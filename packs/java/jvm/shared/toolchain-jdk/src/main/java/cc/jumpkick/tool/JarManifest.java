// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.tool;

import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Optional;
import java.util.jar.Attributes;
import java.util.jar.Manifest;
import java.util.zip.ZipEntry;
import java.util.zip.ZipInputStream;

/**
 * Reads {@code META-INF/MANIFEST.MF} entries from a jar without unpacking. Used by the
 * toolchain's {@code ToolResolver} to discover the {@code Main-Class} for an installed tool.
 */
public final class JarManifest {

    private JarManifest() {}

    /** Read the {@code Main-Class} attribute, or empty if the jar has none. */
    public static Optional<String> mainClass(Path jar) throws IOException {
        try (InputStream in = Files.newInputStream(jar);
                ZipInputStream zis = new ZipInputStream(in)) {
            ZipEntry entry;
            while ((entry = zis.getNextEntry()) != null) {
                if (!entry.getName().equalsIgnoreCase("META-INF/MANIFEST.MF")) continue;
                byte[] body = zis.readAllBytes();
                Manifest mf = new Manifest();
                mf.read(new ByteArrayInputStream(body));
                Attributes main = mf.getMainAttributes();
                String value = main.getValue(Attributes.Name.MAIN_CLASS);
                return value == null || value.isBlank() ? Optional.empty() : Optional.of(value.trim());
            }
        }
        return Optional.empty();
    }
}
