// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner.env;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.InputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The probe repoints a class's {@code System.getenv} calls at the recorder by its constant pool
 * alone, and the recorder notes each lookup by name — never the value — and passes it on.
 */
class EnvProbeTest {

    /** A class that looks variables up, rewritten and loaded by its own loader below. */
    public static final class Reader {
        public static String path() {
            return Objects.requireNonNullElse(System.getenv("PATH"), "");
        }

        public static int all() {
            return System.getenv().size();
        }

        public static String throughTheMap() {
            return Objects.requireNonNullElse(System.getenv().get("HOME"), "");
        }
    }

    /** A class with no environment read. */
    public static final class Plain {
        public static int one() {
            return 1;
        }
    }

    /**
     * A value read through the no-argument map is noted by name as a lookup is: a suite that lists
     * the names and reads a few is keyed on the names and those values, not left unkeyed.
     */
    @Test
    void a_value_read_through_the_map_is_noted(@TempDir Path tmp) throws Exception {
        byte[] rewritten = Objects.requireNonNull(EnvProbe.repoint(bytesOf(Reader.class)));
        Class<?> probed = new ClassLoader(getClass().getClassLoader()) {
            Class<?> define() {
                return defineClass(Reader.class.getName(), rewritten, 0, rewritten.length);
            }
        }.define();
        System.setProperty(EnvLookups.CURRENT_TEST, "ex.MapTest");
        try {
            assertThat(probed.getMethod("throughTheMap").invoke(null))
                    .isEqualTo(Objects.requireNonNullElse(System.getenv("HOME"), ""));
        } finally {
            System.clearProperty(EnvLookups.CURRENT_TEST);
        }
        Path out = tmp.resolve("lookups").resolve("2.env");
        EnvLookups.writeTo(out);
        assertThat(Files.readAllLines(out))
                .anyMatch(line -> line.startsWith("ex.MapTest\t") && line.contains("\tHOME\t"))
                .anyMatch(line -> line.startsWith("ex.MapTest\t") && line.contains("\t" + EnvLookups.WHOLE_MAP + "\t"));
    }

    @Test
    void a_rewritten_class_reports_its_lookups_and_still_gets_the_values(@TempDir Path tmp) throws Exception {
        byte[] rewritten = Objects.requireNonNull(EnvProbe.repoint(bytesOf(Reader.class)));
        Class<?> probed = new ClassLoader(getClass().getClassLoader()) {
            Class<?> define() {
                return defineClass(Reader.class.getName(), rewritten, 0, rewritten.length);
            }
        }.define();
        System.setProperty(EnvLookups.CURRENT_TEST, "ex.SomeTest");
        try {
            assertThat(probed.getMethod("path").invoke(null)).isEqualTo(System.getenv("PATH"));
            assertThat(probed.getMethod("all").invoke(null))
                    .isEqualTo(System.getenv().size());
        } finally {
            System.clearProperty(EnvLookups.CURRENT_TEST);
        }

        Path out = tmp.resolve("lookups").resolve("1.env");
        EnvLookups.writeTo(out);
        assertThat(Files.readAllLines(out))
                .contains("ex.SomeTest\t" + Reader.class.getName() + "\tPATH\t" + EnvLookups.SET)
                .contains(
                        "ex.SomeTest\t" + Reader.class.getName() + "\t" + EnvLookups.WHOLE_MAP + "\t" + EnvLookups.SET)
                .noneMatch(line -> line.contains(Objects.requireNonNullElse(System.getenv("PATH"), "\u0000")));
    }

    @Test
    void a_class_without_an_environment_read_is_left_as_compiled() throws Exception {
        assertThat(EnvProbe.repoint(bytesOf(Plain.class))).isNull();
    }

    /** Sockets the rewrite did not reach are said, never left out as if the suite had opened none. */
    @Test
    void a_socket_class_left_as_it_was_is_an_unknown_host(@TempDir Path tmp) throws Exception {
        SocketPeers.writeTo(tmp.resolve("1.peers"), new Class<?>[0]);
        assertThat(tmp.resolve("1.peers")).isEmptyFile();
        SocketPeers.writeTo(tmp.resolve("2.peers"), new Class<?>[] {Plain.class});
        assertThat(Files.readAllLines(tmp.resolve("2.peers"))).containsExactly(SocketPeers.UNWATCHED);
    }

    private static byte[] bytesOf(Class<?> type) throws Exception {
        String resource = type.getName().replace('.', '/') + ".class";
        try (InputStream in =
                Objects.requireNonNull(EnvProbeTest.class.getClassLoader().getResourceAsStream(resource))) {
            return in.readAllBytes();
        }
    }
}
