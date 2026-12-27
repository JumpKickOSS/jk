// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.Workspace.WorkspaceDependency;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

/** Processors run in the order the tables name them, a member of the workspace no earlier than it is named. */
class ProcessorTablesTest {

    private static final Resolutions.Pkg LOMBOK = pkg("maven:org.projectlombok:lombok");
    private static final Resolutions.Pkg MAPSTRUCT = pkg("maven:org.mapstruct:mapstruct-processor");
    private static final Resolutions.Pkg MAPSTRUCT_API = pkg("maven:org.mapstruct:mapstruct");

    @Test
    void anExternalProcessorNamedFirstRunsBeforeAMembers() throws Exception {
        JkBuild build = parse("""
                [java.processor-dependencies]
                lombok = "org.projectlombok:lombok:1.18.42"
                own-processor.workspace = true
                mapstruct-processor = "org.mapstruct:mapstruct-processor:1.6.3"
                """);

        assertThat(order(build, false)).containsExactly(LOMBOK.id(), "processor", MAPSTRUCT.id(), MAPSTRUCT_API.id());
    }

    @Test
    void aMembersProcessorNamedFirstRunsFirst() throws Exception {
        JkBuild build = parse("""
                [java.processor-dependencies]
                own-processor.workspace = true
                mapstruct-processor = "org.mapstruct:mapstruct-processor:1.6.3"
                lombok = "org.projectlombok:lombok:1.18.42"
                """);

        assertThat(order(build, false)).containsExactly("processor", MAPSTRUCT.id(), LOMBOK.id(), MAPSTRUCT_API.id());
    }

    @Test
    void aCoordinateOfTheWorkspacesCatalogKeepsItsPlace() throws Exception {
        JkBuild build = parse("""
                [java.processor-dependencies]
                lombok.workspace = true
                own-processor.workspace = true
                """);

        assertThat(order(build, false)).startsWith(LOMBOK.id(), "processor");
    }

    @Test
    void theTestsRunTheMainTablesThenTheirOwn() throws Exception {
        JkBuild build = parse("""
                [java.processor-dependencies]
                lombok = "org.projectlombok:lombok:1.18.42"

                [java.test-processor-dependencies]
                own-processor.workspace = true
                """);

        assertThat(order(build, true)).startsWith(LOMBOK.id(), "processor");
    }

    private static List<String> order(JkBuild build, boolean tests) {
        return ProcessorTables.order(
                        build,
                        tests,
                        Map.of("own-processor", "processor"),
                        Map.of(
                                "lombok",
                                new WorkspaceDependency(
                                        "org.projectlombok", "lombok", VersionSelector.parse("1.18.42"), null)),
                        List.of(MAPSTRUCT, MAPSTRUCT_API, LOMBOK))
                .stream()
                .map(e -> e.member() != null ? e.member() : e.pkg().id())
                .toList();
    }

    private static JkBuild parse(String tables) throws Exception {
        return JkBuildParser.parse("name = \"app\"\nversion = \"1\"\n[java]\ngroup = \"g\"\nversion = 25\n" + tables);
    }

    private static Resolutions.Pkg pkg(String id) {
        return new Resolutions.Pkg(id, "1", "central", "x.jar", null, null, "sha256:0", 1, null);
    }
}
