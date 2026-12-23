// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.testing.FakeClock;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A manifest's stamp ({@link FileStamp}) vouches for its content only once it is older than the
 * racy window, and an edit at the same size with the modification time put back moves it. CI runs
 * 47727465235 (the edit in the import's tick) and 47886130062 (the edit after a first build that
 * stamped the manifest settled) built a project imported as 1.2.3 and edited to 1.2.4 that way,
 * and the host answered the 1.2.3 member (no 1.2.4 jar), although jkd, whose stamps saw the edit,
 * asked it again.
 */
class ManifestsTest {

    private static final String AT_123 = "name     = \"tpl\"\nversion  = \"1.2.3\"\n\n[java]\nversion = 25\n";
    private static final String AT_124 = AT_123.replace("1.2.3", "1.2.4");

    @Test
    void aManifestEditedInItsOwnTimestampTickIsReadAgain(@TempDir Path dir) throws Exception {
        Path toml = dir.resolve("jk.toml");
        Files.writeString(toml, AT_123);
        FileTime written = Files.getLastModifiedTime(toml);
        Manifests manifests = learned(dir);
        assertThat(version(manifests, toml)).startsWith("1.2.3");
        assertThat(manifests.stamp())
                .as("a manifest written just now vouches for nothing")
                .isEmpty();

        Files.writeString(toml, AT_124);
        Files.setLastModifiedTime(toml, written);
        assertThat(version(manifests, toml)).startsWith("1.2.4");
    }

    @Test
    void aMemberReadUnderARacyStampIsNotKept(@TempDir Path dir) throws Exception {
        Path toml = dir.resolve("jk.toml");
        Files.writeString(toml, AT_123);
        FileTime written = Files.getLastModifiedTime(toml);
        Manifests manifests = new Manifests();
        Members members = new Members(manifests::stamp);
        Map<String, Object> p = J.obj("root", dir.toString(), "member", ".", "dir", dir.toString());
        manifests.learn(p);
        manifests.reading(() -> members.read(p));
        assertThat(members.get(".").declaredVersion()).isEqualTo("1.2.3");

        Files.writeString(toml, AT_124);
        Files.setLastModifiedTime(toml, written);
        manifests.reading(() -> members.read(p));
        assertThat(members.get(".").declaredVersion()).isEqualTo("1.2.4");
    }

    @Test
    void aSettledManifestEditedAtItsSizeWithItsTimePutBackIsReadAgain(@TempDir Path dir) throws Exception {
        Path toml = dir.resolve("jk.toml");
        Files.writeString(toml, AT_123);
        FileTime written = Files.getLastModifiedTime(toml);
        // Settled by a clock past the racy window, not by waiting it out or backdating the file:
        // the change time a write sets cannot be put back.
        Manifests manifests = new Manifests(settled());
        Members members = new Members(manifests::stamp);
        Map<String, Object> p = J.obj("root", dir.toString(), "member", ".", "dir", dir.toString());
        manifests.learn(p);
        String stamp = manifests.stamp();
        assertThat(stamp).as("a settled manifest's stamp").contains(toml.toString());
        assertThat(manifests.stamp()).as("holds across calls").isEqualTo(stamp);
        manifests.reading(() -> members.read(p));
        assertThat(members.get(".").declaredVersion()).isEqualTo("1.2.3");
        assertThat(version(manifests, toml)).startsWith("1.2.3");

        Files.writeString(toml, AT_124);
        Files.setLastModifiedTime(toml, written);
        assertThat(Files.size(toml)).isEqualTo(AT_123.length());
        assertThat(manifests.stamp()).isNotEqualTo(stamp);
        assertThat(version(manifests, toml)).startsWith("1.2.4");
        manifests.reading(() -> members.read(p));
        assertThat(members.get(".").declaredVersion()).isEqualTo("1.2.4");
    }

    /** A clock whose now is past the racy window of every file this test writes. */
    static Clock settled() {
        return new FakeClock().set(Clock.SYSTEM.instant().plusSeconds(3_600));
    }

    /** The version {@code toml} declares, read under {@code manifests} as a request reads it. */
    private static String version(Manifests manifests, Path toml) throws Exception {
        return manifests.reading(() -> JkBuildParser.parseLocal(toml).project().version());
    }

    private static Manifests learned(Path dir) {
        Manifests manifests = new Manifests();
        manifests.learn(J.obj("root", dir.toString(), "member", ".", "dir", dir.toString()));
        return manifests;
    }
}
