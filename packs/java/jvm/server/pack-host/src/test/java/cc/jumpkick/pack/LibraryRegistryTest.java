// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class LibraryRegistryTest {

    /** A jkd that answers fetch/get with the registry, or refuses when {@code down}. */
    private static final class FakeJkd implements JkdFetch.Caller {
        final List<String> asked = new ArrayList<>();
        final Path dir;
        boolean down;

        FakeJkd(Path dir) {
            this.dir = dir;
        }

        @Override
        public Map<String, Object> fetch(String url, String realm) throws IOException {
            asked.add(url);
            if (down) throw new IOException(url + ": connection refused");
            Path f = Files.createTempFile(dir, "fetch", ".body");
            Files.writeString(f, "[libraries]\neasymock = \"org.easymock:easymock\"\n");
            return J.obj("path", f.toString());
        }
    }

    @AfterEach
    void reset() {
        JkdHttp.through(null);
        System.clearProperty("jk.env.JK_HOME");
        System.clearProperty("jk.env.JK_LIBRARIES_DIST_MIRROR");
    }

    /** jk's model reading a manifest naming {@code name}: refused unless the store's registry names it. */
    private static String read(Path registry, String name) throws IOException {
        if (Files.isRegularFile(registry) && Files.readString(registry).contains(name + " =")) return name;
        throw new JkBuildParseException("jk.toml: test-dependencies." + name + ": unknown library `" + name
                + "`; write it as \"group:artifact:1.2.3\"");
    }

    private static FakeJkd home(Path tmp, int port) throws IOException {
        System.setProperty("jk.env.JK_HOME", tmp.resolve("home").toString());
        // A source of its own per test: a failed fetch closes its source for minutes.
        System.setProperty("jk.env.JK_LIBRARIES_DIST_MIRROR", "http://127.0.0.1:" + port + "/libs/");
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        JkdHttp.through(jkd);
        return jkd;
    }

    @Test
    void anUnknownNameFetchesTheRegistryOnceThenReadsAgain(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = home(tmp, 9101);
        Path registry = tmp.resolve("home/store/libs.global.toml");

        assertThat(LibraryRegistry.reading(false, () -> read(registry, "easymock")))
                .isEqualTo("easymock");
        assertThat(jkd.asked).containsExactly("http://127.0.0.1:9101/libs/libraries.toml");
        assertThat(registry).content().contains("easymock");

        // A fresh copy: a typo asks nothing and is refused as jk refuses it, the registry not blamed.
        assertThatThrownBy(() -> LibraryRegistry.reading(false, () -> read(registry, "easymok")))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("unknown library `easymok`")
                .hasMessageNotContaining("library registry");
        assertThat(jkd.asked).hasSize(1);

        // A name the catalog knows never reaches the network.
        assertThat(LibraryRegistry.reading(false, () -> "known")).isEqualTo("known");
        assertThat(jkd.asked).hasSize(1);
    }

    @Test
    void noCopyAndNoFetchSaysWhatIsMissingAndWhereItComesFrom(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = home(tmp, 9102);
        jkd.down = true;
        Path registry = tmp.resolve("home/store/libs.global.toml");
        assertThatThrownBy(() -> LibraryRegistry.reading(false, () -> read(registry, "easymock")))
                .hasMessageContaining("unknown library `easymock`")
                .hasMessageContaining(registry + " is missing")
                .hasMessageContaining("its fetch failed")
                .hasMessageContaining("http://127.0.0.1:9102/libs/libraries.toml");

        // Offline, by the request or by the session: nothing is asked, and the refusal says so.
        FakeJkd offlineJkd = home(tmp, 9103);
        assertThatThrownBy(() -> LibraryRegistry.reading(true, () -> read(registry, "easymock")))
                .hasMessageContaining("is missing, jk is offline");
        Session s = SessionContext.current();
        Session offline = s.withConfig(s.config().withOffline(true));
        assertThatThrownBy(() -> SessionContext.where(
                        offline, () -> LibraryRegistry.reading(false, () -> read(registry, "easymock"))))
                .hasMessageContaining("is missing, jk is offline");
        assertThat(offlineJkd.asked).isEmpty();
    }

    @Test
    void otherRefusalsAreNotTheRegistrys(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = home(tmp, 9104);
        assertThatThrownBy(() -> LibraryRegistry.reading(false, () -> {
                    throw new JkBuildParseException("jk.toml: [java] version: expected an integer");
                }))
                .hasMessage("jk.toml: [java] version: expected an integer");
        assertThat(jkd.asked).isEmpty();
        assertThat(LibraryRegistry.unknownName(new IllegalStateException(
                        "x", new JkBuildParseException("a: unknown library `foo-bar`; did you mean foo?"))))
                .isEqualTo("foo-bar");
    }
}
