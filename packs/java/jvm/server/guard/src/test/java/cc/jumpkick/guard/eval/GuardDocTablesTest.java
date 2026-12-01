// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import org.junit.jupiter.api.Test;

/**
 * The kind and key tables rendered from this tree's compiled schema. (The Java-only jk held them
 * against its manual, {@code docs/user/guards.md}, which is not in this repository.)
 */
class GuardDocTablesTest {

    @Test
    void a_table_carries_its_header_its_separator_and_pipe_free_cells() {
        List<String> schemas = GuardDocTables.schemas();
        assertThat(schemas.get(0)).isEqualTo("| kind | key | required | type | meaning |");
        assertThat(schemas.get(1)).isEqualTo("|---|---|---|---|---|");
        assertThat(schemas).anyMatch(l -> l.startsWith("| depend | convergence |  | bool | "));
        assertThat(schemas).allMatch(l -> l.startsWith("|") && l.endsWith("|"));
    }
}
