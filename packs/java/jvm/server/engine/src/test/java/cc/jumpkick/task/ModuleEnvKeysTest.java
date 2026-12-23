// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** Each kind of environment read keys the readers it reaches, and only those. */
class ModuleEnvKeysTest {

    @TempDir
    Path tmp;

    /**
     * A manifest that names the cache key seed, in any place that hands a named variable on, keys a
     * plugin on it or sends it as a credential, is refused with the place and the reason: it would
     * otherwise reach a worker, a plugin's config or a repository server.
     */
    @Test
    void a_manifest_that_names_the_cache_key_seed_is_refused_where_it_names_it() {
        Map<String, String> places = new LinkedHashMap<>();
        places.put("[env]\noptional = [\"JK_CACHE_KEY_SEED\"]\n", "[env].optional[0]");
        places.put("[env]\nrequire = [\"jk_cache_key_seed\"]\n", "[env].require[0]");
        places.put("[env]\nvars = [\"JK_CACHE_KEY_SEED\"]\n", "[env].vars[0]");
        places.put(
                "[test]\nenv = [{ SEED = \"x-${JK_CACHE_KEY_SEED}\" }]\n", "test.env[0].SEED (${JK_CACHE_KEY_SEED})");
        places.put(
                "[java.repositories.corp]\nurl = \"https://repo.example.com\"\n"
                        + "password = \"${env:JK_CACHE_KEY_SEED}\"\n",
                "repositories.corp.password (${env:JK_CACHE_KEY_SEED})");
        places.put("[test]\nenv = [\"JK_CACHE_KEY_SEED\"]\n", "[test].env[0]");
        places.put("[test]\nenv = [{ JK_CACHE_KEY_SEED = \"x\" }]\n", "[test].env[0].JK_CACHE_KEY_SEED");
        places.put("""
                [java.android]
                namespace   = "t.app"
                compile-sdk = 34
                min-sdk     = 24

                [java.android.signing.release]
                store-file = "env:JK_CACHE_KEY_SEED"
                key-alias  = "upload"
                """, "a plugin table's env:JK_CACHE_KEY_SEED");
        int i = 0;
        for (Map.Entry<String, String> place : places.entrySet()) {
            Path dir = tmp.resolve("refused-" + i++);
            assertThatThrownBy(() -> projectIn(dir, place.getKey()))
                    .as(place.getKey())
                    .isInstanceOf(JkBuildParseException.class)
                    .hasMessageContaining(place.getValue() + " names ")
                    .hasMessageContaining("key seed")
                    .hasMessageContaining("so jk.toml may not name it");
        }
    }

    private static JkBuild projectIn(Path dir, String extra) throws Exception {
        Files.createDirectories(dir);
        Files.writeString(dir.resolve("jk.toml"), """
                name    = "m"
                version = "1.0.0"

                [java]
                group   = "com.example"

                """ + extra);
        return JkBuildParser.parse(dir.resolve("jk.toml"));
    }
}
