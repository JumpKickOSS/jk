// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.model.command.Exit;
import cc.jumpkick.repo.PomRuntimeClasspath;
import java.io.FileDescriptor;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;
import java.util.zip.ZipFile;
import org.tomlj.Toml;

/**
 * Lays jk's plugin workers down beside the pack, run once by {@code packs/java/assemble.sh}: for
 * each built plugin jar, a directory {@code <out>/<id>} holding the jar and its runtime closure,
 * walked from the POM jk's packaging writes beside it ({@link PomRuntimeClasspath}, as jk's engine
 * forks a plugin worker), so a plugin runs on its own classpath and never on the pack's. The id is
 * the {@code [plugin] id} of the jar's {@code jk-plugin.toml}, or the jar's artifact id
 * ({@code jk-kotlin-compiler}) for a worker without one. A workspace sibling the POM names that no
 * store holds (jk-plugin-sdk at a development version) is left out: the worker jar vendors it.
 *
 * <pre>java -cp lib/* cc.jumpkick.pack.PluginBundles &lt;out&gt; &lt;plugin jar&gt;…</pre>
 */
public final class PluginBundles {

    private PluginBundles() {}

    private static final PrintStream ERR =
            new PrintStream(new FileOutputStream(FileDescriptor.err), true, StandardCharsets.UTF_8);

    public static void main(String[] args) throws IOException {
        if (args.length < 1) {
            ERR.println("usage: PluginBundles <out> <plugin jar>...");
            System.exit(Exit.USAGE);
        }
        Path out = Path.of(args[0]);
        int n = 0;
        for (int i = 1; i < args.length; i++) {
            Path jar = Path.of(args[i]).toAbsolutePath().normalize();
            String id = idOf(jar);
            Path dir = out.resolve(id);
            Files.createDirectories(dir);
            Set<Path> closure = new LinkedHashSet<>();
            closure.add(jar);
            List<String> dropped = new ArrayList<>();
            try {
                for (Path p : PomRuntimeClasspath.resolve(jar)) {
                    if (Files.isRegularFile(p)) closure.add(p);
                    else dropped.add(p.toString());
                }
            } catch (RuntimeException e) {
                ERR.println("PluginBundles: " + id + ": " + e.getMessage());
                System.exit(Exit.FAILURE);
            }
            for (Path p : closure) {
                Files.copy(p, dir.resolve(p.getFileName()), StandardCopyOption.REPLACE_EXISTING);
            }
            n++;
            ERR.println("PluginBundles: " + id + ": " + closure.size() + " jars"
                    + (dropped.isEmpty() ? "" : ", left out " + dropped));
        }
        ERR.println("PluginBundles: " + n + " plugins in " + out);
    }

    /** The plugin's id from its jar's {@code jk-plugin.toml}, else the jar's artifact id. */
    static String idOf(Path jar) throws IOException {
        try (ZipFile z = new ZipFile(jar.toFile())) {
            var e = z.getEntry(ManifestNames.PLUGIN_MANIFEST);
            if (e != null) {
                String text = new String(z.getInputStream(e).readAllBytes(), StandardCharsets.UTF_8);
                var doc = Toml.parse(text);
                String id = doc.getString("plugin.id");
                if (id != null && !id.isBlank()) return id;
            }
        }
        String name = jar.getFileName().toString();
        name = name.substring(0, name.length() - ".jar".length());
        int dash = name.indexOf("-0.");
        return dash > 0 ? name.substring(0, dash) : name;
    }
}
