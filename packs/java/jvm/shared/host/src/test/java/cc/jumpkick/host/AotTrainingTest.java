// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;

@DisabledOnOs(value = OS.WINDOWS, disabledReason = "the stand-in JVM is a shell script")
class AotTrainingTest {

    /**
     * A JVM that writes its flags into what it records and assembles, and refuses, as BellSoft's 26
     * does, a cache whose assembly matches {@code refused}.
     */
    private static AotTraining.Launcher jvm(Path dir, String refused) throws IOException {
        Path script = dir.resolve("java.sh");
        Files.writeString(script, """
                for a in "$@"; do
                  case "$a" in
                  -XX:AOTMode=*) mode=${a#*=} ;;
                  -XX:AOTConfiguration=*) conf=${a#*=} ;;
                  -XX:AOTCache=*) cache=${a#*=} ;;
                  esac
                done
                case "$mode" in
                record) echo recorded > "$conf" ;;
                create) test -s "$conf" && echo "linked $*" > "$cache" ;;
                on)
                  if grep -q -- '%s' "$cache"; then
                    echo '[0.011s][error][aot] java.lang.InternalError: (no message)'
                    exit 1
                  fi ;;
                esac
                """.formatted(refused));
        return runName -> List.of("sh", script.toString());
    }

    private static void train(Path dir, AotTraining.Launcher jvm) throws Exception {
        AotTraining.trainAotCache(
                jvm,
                List.of(),
                List.of("-jar", "app.jar"),
                AotTraining.Target.local(dir.resolve("app.aot")),
                AotTraining.Target.local(dir.resolve("app.conf")),
                Duration.ofSeconds(30),
                line -> {});
    }

    @Test
    void aCacheTheJvmTakesIsAssembledOnceWithItsLinkedClasses(@TempDir Path dir) throws Exception {
        train(dir, jvm(dir, "never written"));
        assertThat(dir.resolve("app.aot")).content().doesNotContain(AotTraining.NO_LINKING);
        assertThat(dir.resolve("app.conf")).doesNotExist();
    }

    @Test
    void aJvmThatRefusesLinkedClassesGetsACacheWithoutThem(@TempDir Path dir) throws Exception {
        // Refuses the first assembly, whose flags start with AOTMode; the second's do not.
        train(dir, jvm(dir, "linked -XX:AOTMode"));
        assertThat(dir.resolve("app.aot")).content().contains(AotTraining.NO_LINKING);
        assertThat(dir.resolve("app.conf")).doesNotExist();
    }

    @Test
    void aJvmThatRefusesBothFailsWithItsWords(@TempDir Path dir) throws Exception {
        AotTraining.Launcher jvm = jvm(dir, "linked");
        assertThatThrownBy(() -> train(dir, jvm))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("the JVM refused it")
                .hasMessageContaining("InternalError");
    }
}
