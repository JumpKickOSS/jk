// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.Optional;
import org.junit.jupiter.api.Test;

class SnapshotFilesTest {

    private static final String DIR = "cc/example/host/1.0.1-SNAPSHOT/";

    private static byte[] metadata(String versioning) {
        return ("<metadata><versioning>" + versioning + "</versioning></metadata>").getBytes(StandardCharsets.UTF_8);
    }

    private static final byte[] UNIQUE = metadata("""
            <snapshot><timestamp>20261025.201500</timestamp><buildNumber>3</buildNumber></snapshot>
            <snapshotVersions>
              <snapshotVersion><extension>jar</extension><value>1.0.1-20261025.201500-3</value></snapshotVersion>
              <snapshotVersion><extension>pom</extension><value>1.0.1-20261025.201500-3</value></snapshotVersion>
              <snapshotVersion><classifier>sources</classifier><extension>jar</extension>
                <value>1.0.1-20261025.201400-2</value></snapshotVersion>
            </snapshotVersions>
            """);

    @Test
    void a_file_takes_the_value_listed_for_its_classifier_and_extension() throws Exception {
        assertThat(SnapshotFiles.stamped(DIR + "host-1.0.1-SNAPSHOT.pom", UNIQUE))
                .contains(DIR + "host-1.0.1-20261025.201500-3.pom");
        assertThat(SnapshotFiles.stamped(DIR + "host-1.0.1-SNAPSHOT-sources.jar", UNIQUE))
                .contains(DIR + "host-1.0.1-20261025.201400-2-sources.jar");
    }

    @Test
    void a_file_the_list_leaves_out_takes_the_newest_build() throws Exception {
        assertThat(SnapshotFiles.stamped(DIR + "host-1.0.1-SNAPSHOT.module", UNIQUE))
                .contains(DIR + "host-1.0.1-20261025.201500-3.module");
    }

    @Test
    void a_local_copy_or_a_release_keeps_its_name() throws Exception {
        byte[] local = metadata("<snapshot><localCopy>true</localCopy></snapshot>");
        assertThat(SnapshotFiles.stamped(DIR + "host-1.0.1-SNAPSHOT.pom", local))
                .isEmpty();
        assertThat(SnapshotFiles.stamped("cc/example/host/1.0.1/host-1.0.1.pom", UNIQUE))
                .isEmpty();
    }

    @Test
    void the_metadata_sits_in_the_version_directory() {
        assertThat(SnapshotFiles.metadataPath(DIR + "host-1.0.1-SNAPSHOT.pom")).isEqualTo(DIR + "maven-metadata.xml");
    }

    @Test
    void metadata_that_cannot_be_read_is_not_metadata_that_names_nothing() throws Exception {
        String pom = DIR + "host-1.0.1-SNAPSHOT.pom";
        assertThat(SnapshotFiles.source(pom, path -> Optional.empty())).isEqualTo(new SnapshotFiles.Source(pom, null));
        SnapshotFiles.Source refused = SnapshotFiles.source(pom, path -> {
            throw new IOException(path + ": HTTP 503");
        });
        assertThat(refused.path()).isEqualTo(pom);
        assertThat(refused.unread()).hasMessageContaining("HTTP 503");
        assertThat(SnapshotFiles.source(pom, path -> Optional.of("not xml".getBytes(StandardCharsets.UTF_8)))
                        .unread())
                .hasMessageContaining("not a metadata document");
    }
}
