// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.asyncapi;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.generate.GeneratorEntry;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.plugin.PluginConfig;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** AsyncAPI documents as the JSON Schemas of their payloads, and the classes jsonschema2pojo makes of them. */
class AsyncApiMainTest {

    private static final String V3 = """
            asyncapi: 3.0.0
            info: { title: Orders, version: 1.0.0 }
            channels:
              orders:
                address: orders
                messages:
                  orderCreated:
                    $ref: '#/components/messages/OrderCreated'
                  orderCancelled:
                    name: order-cancelled
                    payload:
                      type: object
                      properties:
                        id: { type: integer }
                        reason: { type: string }
            components:
              messages:
                OrderCreated:
                  payload:
                    $ref: '#/components/schemas/Order'
              schemas:
                Order:
                  type: object
                  properties:
                    id: { type: integer }
                    total: { $ref: '#/components/schemas/Money' }
                Money:
                  type: object
                  properties:
                    cents: { type: integer }
            """;

    private static final String V2 = """
            asyncapi: 2.6.0
            info: { title: Users, version: 1.0.0 }
            channels:
              user/signedup:
                subscribe:
                  operationId: userSignedUp
                  message:
                    payload:
                      type: object
                      properties:
                        email: { type: string, format: email }
              user/avro:
                publish:
                  message:
                    schemaFormat: application/vnd.apache.avro;version=1.9.0
                    payload: { type: record, name: Avro, fields: [] }
            """;

    @Test
    void a_v3_document_s_schemas_and_inline_payloads_become_schema_files_with_refs_to_each_other(@TempDir Path tmp)
            throws Exception {
        Path doc = tmp.resolve("asyncapi.yaml");
        Files.writeString(doc, V3);

        AsyncApiMain.extract(doc, tmp.resolve("out"));

        assertThat(tmp.resolve("out"))
                .isDirectoryContaining("glob:**/Order.json")
                .isDirectoryContaining("glob:**/Money.json")
                .isDirectoryContaining("glob:**/OrderCancelled.json")
                .isDirectoryNotContaining("glob:**/OrderCreated.json");
        assertThat(Files.readString(tmp.resolve("out/Order.json"))).contains("\"$ref\":\"Money.json\"");
    }

    @Test
    void a_v2_document_s_operation_payloads_are_named_by_operation_and_other_formats_skipped(@TempDir Path tmp)
            throws Exception {
        Path doc = tmp.resolve("asyncapi.yaml");
        Files.writeString(doc, V2);

        assertThat(AsyncApiMain.extract(doc, tmp.resolve("out"))).containsExactly(tmp.resolve("out/UserSignedUp.json"));
    }

    @Test
    void jsonschema2pojo_generates_the_payload_classes(@TempDir Path tmp) throws Exception {
        Path doc = tmp.resolve("asyncapi.yaml");
        Files.writeString(doc, V3);
        Path out = tmp.resolve("gen");

        AsyncApiMain.main(new String[] {"-t", out.toString(), "-p", "com.acme.orders", "-D", "--", doc.toString()});

        assertThat(out.resolve("com/acme/orders/Order.java")).exists();
        assertThat(out.resolve("com/acme/orders/Money.java")).exists();
        assertThat(out.resolve("com/acme/orders/OrderCancelled.java")).exists();
        assertThat(Files.readString(out.resolve("com/acme/orders/Order.java"))).contains("private Money total;");
    }

    /** A run leaves no scratch in the temp directory: the step runs again and again in a warm worker. */
    @Test
    void a_run_leaves_no_scratch_behind(@TempDir Path tmp) throws Exception {
        Path doc = tmp.resolve("asyncapi.yaml");
        Files.writeString(doc, V3);
        Set<String> before = scratch();

        AsyncApiMain.main(
                new String[] {"-t", tmp.resolve("gen").toString(), "-p", "com.acme.orders", "-D", "--", doc.toString()
                });

        assertThat(scratch()).isSubsetOf(before);
    }

    private static Set<String> scratch() throws Exception {
        Set<String> names = new TreeSet<>();
        PathUtil.forEachChild(Path.of(System.getProperty("java.io.tmpdir")), (p, attrs) -> {
            String name = p.getFileName().toString();
            if (name.startsWith("jk-asyncapi-")) names.add(name);
            return true;
        });
        return names;
    }

    /** An Avro payload compiles with the Avro compiler when the table sets avro. */
    @Test
    void an_avro_payload_compiles_beside_the_json_ones(@TempDir Path tmp) throws Exception {
        Path doc = tmp.resolve("asyncapi.yaml");
        Files.writeString(
                doc,
                V2.replace(
                        "payload: { type: record, name: Avro, fields: [] }",
                        "payload: { type: record, name: UserAvro, namespace: com.acme.avro, fields: [{ name: id, type: long }] }"));
        Path out = tmp.resolve("gen");

        AsyncApiMain.main(
                new String[] {"-t", out.toString(), "-p", "com.acme.users", AsyncApiMain.AVRO, "--", doc.toString()});

        assertThat(out.resolve("com/acme/users/UserSignedUp.java")).exists();
        assertThat(out.resolve("com/acme/avro/UserAvro.java")).exists();
    }

    /** A Protobuf payload's text becomes a .proto file named after its message. */
    @Test
    void a_protobuf_payload_becomes_a_proto_file(@TempDir Path tmp) throws Exception {
        Path doc = tmp.resolve("asyncapi.yaml");
        Files.writeString(doc, """
                asyncapi: 3.0.0
                info: { title: Shipping, version: 1.0.0 }
                channels:
                  shipping:
                    messages:
                      orderShipped:
                        payload:
                          schemaFormat: application/vnd.google.protobuf;version=3
                          schema: |
                            syntax = "proto3";
                            package acme;
                            message OrderShipped { int64 id = 1; }
                """);

        List<Path> written =
                AsyncApiMain.extract(new Documents(doc, false), tmp.resolve("json"), null, tmp.resolve("proto"));

        assertThat(written).containsExactly(tmp.resolve("proto/ordershipped.proto"));
        assertThat(Files.readString(written.getFirst())).contains("message OrderShipped");
    }

    @Test
    void the_table_names_its_documents_and_flags() {
        GeneratorEntry entry = AsyncApiPreset.entry(
                new PluginConfig("asyncapi", Map.of("package", "com.acme", "jsr303", true)),
                List.of(Path.of("/shelf/jk-asyncapi.jar")));

        assertThat(entry.stepName()).isEqualTo("generate-asyncapi");
        assertThat(entry.inputs()).containsExactly("src/main/asyncapi/asyncapi.yaml");
        assertThat(entry.args())
                .containsExactly(
                        "-t",
                        "${out}",
                        "-a",
                        "JACKSON",
                        "-p",
                        "com.acme",
                        "-303",
                        "-D",
                        "--module",
                        "${module.dir}",
                        "--",
                        "${inputs}");
        assertThat(entry.reads())
                .as("the directory the document's references may name files in is keyed")
                .containsExactly("src/main/asyncapi");
        assertThat(entry.classpath()).hasSize(2);
        assertThat(AsyncApiPreset.entry(new PluginConfig("asyncapi", Map.of("avro", "1.12.2")), List.of())
                        .args())
                .contains(AsyncApiMain.AVRO);
    }

    /**
     * A document split over files: a message, its payload and that payload's own schemas each in
     * another one, every reference read from the file it is in.
     */
    @Test
    void references_into_other_files_are_followed(@TempDir Path tmp) throws Exception {
        Path dir = split(tmp);
        Path out = tmp.resolve("gen");

        AsyncApiMain.main(new String[] {
            "-t",
            out.toString(),
            "-p",
            "com.acme",
            "-D",
            "--",
            dir.resolve("asyncapi.yaml").toString()
        });

        Path classes = out.resolve("com/acme");
        assertThat(Files.readString(classes.resolve("Order.java")))
                .contains("private Money total;")
                .contains("private Address shipTo;");
        assertThat(Files.readString(classes.resolve("Money.java"))).contains("private Integer cents;");
        assertThat(Files.readString(classes.resolve("Address.java"))).contains("private String street;");
        assertThat(Files.readString(classes.resolve("Money2.java")))
                .as("the document's own Money keeps its name")
                .contains("private String iso;");
    }

    private static Path split(Path tmp) throws Exception {
        Path dir = Files.createDirectories(tmp.resolve("api"));
        Files.writeString(dir.resolve("asyncapi.yaml"), """
                asyncapi: 3.0.0
                info: { title: Orders, version: 1.0.0 }
                channels:
                  orders:
                    messages:
                      orderCreated: { $ref: './messages/orders.yaml#/created' }
                components:
                  schemas:
                    Money: { type: object, properties: { cents: { type: integer } } }
                """);
        Files.createDirectories(dir.resolve("messages"));
        Files.writeString(dir.resolve("messages/orders.yaml"), """
                created:
                  payload: { $ref: '../order.json' }
                """);
        Files.writeString(dir.resolve("order.json"), """
                {"type": "object", "properties": {
                  "total": {"$ref": "asyncapi.yaml#/components/schemas/Money"},
                  "price": {"$ref": "common.yaml#/Money"},
                  "shipTo": {"$ref": "#/definitions/address"}},
                 "definitions": {"address": {"type": "object", "properties": {"street": {"type": "string"}}}}}
                """);
        Files.writeString(
                dir.resolve("common.yaml"), "Money: { type: object, properties: { iso: { type: string } } }\n");
        return dir;
    }

    /** What the step is not keyed on is refused by name, never read. */
    @ParameterizedTest
    @CsvSource({
        "https://example.com/order.json, names a URL",
        "../elsewhere/order.json, leaves the document's directory",
        "./gone.json, there is no",
        "common.yaml#/Nothing, names nothing in",
    })
    void a_reference_that_cannot_be_keyed_is_refused(String ref, String why, @TempDir Path tmp) throws Exception {
        Path dir = split(tmp);
        Files.createDirectories(tmp.resolve("elsewhere"));
        Files.writeString(tmp.resolve("elsewhere/order.json"), "{}");
        Files.writeString(
                dir.resolve("messages/orders.yaml"),
                "created: { payload: { $ref: '" + "%s' } }\n".formatted(ref.startsWith("https") ? ref : "../" + ref));

        assertThatThrownBy(() -> AsyncApiMain.extract(dir.resolve("asyncapi.yaml"), tmp.resolve("out")))
                .isInstanceOf(IOException.class)
                .hasMessageContaining(why)
                .hasMessageContaining(ref);
    }

    /** The module's root is no input of the step: a document there refers to no other file. */
    @Test
    void a_document_at_the_module_s_root_names_no_other_file(@TempDir Path tmp) throws Exception {
        Path dir = split(tmp);
        assertThatThrownBy(() -> AsyncApiMain.main(new String[] {
                    "-t",
                    tmp.resolve("gen").toString(),
                    "--module",
                    dir.toString(),
                    "--",
                    dir.resolve("asyncapi.yaml").toString()
                }))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("the document lies at the module's root");
    }

    @Test
    void names_become_class_names() {
        assertThat(AsyncApiMain.className("order-created")).isEqualTo("OrderCreated");
        assertThat(AsyncApiMain.className("user/signedup")).isEqualTo("UserSignedup");
        assertThat(AsyncApiMain.className("1st")).isEqualTo("_1st");
    }
}
