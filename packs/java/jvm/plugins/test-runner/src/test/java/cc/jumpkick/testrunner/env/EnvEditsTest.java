// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner.env;

import static org.assertj.core.api.Assertions.assertThat;

import java.lang.reflect.Field;
import java.util.LinkedHashMap;
import java.util.Map;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

/**
 * A test library sets variables by writing the field {@code m} of the map {@code System.getenv()}
 * returns, as the JDK's own keeps the live environment there (kotest's {@code withEnvironment}:
 * clear it, fill it with the whole environment wanted, and restore it after); the view a probed
 * class gets has that field, and what was written is what its lookups answer.
 */
class EnvEditsTest {

    @AfterEach
    void reset() {
        ((RecordingEnv) EnvLookups.getenv()).edits().reset();
    }

    @SuppressWarnings("unchecked")
    private static Map<String, String> editable() throws Exception {
        Map<String, String> env = EnvLookups.getenv();
        Field m = env.getClass().getDeclaredField("m");
        m.setAccessible(true);
        return (Map<String, String>) m.get(env);
    }

    @Test
    void whatATestWritesIntoTheMapsFieldIsTheEnvironment() throws Exception {
        String path = EnvLookups.getenv("PATH");
        Map<String, String> original = new LinkedHashMap<>(EnvLookups.getenv());
        assertThat(original).containsKey("PATH");

        Map<String, String> m = editable();
        assertThat(m).as("unwritten: empty, and the real environment answers").isEmpty();
        Map<String, String> wanted = new LinkedHashMap<>(original);
        wanted.put("JK_EDITED", "yes");
        m.clear();
        m.putAll(wanted);

        assertThat(EnvLookups.getenv("JK_EDITED")).isEqualTo("yes");
        assertThat(EnvLookups.getenv().get("JK_EDITED")).isEqualTo("yes");
        assertThat(EnvLookups.getenv().keySet()).contains("JK_EDITED", "PATH");
        assertThat(EnvLookups.getenv("PATH")).isEqualTo(path);

        m.clear();
        m.putAll(original);
        assertThat(EnvLookups.getenv("JK_EDITED")).as("restored").isNull();
        assertThat(EnvLookups.getenv("PATH")).isEqualTo(path);
    }
}
