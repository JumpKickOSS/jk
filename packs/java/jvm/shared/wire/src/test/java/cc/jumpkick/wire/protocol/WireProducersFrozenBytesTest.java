// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.wire.protocol;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.api.Test;

/**
 * The bytes the ack, report and session producers wrote by hand before they built through the one
 * JSON writer, spelled out from the old templates. The wire is frozen pre-1.0: a reordered field or
 * a changed null spelling is a different line to every client, and a round trip cannot see that.
 */
class WireProducersFrozenBytesTest {
    @Test
    void project_info_error_and_a_populated_line_round_trip_byte_for_byte() {
        assertThat(ProjectInfo.error("boom").encode())
                .isEqualTo(
                        "{\"type\":\"project-info-ack\",\"error\":\"boom\",\"group\":\"\",\"name\":\"\",\"version\":\"\","
                                + "\"jdk\":\"\",\"javaRelease\":0,\"kotlin\":false,\"kotlinVersion\":\"\",\"groovy\":false,"
                                + "\"groovyVersion\":\"\",\"layoutSimple\":true,\"workspaceRoot\":false,\"workspaceRootDir\":\"\","
                                + "\"modules\":{},\"application\":false,\"mainClass\":\"\",\"assembly\":false,\"applicationConfig\":\"\","
                                + "\"nativeMode\":\"DISABLED\",\"graal\":\"\",\"springBoot\":false,\"springBootVersion\":\"\","
                                + "\"formatStyle\":\"\",\"formatJava\":\"\",\"formatKotlin\":\"\",\"hasLock\":false,\"lockJdk\":\"\","
                                + "\"mainJarPath\":\"\",\"assemblyJarPath\":\"\",\"nativeBinPath\":\"\",\"nativeLibPath\":\"\","
                                + "\"pathDeps\":[],\"sourcesJarPath\":\"\",\"javadocJarPath\":\"\",\"envRefs\":[],\"sourceCount\":0,"
                                + "\"testCount\":0,\"nativeExplicitlyDisabled\":false,\"classesDir\":\"\",\"testClassesDir\":\"\","
                                + "\"kotlinClassesDir\":\"\",\"groovyClassesDir\":\"\",\"testResultsDir\":\"\","
                                + "\"lockStale\":false,\"scala\":false,\"scalaVersion\":\"\","
                                + "\"coordinatorOnly\":false,\"productLib\":\"\",\"productBin\":\"\",\"toolchains\":{},\"publishRepository\":\"\",\"publishSign\":false,\"publishKeyFile\":\"\",\"imageRegistry\":\"\",\"releasePublish\":\"\",\"releaseTag\":\"\",\"releaseFiles\":{},\"upstreams\":{},\"releaseBuild\":false,\"releaseLine\":\"\"}");
        // A populated line in the old template's order, with the three tri-state format flags present
        // and a null error: decode then encode must give the same bytes back.
        String line = "{\"type\":\"project-info-ack\",\"error\":null,\"group\":\"g\",\"name\":\"n\",\"version\":\"1\","
                + "\"jdk\":\"25\",\"javaRelease\":25,\"kotlin\":true,\"kotlinVersion\":\"2.4\",\"groovy\":false,"
                + "\"groovyVersion\":\"\",\"layoutSimple\":false,\"workspaceRoot\":true,\"workspaceRootDir\":\"/w\","
                + "\"modules\":{\"a/b\":\"a\",\"c\":\"\"},\"application\":true,\"mainClass\":\"M\",\"assembly\":true,"
                + "\"applicationConfig\":\"app.toml\",\"nativeMode\":\"AUTO\",\"graal\":\"25\",\"springBoot\":true,"
                + "\"springBootVersion\":\"4.1\",\"formatStyle\":\"palantir\",\"formatJava\":\"x\",\"formatKotlin\":\"y\","
                + "\"formatOptimizeImports\":true,\"formatImportOrder\":false,\"formatRemoveUnusedImports\":true,"
                + "\"hasLock\":true,\"lockJdk\":\"25\",\"mainJarPath\":\"/m.jar\",\"assemblyJarPath\":\"/a.jar\","
                + "\"nativeBinPath\":\"/bin\",\"nativeLibPath\":\"/lib\",\"pathDeps\":[\"../x\"],\"sourcesJarPath\":\"/s.jar\","
                + "\"javadocJarPath\":\"/j.jar\",\"envRefs\":[\"HOME\"],\"sourceCount\":3,\"testCount\":4,"
                + "\"nativeExplicitlyDisabled\":true,\"classesDir\":\"/c\",\"testClassesDir\":\"/tc\","
                + "\"kotlinClassesDir\":\"/kc\",\"groovyClassesDir\":\"/gc\",\"testResultsDir\":\"/tr\","
                + "\"lockStale\":true,\"scala\":true,"
                + "\"scalaVersion\":\"3.9\",\"coordinatorOnly\":false,\"productLib\":\"lib\",\"productBin\":\"jk\","
                + "\"toolchains\":{\"a/b\":\"temurin-21@21\",\"c\":\"@25\"},\"publishRepository\":\"r\",\"publishSign\":true,\"publishKeyFile\":\"k.asc\",\"imageRegistry\":\"ghcr.io/a\",\"releasePublish\":\"ci\",\"releaseTag\":\"v{version}\",\"releaseFiles\":{\"install.sh\":\"FLOOR=(.+)\"},\"upstreams\":{\"/w/a/b\":\"/w/c\"},\"releaseBuild\":true,\"releaseLine\":\"Release 1 (tag v1)\"}";
        assertThat(ProjectInfo.decode(line).encode()).isEqualTo(line);
    }
}
