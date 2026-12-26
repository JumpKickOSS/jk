// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.asyncapi;

import cc.jumpkick.asyncapi.Documents.Located;
import cc.jumpkick.asyncapi.Documents.Place;
import com.fasterxml.jackson.core.JsonPointer;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import com.fasterxml.jackson.databind.node.TextNode;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Deque;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The JSON Schema files of one document, one a class each: its components, its payloads, and
 * every schema their references reach, whichever file it is in. A referred schema has one file
 * however often it is met, named for what it is called where it lies; one whose name another
 * schema has is numbered.
 */
final class SchemaFiles {

    private final Documents docs;
    private final Map<Place, String> names = new HashMap<>();
    private final Map<String, Located> files = new LinkedHashMap<>();
    private final Deque<String> unwritten = new ArrayDeque<>();

    SchemaFiles(Documents docs) {
        this.docs = docs;
    }

    /** {@code components.schemas}' {@code name}; one that is wholly another file's schema is that schema. */
    void component(String name, Located schema) throws IOException {
        String file = AsyncApiMain.className(name);
        Place target = docs.target(schema);
        if (target != null && !docs.isDocument(target.file())) {
            names.putIfAbsent(target, file);
            schema = docs.follow(schema);
        }
        JsonPointer at = JsonPointer.compile("/components/schemas").appendProperty(name);
        names.put(new Place(docs.root().file(), at), file);
        add(file, schema);
    }

    /** A payload written where its message is, under the message's name unless a schema has it. */
    void payload(String file, Located schema) {
        if (!files.containsKey(file)) add(file, schema);
    }

    /** A payload that is wholly a reference: the schema it names. */
    void referred(Located schema) throws IOException {
        Place target = docs.target(schema);
        if (target != null) fileOf(target);
    }

    private void add(String file, Located schema) {
        files.put(file, schema);
        unwritten.add(file);
    }

    /** The file of the schema at {@code place}; null when the document holds none there. */
    private @Nullable String fileOf(Place place) throws IOException {
        String known = names.get(place);
        if (known != null) return known;
        if (docs.isDocument(place.file()) && place.at().matches()) return null;
        Located schema = docs.at(place);
        if (schema.node().isMissingNode()) return null;
        String base = AsyncApiMain.className(place.name());
        String file = base;
        for (int i = 2; taken(file); i++) file = base + i;
        names.put(place, file);
        add(file, schema);
        return file;
    }

    /** Whether a class of that name exists, as a file system that ignores case sees it. */
    private boolean taken(String file) {
        String lower = file.toLowerCase(Locale.ROOT);
        return files.keySet().stream().anyMatch(f -> f.toLowerCase(Locale.ROOT).equals(lower));
    }

    /** Writes every file into {@code out}, those their references reach too, and returns them. */
    List<Path> write(Path out) throws IOException {
        Files.createDirectories(out);
        List<Path> written = new ArrayList<>();
        for (String name = unwritten.poll(); name != null; name = unwritten.poll()) {
            Located schema = files.get(name);
            if (schema == null) continue;
            JsonNode node = schema.node().deepCopy();
            rewrite(node, schema.file());
            Path file = out.resolve(name + ".json");
            Files.writeString(file, new ObjectMapper().writeValueAsString(node));
            written.add(file);
        }
        return written;
    }

    /** Points every {@code $ref} in {@code node}, read from {@code from}, at the file of the schema it names. */
    private void rewrite(JsonNode node, Path from) throws IOException {
        String ref = Documents.ref(node);
        if (ref != null && node instanceof ObjectNode object) {
            String file = fileOf(docs.resolve(from, ref));
            if (file != null) object.set("$ref", TextNode.valueOf(file + ".json"));
        }
        for (JsonNode child : node) rewrite(child, from);
    }
}
