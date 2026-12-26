// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.asyncapi;

import com.fasterxml.jackson.core.JsonPointer;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.MissingNode;
import com.fasterxml.jackson.databind.node.TextNode;
import com.fasterxml.jackson.dataformat.yaml.YAMLFactory;
import java.io.IOException;
import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * An AsyncAPI document and the files its {@code $ref}s reach, each reference read from the file it
 * is written in. The step is keyed on the document's directory, so a reference out of it, or to a
 * URL, is refused by name: what it names could change under a cached result.
 */
final class Documents {

    private final Path document;
    /** The directory references may name files in; null when the document may name none. */
    private final @Nullable Path within;

    private final Map<Path, JsonNode> read = new HashMap<>();

    Documents(Path document, boolean alone) {
        this.document = document.toAbsolutePath().normalize();
        this.within = alone ? null : this.document.getParent();
    }

    /** A place in one of the files. */
    record Place(Path file, JsonPointer at) {
        /** What the place is called: its pointer's last segment, else its file's name without the extension. */
        String name() {
            if (!at.matches()) {
                String last = at.last().getMatchingProperty();
                if (!last.isEmpty()) return last;
            }
            String name = file.getFileName().toString();
            int dot = name.indexOf('.');
            return dot > 0 ? name.substring(0, dot) : name;
        }
    }

    /** A value, and the file its own references are read from. */
    record Located(JsonNode node, Path file) {
        Located at(String field) {
            return new Located(node.path(field), file);
        }
    }

    Located root() throws IOException {
        return new Located(load(document), document);
    }

    boolean isDocument(Path file) {
        return file.equals(document);
    }

    /** The value at {@code place}; missing when the file holds none there. */
    Located at(Place place) throws IOException {
        return new Located(load(place.file()).at(place.at()), place.file());
    }

    /** {@code value}, or what it refers to, through any number of references. */
    Located follow(Located value) throws IOException {
        Set<Place> seen = new HashSet<>();
        Located at = value;
        while (true) {
            Place next = target(at);
            if (next == null) return at;
            if (!seen.add(next)) throw new IOException(at.file() + ": " + ref(at.node()) + " refers to itself");
            at = at(next);
        }
    }

    /** Where {@code value} refers to; null when it is no reference. */
    @Nullable
    Place target(Located value) throws IOException {
        String ref = ref(value.node());
        return ref == null ? null : resolve(value.file(), ref);
    }

    /** The text of {@code node}'s {@code $ref}, or null. */
    static @Nullable String ref(JsonNode node) {
        JsonNode ref = node.get("$ref");
        return ref != null && ref.isTextual() ? ref.asText() : null;
    }

    /**
     * The place {@code ref}, written in {@code from}, names. One in the same file may name nothing
     * (a payload's own {@code #/definitions/X}); one in another file that names nothing is refused.
     */
    Place resolve(Path from, String ref) throws IOException {
        int hash = ref.indexOf('#');
        String file = decoded(hash < 0 ? ref : ref.substring(0, hash));
        String fragment = hash < 0 ? "" : decoded(ref.substring(hash + 1));
        if (!fragment.isEmpty() && !fragment.startsWith("/")) {
            throw new IOException(from + ": $ref " + ref + " names an anchor; name a path in the file (#/…)");
        }
        JsonPointer at = JsonPointer.compile(fragment);
        if (file.isEmpty()) return new Place(from, at);
        if (file.matches("[A-Za-z][A-Za-z0-9+.-]+:.*") || file.startsWith("//")) {
            throw new IOException(from + ": $ref " + ref
                    + " names a URL, which can change under a cached build; keep a copy beside the document");
        }
        if (within == null) {
            throw new IOException(from + ": $ref " + ref + " names another file, and the document lies at the"
                    + " module's root; move it and the files it names to a directory of their own");
        }
        Path target = from.resolveSibling(file).toAbsolutePath().normalize();
        if (!target.startsWith(within)) {
            throw new IOException(from + ": $ref " + ref + " leaves the document's directory " + within
                    + ", which is all the step is keyed on");
        }
        if (!Files.isRegularFile(target)) throw new IOException(from + ": $ref " + ref + ": there is no " + target);
        Place place = new Place(target, at);
        if (at(place).node().isMissingNode()) {
            throw new IOException(from + ": $ref " + ref + " names nothing in " + target);
        }
        return place;
    }

    private static String decoded(String part) {
        return URLDecoder.decode(part.replace("+", "%2B"), StandardCharsets.UTF_8);
    }

    /** A file as its kind is read: JSON (Avro's schemas too), a Protobuf file's text, else YAML. */
    private JsonNode load(Path file) throws IOException {
        JsonNode known = read.get(file);
        if (known != null) return known;
        String name = file.getFileName().toString().toLowerCase(Locale.ROOT);
        JsonNode node;
        if (name.endsWith(".proto")) node = TextNode.valueOf(Files.readString(file));
        else if (name.endsWith(".json") || name.endsWith(".avsc")) node = new ObjectMapper().readTree(file.toFile());
        else node = new ObjectMapper(new YAMLFactory()).readTree(file.toFile());
        if (node == null) node = MissingNode.getInstance();
        read.put(file, node);
        return node;
    }
}
