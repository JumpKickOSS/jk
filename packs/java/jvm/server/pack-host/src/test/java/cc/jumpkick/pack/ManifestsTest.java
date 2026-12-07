// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A manifest's size and modification time vouch for its content only once that time is older than
 * the racy window: an edit in the same timestamp tick keeps both. CI run 47727465235 built a
 * project imported as 1.2.3 and edited to 1.2.4 at the same size, and the host answered the 1.2.3
 * member (no 1.2.4 jar), although jkd, whose stamps saw the edit, asked it again.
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
        assertThat(manifests.texts().get(toml)).contains("1.2.3");
        assertThat(manifests.stamp())
                .as("a manifest written just now vouches for nothing")
                .isEmpty();

        Files.writeString(toml, AT_124);
        Files.setLastModifiedTime(toml, written);
        assertThat(manifests.texts().get(toml)).contains("1.2.4").doesNotContain("1.2.3");
    }

    @Test
    void aMemberReadUnderARacyStampIsNotKept(@TempDir Path dir) throws Exception {
        Path toml = dir.resolve("jk.toml");
        Files.writeString(toml, AT_123);
        FileTime written = Files.getLastModifiedTime(toml);
        Manifests manifests = new Manifests();
        Members members = new Members(manifests::stamp);
        Map<String, Object> p = J.obj("member", ".", "dir", dir.toString());
        manifests.learn(p);
        manifests.reading(() -> members.read(p));
        assertThat(members.get(".").declaredVersion()).isEqualTo("1.2.3");

        Files.writeString(toml, AT_124);
        Files.setLastModifiedTime(toml, written);
        manifests.reading(() -> members.read(p));
        assertThat(members.get(".").declaredVersion()).isEqualTo("1.2.4");
    }

    @Test
    void aSettledManifestsStampHoldsAcrossCalls(@TempDir Path dir) throws Exception {
        Path toml = dir.resolve("jk.toml");
        Files.writeString(toml, AT_123);
        Files.setLastModifiedTime(toml, FileTime.fromMillis(System.currentTimeMillis() - 10 * Manifests.RACY_MILLIS));
        Manifests manifests = learned(dir);
        String stamp = manifests.stamp();
        assertThat(stamp).contains(toml.toString());
        assertThat(manifests.stamp()).isEqualTo(stamp);
        assertThat(manifests.texts().get(toml)).contains("1.2.3");
    }

    @Test
    void racyIsTheWindowAfterTheWrite() {
        assertThat(Manifests.racy(1_000, 1_000)).isTrue();
        assertThat(Manifests.racy(1_000, 1_000 + Manifests.RACY_MILLIS)).isTrue();
        assertThat(Manifests.racy(1_000, 1_001 + Manifests.RACY_MILLIS)).isFalse();
    }

    private static Manifests learned(Path dir) {
        Manifests manifests = new Manifests();
        manifests.learn(J.obj("member", ".", "dir", dir.toString()));
        return manifests;
    }
}
