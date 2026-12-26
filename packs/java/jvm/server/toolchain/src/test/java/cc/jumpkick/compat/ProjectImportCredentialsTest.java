// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.UserConfigEditor;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class ProjectImportCredentialsTest {

    @Test
    void a_credential_an_import_finds_goes_to_the_machine_s_config(@TempDir Path dir) throws Exception {
        Path config = dir.resolve("config.toml");
        var table = new UserConfigEditor.CredentialTable(
                "kafka-helper",
                URI.create("https://registry.example.com"),
                Map.of("username", "${env:REGISTRY_KEY}", "password", "${env:REGISTRY_SECRET}"));

        List<Path> wrote = new ArrayList<>();
        ProjectImport.machineCredentials(ImportReport.builder().build(), List.of(table), config, wrote);

        assertThat(wrote).containsExactly(config);
        assertThat(Files.readString(config))
                .contains("[repositories.kafka-helper]")
                .contains("${env:REGISTRY_SECRET}");
    }
}
