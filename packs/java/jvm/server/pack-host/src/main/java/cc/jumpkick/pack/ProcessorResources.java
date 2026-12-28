// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.PathUtil;
import cc.jumpkick.java.compiler.CopiedResources;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;

/**
 * A module's resources laid into the class output before a compile that runs annotation processors,
 * as Maven lays them there: a processor reads one back through the Filer ({@code CLASS_OUTPUT}),
 * and may write the merged file over it (Spring Boot's configuration processor reads {@code
 * META-INF/additional-spring-configuration-metadata.json} so). The compiler learns which files
 * are copies, and of what, from {@link CopiedResources}: it puts a merged one back to its resource
 * before a full compile, and compiles in full when a resource a processor read was edited.
 *
 * <p>A copy a processor wrote over is the processor's until then: it is told by its stamp, a copy
 * having its resource's size and time. Class files among the resources are laid after the compile
 * ({@link PackWorkerMain#isClass}).
 */
final class ProcessorResources {

    private ProcessorResources() {}

    /** The resources as the module lays them out, expanded ones too: what the copies are copies of. */
    private static final String STAGED = "resources";

    /**
     * Lays the resources of {@code x} into {@code classes}, the class output kept in {@code state}
     * between compiles; those laid by the last compile and gone since are taken out.
     */
    static void lay(PackWorkerMain.Exec x, Map<String, Object> spec, Path state, Path classes) throws IOException {
        Path staged = state.resolve(STAGED);
        Map<String, String> last = stamps(staged);
        Path fresh = state.resolve(STAGED + ".new");
        PathUtil.deleteRecursively(fresh);
        Files.createDirectories(fresh);
        PackWorkerMain.copyResources(x, spec, fresh, f -> !PackWorkerMain.isClass(f));
        // One whose bytes did not change keeps its time, so its copy is not made again.
        PathUtil.forEachRegularFile(fresh, (f, attrs) -> {
            Path before = staged.resolve(fresh.relativize(f).toString());
            if (Files.isRegularFile(before) && Files.mismatch(before, f) < 0) {
                Files.setLastModifiedTime(f, Files.getLastModifiedTime(before));
            }
        });
        PathUtil.deleteRecursively(staged);
        Files.move(fresh, staged);
        Map<String, String> now = stamps(staged);
        for (Map.Entry<String, String> e : last.entrySet()) {
            Path copy = classes.resolve(e.getKey());
            if (!now.containsKey(e.getKey()) && e.getValue().equals(stamp(copy))) Files.delete(copy);
        }
        Map<Path, Path> copies = new TreeMap<>();
        for (Map.Entry<String, String> e : now.entrySet()) {
            Path source = staged.resolve(e.getKey());
            Path copy = classes.resolve(e.getKey());
            copies.put(copy, source);
            String at = stamp(copy);
            String was = last.get(e.getKey());
            // The processor's, over the last compile's copy: the compiler puts it back when it must.
            if (at != null && was != null && !at.equals(was)) continue;
            if (!e.getValue().equals(at)) CopiedResources.reset(copy, source);
        }
        CopiedResources.record(classes, copies);
    }

    /** Takes out what {@link #lay} laid, for a compile that runs no processor any more. */
    static void clear(Path state, Path classes) throws IOException {
        Path staged = state.resolve(STAGED);
        if (!Files.isDirectory(staged)) return;
        for (Map.Entry<String, String> e : stamps(staged).entrySet()) {
            Path copy = classes.resolve(e.getKey());
            if (e.getValue().equals(stamp(copy))) Files.delete(copy);
        }
        PathUtil.deleteRecursively(staged);
        CopiedResources.record(classes, Map.of());
    }

    /** Each file below {@code dir} by its relative path, with its {@link #stamp}. */
    private static Map<String, String> stamps(Path dir) throws IOException {
        Map<String, String> out = new TreeMap<>();
        if (!Files.isDirectory(dir)) return out;
        List<Path> files = new ArrayList<>();
        PathUtil.forEachRegularFile(dir, (f, attrs) -> files.add(f));
        for (Path f : files) out.put(dir.relativize(f).toString(), String.valueOf(stamp(f)));
        return out;
    }

    /** A file's size and time; null when it is not there. */
    private static @Nullable String stamp(Path file) throws IOException {
        if (!Files.isRegularFile(file)) return null;
        BasicFileAttributes a = Files.readAttributes(file, BasicFileAttributes.class);
        return a.size() + "@" + a.lastModifiedTime();
    }
}
