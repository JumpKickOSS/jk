// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import org.junit.jupiter.api.Test;

class LockSchemasTest {

    private static final String REGISTRY = "https://registry.example.com";

    private static final SchemaEntry ORDER = new SchemaEntry(
            null,
            REGISTRY,
            "orders-value",
            3,
            101,
            "AVRO",
            "sha256:" + "a".repeat(64),
            List.of(new SchemaEntry.Ref("acme.Money", "money", 1)));
    private static final SchemaEntry MONEY =
            new SchemaEntry(null, REGISTRY, "money", 1, 7, "avro", "sha256:" + "b".repeat(64), List.of());

    @Test
    void schema_rows_survive_a_write_and_a_read() {
        Lockfile lock = Lockfile.empty("0.0.0").withSchemas(List.of(ORDER, MONEY));

        String text = LockfileWriter.render(lock);

        assertThat(text).contains("[[schema]]\nregistry = \"" + REGISTRY + "\"\nsubject  = \"money\"\nversion  = 1\n");
        assertThat(text).contains("references = [{ name = \"acme.Money\", subject = \"money\", version = 1 }]");
        assertThat(LockfileReader.parse(text).schemas()).containsExactly(MONEY, ORDER);
    }
}
