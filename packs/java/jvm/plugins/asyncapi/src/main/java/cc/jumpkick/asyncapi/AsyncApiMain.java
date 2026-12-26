// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.asyncapi;

import cc.jumpkick.asyncapi.Documents.Located;
import cc.jumpkick.avro.AvroMain;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.host.PathUtil;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.io.IOException;
import java.lang.reflect.InvocationTargetException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * An AsyncAPI document's payload classes: {@code <jsonschema2pojo flag>… -- <document>…} writes
 * every {@code components.schemas} entry and every message payload of each document as a JSON
 * Schema, with every schema in another file of the document's directory a {@code $ref} reaches
 * ({@link Documents}), each {@code $ref} rewritten to the file its schema is written to, then runs
 * jsonschema2pojo over them. Messages are read from {@code components.messages} and from the
 * channels, AsyncAPI 2.x ({@code publish} / {@code subscribe}) and 3.x ({@code messages}) alike. An
 * Avro payload is compiled by {@code AvroMain} when {@value #AVRO} says the Avro compiler is on the
 * classpath, and a Protobuf payload by protoc when {@value #PROTOC} names it; a payload in another
 * {@code schemaFormat}, or one whose tool is not named, is skipped with a warning. Runs in the
 * generator step's forked JVM over jsonschema2pojo's closure, whose Jackson reads the documents.
 */
public final class AsyncApiMain {

    private static final String CLI = "org.jsonschema2pojo.cli.Jsonschema2PojoCLI";

    private AsyncApiMain() {}

    /** The flag saying the Avro compiler is on the classpath, so Avro payloads are generated. */
    static final String AVRO = "--avro";

    /** The flag naming the protoc binary Protobuf payloads compile with. */
    static final String PROTOC = "--protoc";

    /** The flag naming the protobuf-java jar, whose well-known types protoc imports. */
    static final String PROTOBUF_JAVA = "--protobuf-java";

    /** The flag naming the module: a document at its root may refer to no other file, for none is keyed. */
    static final String MODULE = "--module";

    public static void main(String[] args) throws Exception {
        // One scratch tree for the schema files and protoc, gone when the step is: a step runs in
        // a warm worker, and every run's leftovers would pile up in the temp directory.
        Path work = HostTemp.directory("asyncapi");
        try {
            run(args, work);
        } finally {
            PathUtil.deleteRecursively(work);
        }
    }

    private static void run(String[] args, Path work) throws Exception {
        int split = List.of(args).indexOf("--");
        List<String> flags = new ArrayList<>(List.of(args).subList(0, split < 0 ? args.length : split));
        List<String> documents = split < 0 ? List.of() : List.of(args).subList(split + 1, args.length);
        boolean avro = flags.remove(AVRO);
        String protoc = take(flags, PROTOC);
        String protobufJava = take(flags, PROTOBUF_JAVA);
        String module = take(flags, MODULE);
        Path schemas = Files.createDirectories(work.resolve("schemas"));
        Path avsc = Files.createDirectories(work.resolve("avro"));
        Path protos = Files.createDirectories(work.resolve("proto"));
        List<String> avroFiles = new ArrayList<>();
        List<String> protoFiles = new ArrayList<>();
        boolean json = false;
        for (String document : documents) {
            Path file = Path.of(document).toAbsolutePath().normalize();
            boolean atRoot = module != null
                    && Path.of(module).toAbsolutePath().normalize().equals(file.getParent());
            for (Path written : extract(new Documents(file, atRoot), schemas, avsc, protos)) {
                String name = written.toString();
                if (name.endsWith(".avsc")) avroFiles.add(name);
                else if (name.endsWith(".proto")) protoFiles.add(name);
                else json = true;
            }
        }
        String out = flags.get(flags.indexOf("-t") + 1);
        if (!protoFiles.isEmpty()) {
            if (protoc == null || protobufJava == null) {
                System.err.println("jk-asyncapi: " + protoFiles.size()
                        + " Protobuf payloads not generated; set [java.asyncapi] protobuf");
            } else {
                Protoc.run(
                        Path.of(protoc),
                        Path.of(protobufJava),
                        protos,
                        protoFiles,
                        Path.of(out),
                        Files.createDirectories(work.resolve("protoc")));
            }
        }
        if (!avroFiles.isEmpty() && !avro) {
            System.err.println(
                    "jk-asyncapi: " + avroFiles.size() + " Avro payloads not generated; set [java.asyncapi] avro");
        }
        if (!avroFiles.isEmpty() && avro) {
            List<String> avroArgs = new ArrayList<>(List.of("--out", out));
            avroArgs.addAll(avroFiles);
            AvroMain.main(avroArgs.toArray(String[]::new));
        }
        if (!json) return;
        flags.addAll(List.of("-T", "JSONSCHEMA", "-s", schemas.toString()));
        try {
            Class.forName(CLI).getMethod("main", String[].class).invoke(null, (Object) flags.toArray(String[]::new));
        } catch (InvocationTargetException e) {
            throw e.getCause() instanceof Exception cause ? cause : e;
        }
    }

    /** The value after {@code flag}, both removed from {@code flags}; null when it is not there. */
    private static @Nullable String take(List<String> flags, String flag) {
        int at = flags.indexOf(flag);
        if (at < 0 || at + 1 >= flags.size()) return null;
        String value = flags.get(at + 1);
        flags.subList(at, at + 2).clear();
        return value;
    }

    /** As {@link #extract(Documents, Path, Path, Path)}, with Avro and Protobuf payloads dropped. */
    static List<Path> extract(Path document, Path out) throws IOException {
        return extract(new Documents(document, false), out, null, null);
    }

    /**
     * Writes the document's JSON schemas and payloads into {@code out}, one {@code <Name>.json}
     * each, with the schemas in other files they refer to; its Avro payloads into {@code avro}, one
     * {@code <Name>.avsc} each, and its Protobuf payloads into {@code proto}, one {@code
     * <name>.proto} each, each when it is not null. Returns the files written.
     */
    static List<Path> extract(Documents docs, Path out, @Nullable Path avro, @Nullable Path proto) throws IOException {
        List<Path> written = new ArrayList<>();
        Located root = docs.root();
        SchemaFiles files = new SchemaFiles(docs);
        Located components = root.at("components");
        for (String name : names(components.at("schemas"))) {
            files.component(name, components.at("schemas").at(name));
        }
        Map<String, Located> messages = new LinkedHashMap<>();
        for (String name : names(components.at("messages"))) {
            collect(name, components.at("messages").at(name), docs, messages);
        }
        for (String name : names(root.at("channels"))) {
            Located channel = docs.follow(root.at("channels").at(name));
            for (String m : names(channel.at("messages"))) {
                collect(m, channel.at("messages").at(m), docs, messages);
            }
            for (String op : List.of("publish", "subscribe")) {
                Located message = channel.at(op).at("message");
                if (message.node().isMissingNode()) continue;
                String id = channel.at(op).node().path("operationId").asText(name + "-" + op);
                JsonNode oneOf = message.node().path("oneOf");
                for (int i = 0; i < oneOf.size(); i++) {
                    collect(id + "-" + i, new Located(oneOf.get(i), message.file()), docs, messages);
                }
                if (!message.node().has("oneOf")) collect(id, message, docs, messages);
            }
        }
        Map<String, JsonNode> avroFiles = new LinkedHashMap<>();
        Map<String, String> protoFiles = new LinkedHashMap<>();
        List<Located> referred = new ArrayList<>();
        for (Map.Entry<String, Located> e : messages.entrySet()) {
            Payload payload = Payload.of(e.getValue(), docs);
            if (payload.schema().node().isMissingNode()) continue;
            String name = className(e.getValue().node().path("name").asText(e.getKey()));
            if (payload.format().contains("protobuf")) {
                JsonNode text = docs.follow(payload.schema()).node();
                if (text.isTextual()) protoFiles.putIfAbsent(name, text.asText());
            } else if (payload.format().contains("apache.avro")) {
                avroFiles.putIfAbsent(name, docs.follow(payload.schema()).node());
            } else if (!payload.isJsonSchema()) {
                System.err.println("jk-asyncapi: " + e.getKey() + ": " + payload.format() + " payload not generated");
            } else if (docs.target(payload.schema()) != null) {
                referred.add(payload.schema());
            } else {
                files.payload(name, payload.schema());
            }
        }
        // What a payload is wholly a reference to is a class of its own name, taken after the document's.
        for (Located payload : referred) files.referred(payload);
        if (proto != null) {
            Files.createDirectories(proto);
            for (Map.Entry<String, String> f : protoFiles.entrySet()) {
                // protoc names the outer class after the file; a lower-case file keeps it from the message.
                Path file = proto.resolve(f.getKey().toLowerCase(Locale.ROOT) + ".proto");
                Files.writeString(file, f.getValue());
                written.add(file);
            }
        }
        if (avro != null) {
            Files.createDirectories(avro);
            for (Map.Entry<String, JsonNode> f : avroFiles.entrySet()) {
                Path file = avro.resolve(f.getKey() + ".avsc");
                Files.writeString(file, new ObjectMapper().writeValueAsString(f.getValue()));
                written.add(file);
            }
        }
        written.addAll(files.write(out));
        return written;
    }

    private static List<String> names(Located object) {
        List<String> out = new ArrayList<>();
        object.node().fieldNames().forEachRemaining(out::add);
        return out;
    }

    /**
     * A message, or the one it refers to: under {@code key}, or the name of what it refers to. The
     * same message met again is one; another of the same name gets a number.
     */
    private static void collect(String key, Located message, Documents docs, Map<String, Located> messages)
            throws IOException {
        Documents.Place target = docs.target(message);
        Located resolved = docs.follow(message);
        if (resolved.node().isMissingNode()) return;
        if (target != null && !target.at().matches()) key = target.name();
        String free = key;
        for (int i = 2; messages.containsKey(free); i++) {
            if (messages.get(free).equals(resolved)) return;
            free = key + i;
        }
        messages.put(free, resolved);
    }

    /** A message's payload: its format, its own or a 3.x multi-format object's, and its schema. */
    private record Payload(String format, Located schema) {
        static Payload of(Located message, Documents docs) throws IOException {
            String format = message.node().path("schemaFormat").asText("");
            Located payload = message.at("payload");
            Located multi = docs.follow(payload);
            if (multi.node().has("schemaFormat") && multi.node().has("schema")) {
                return new Payload(multi.node().get("schemaFormat").asText(), multi.at("schema"));
            }
            return new Payload(format, payload);
        }

        boolean isJsonSchema() {
            return format.isEmpty()
                    || format.contains("asyncapi")
                    || format.contains("schema+json")
                    || format.contains("schema+yaml");
        }
    }

    /** A schema or message name as a Java class name: {@code order-created} is {@code OrderCreated}. */
    static String className(String name) {
        StringBuilder out = new StringBuilder();
        boolean upper = true;
        for (char c : name.toCharArray()) {
            if (!Character.isLetterOrDigit(c)) {
                upper = true;
            } else {
                out.append(upper ? Character.toUpperCase(c) : c);
                upper = false;
            }
        }
        if (out.isEmpty() || !Character.isJavaIdentifierStart(out.charAt(0))) out.insert(0, '_');
        return out.toString();
    }
}
