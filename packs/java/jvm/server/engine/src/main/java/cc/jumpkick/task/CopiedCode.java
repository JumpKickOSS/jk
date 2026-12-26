// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.TreeContent;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * What a dependent's compile takes from an entry beside its classes' API: a Kotlin class's metadata;
 * the byte code of a Kotlin class that declares an inline function, which kotlinc copies into each
 * caller with the classes nested in it (the lambdas and anonymous objects of its body); Scala 3's
 * {@code .tasty} files, which hold inline bodies; and all of an entry that is code the compile runs
 * ({@link CompilerExtensions}). Every other method body stays out: an edit to one moves no dependent.
 */
final class CopiedCode {

    /** Each Kotlin class nested in another, by its entry-relative name, to its content's digest. */
    private final TreeMap<String, String> nested = new TreeMap<>();

    /** The classes that declare an inline function, by entry-relative name without the extension. */
    private final TreeSet<String> inline = new TreeSet<>();

    private boolean extension;

    /** Feed one class, its API lines, and what a dependent takes of it to {@code out}. */
    void accept(String name, byte[] bytes, List<String> apiLines, Consumer<String> out) {
        if (!extension) extension = apiLines.stream().anyMatch(CompilerExtensions::marks);
        KotlinMetadata kotlin = metadata(bytes);
        if (kotlin == null) return;
        out.accept("KOTLIN " + kotlin.line);
        String content = null;
        if (kotlin.declaresInline) {
            content = Hashing.sha256Hex(bytes);
            inline.add(name.substring(0, name.length() - ".class".length()));
            out.accept("INLINE " + content);
        }
        if (name.indexOf('$') > 0) nested.put(name, content == null ? Hashing.sha256Hex(bytes) : content);
    }

    /**
     * What is known once every class of {@code entry}, whose content is {@code identity}, was read;
     * whether a compile runs code of it.
     */
    boolean finish(Path entry, String identity, Consumer<String> out) throws IOException {
        for (String outer : inline) {
            String prefix = outer + "$";
            for (Map.Entry<String, String> e : nested.tailMap(prefix).entrySet()) {
                if (!e.getKey().startsWith(prefix)) break;
                out.accept("NESTED " + e.getKey() + " " + e.getValue());
            }
        }
        if (Files.isDirectory(entry)) {
            for (Path tasty : tasty(entry)) {
                out.accept("TASTY " + PathUtil.slashedUnder(entry, tasty) + " " + Hashing.sha256Hex(tasty));
            }
            extension |= CompilerExtensions.registeredIn(entry);
        }
        if (extension) out.accept("RUNS " + identity);
        return extension;
    }

    private static List<Path> tasty(Path tree) throws IOException {
        List<Path> out = new ArrayList<>();
        TreeContent.forEach(tree, (rel, f, attrs) -> {
            if (rel.endsWith(".tasty")) out.add(f);
        });
        out.sort(null);
        return out;
    }

    private static @Nullable KotlinMetadata metadata(byte[] bytes) {
        try {
            return KotlinMetadata.of(bytes);
        } catch (IllegalArgumentException | IndexOutOfBoundsException malformed) {
            return null; // its API line is its whole content (ClassAbi)
        }
    }
}
