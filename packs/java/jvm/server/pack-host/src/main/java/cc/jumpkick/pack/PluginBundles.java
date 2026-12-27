// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.PackagedTree;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.OutputDirs;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.model.command.Exit;
import cc.jumpkick.plugin.manifest.PluginModule;
import cc.jumpkick.runtime.PackagedClasses;
import java.io.FileDescriptor;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.stream.Stream;
import org.tomlj.Toml;

/**
 * Lays down the pack's jars that run outside the pack's own class path, once, by {@code
 * packs/java/assemble.sh} over the Java tree it built. Such a jar is self-contained: the member's
 * classes with those of the workspace members it needs at run time laid over them ({@link
 * PackagedClasses#packagedClasses}: the member's own {@code jk-plugin.toml}, every service
 * registration).
 *
 * <ul>
 *   <li>{@code <pack>/lib/}: the test runner's, over the build's own, since a test JVM gets that one
 *       jar ({@link CaseRun}) and not the pack's {@code lib/}.
 *   <li>{@code <pack>/plugins/<id>/}: each plugin's, and beside it every library jar of its runtime
 *       closure, so a plugin runs on its own class path and never on the pack's.
 * </ul>
 *
 * <p>The closure is the lock's, read from the model the build prints
 * ({@code jk ide --print-model}, {@link cc.jumpkick.wire.protocol.IdeWireModel}), which names each
 * library's verified jar on this machine. The id is the {@code [plugin] id} of the member's {@code
 * jk-plugin.toml}, or the member's name ({@code jk-kotlin-compiler}) for a worker without one.
 *
 * <pre>java -cp jk-pack-host.jar cc.jumpkick.pack.PluginBundles &lt;pack&gt; &lt;model.json&gt; [&lt;plugin member&gt;…]</pre>
 */
public final class PluginBundles {

    private static final PrintStream ERR =
            new PrintStream(new FileOutputStream(FileDescriptor.err), true, StandardCharsets.UTF_8);

    /** The member whose jar the test JVMs run on. */
    static final String RUNNER = "plugins/test-runner";

    private final Path root;
    private final List<String> dirs;
    private final List<String> names;
    private final List<String> siblings;
    private final List<String> libraries;
    private final Map<String, String> jars = new LinkedHashMap<>();

    PluginBundles(Map<String, Object> model) {
        root = Path.of(J.str(model, "wsRoot", ""));
        dirs = J.strs(model, "moduleDirs");
        names = J.strs(model, "names");
        siblings = J.strs(model, "siblingRefs");
        libraries = J.strs(model, "libEntries");
        List<String> libNames = J.strs(model, "libNames");
        List<String> libJars = J.strs(model, "libJars");
        for (int i = 0; i < libNames.size(); i++) jars.put(libNames.get(i), libJars.get(i));
    }

    public static void main(String[] args) throws IOException {
        if (args.length < 2 || !(MiniJson.parse(Files.readString(Path.of(args[1]))) instanceof Map<?, ?> read)) {
            ERR.println("usage: PluginBundles <pack> <model.json> [<plugin member>...]");
            System.exit(Exit.USAGE);
            return;
        }
        Map<String, Object> model = new LinkedHashMap<>();
        read.forEach((k, v) -> model.put(String.valueOf(k), v));
        PluginBundles bundles = new PluginBundles(model);
        Path pack = Path.of(args[0]);
        Path out = pack.resolve("plugins");
        try {
            bundles.jar(pack.resolve("lib"), RUNNER);
            for (String member : List.of(args).subList(2, args.length)) bundles.lay(out, member);
        } catch (IOException e) {
            ERR.println("PluginBundles: " + e.getMessage());
            System.exit(Exit.FAILURE);
        }
        ERR.println("PluginBundles: " + (args.length - 2) + " plugins in " + out);
    }

    /** Lays the member at {@code member} (its path in the tree) down under {@code out}; its directory there. */
    Path lay(Path out, String member) throws IOException {
        int i = indexOf(member);
        Path dir = out.resolve(idOf(classes(i), names.get(i)));
        Files.createDirectories(dir);
        jar(dir, member);
        int n = 1;
        for (String[] ref : refs(libraries, i)) {
            List<String> scopes = List.of(ref[2].split(","));
            if (!scopes.contains("MAIN") && !scopes.contains("RUNTIME") && !scopes.contains("EXPORT")) continue;
            String jar = jars.getOrDefault(ref[1], "");
            if (jar.isEmpty()) throw new IOException(member + ": the build laid down no jar of " + ref[1]);
            Path from = Path.of(jar);
            Files.copy(from, dir.resolve(from.getFileName()), StandardCopyOption.REPLACE_EXISTING);
            n++;
        }
        ERR.println("PluginBundles: " + dir.getFileName() + ": " + n + " jars");
        return dir;
    }

    /** Writes the member's self-contained jar into {@code dir}, under the name the build gave its own. */
    void jar(Path dir, String member) throws IOException {
        int i = indexOf(member);
        List<Path> laidOver = new ArrayList<>();
        for (String[] ref : refs(siblings, i)) {
            if (ref[2].equals("COMPILE")) laidOver.add(classes(names.indexOf(ref[1])));
        }
        PackagedTree tree = PackagedClasses.packagedClasses(classes(i), laidOver);
        PackWorkerMain.packageJar(tree, dir.resolve(built(i)), PluginModule.WORKER_MAIN, Map.of());
    }

    private int indexOf(String member) throws IOException {
        Path dir = root.resolve(member);
        for (int i = 0; i < dirs.size(); i++) if (Path.of(dirs.get(i)).equals(dir)) return i;
        throw new IOException(member + " is no member of " + root);
    }

    /** The build's output directory of member {@code i}. */
    private Path target(int i) {
        return root.resolve(OutputDirs.TARGET).resolve(root.relativize(Path.of(dirs.get(i))));
    }

    private Path classes(int i) throws IOException {
        Path classes = target(i).resolve("classes");
        if (!Files.isDirectory(classes)) throw new IOException(classes + " is not there; build the member first");
        return classes;
    }

    /**
     * The file name of the jar the build made of member {@code i}: its name and the tree's version, a
     * snapshot's or a release's. One an earlier version left beside it is not taken.
     */
    private String built(int i) throws IOException {
        String version = Toml.parse(root.resolve(ManifestNames.MANIFEST)).getString("version");
        String name = names.get(i) + "-" + version;
        List<String> made = Stream.of(name + "-SNAPSHOT.jar", name + ".jar")
                .filter(f -> Files.isRegularFile(target(i).resolve(f)))
                .toList();
        if (made.isEmpty()) {
            throw new IOException(target(i) + " has no built jar of " + version + "; build the member first");
        }
        if (made.size() > 1) throw new IOException(target(i) + " has both " + made + "; delete the one not to ship");
        return made.getFirst();
    }

    /** The {@code index|name|scope} rows of member {@code i}, split. */
    private static List<String[]> refs(List<String> rows, int i) {
        List<String[]> out = new ArrayList<>();
        for (String row : rows) {
            String[] f = row.split("\\|", -1);
            if (f.length == 3 && f[0].equals(String.valueOf(i))) out.add(f);
        }
        return out;
    }

    /** The {@code [plugin] id} of the classes' {@code jk-plugin.toml}, else {@code name}. */
    private static String idOf(Path classes, String name) throws IOException {
        Path manifest = classes.resolve(ManifestNames.PLUGIN_MANIFEST);
        if (!Files.isRegularFile(manifest)) return name;
        String id = Toml.parse(manifest).getString("plugin.id");
        return id == null || id.isBlank() ? name : id;
    }
}
