// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The classes a split suite's JUnit 3 and 4 tests are queued as, named without a discovery ({@link VintageNames}). */
class VintageNamesTest {

    @AfterEach
    void dropNested() {
        MemberClasses.keep(false);
    }

    @Test
    void theRootsClassesThatMaySayJUnit3Or4AreNamedAsTheClassFilterAdmitsThem(@TempDir Path root) throws IOException {
        copy(root, JUnit3StyleFixture.class, TagEmptiedFixture.class, StaticInitFixture.class);
        Path nested = root.resolve(JUnit3StyleFixture.class.getName().replace('.', '/') + "$Inner.class");
        Files.write(nested, bytesOf(JUnit3StyleFixture.class));
        TestClassShape shape = new TestClassShape(root, getClass().getClassLoader());
        assertThat(VintageNames.of(root, null, shape))
                .as("a Jupiter test and a helper are no Vintage test; a nested class is left out")
                .containsExactly(JUnit3StyleFixture.class.getName());
        assertThat(VintageNames.of(root, "^(?!.*JUnit3Style.*).*$", shape)).isEmpty();
        MemberClasses.keep(true);
        assertThat(VintageNames.of(root, null, shape))
                .containsExactly(JUnit3StyleFixture.class.getName(), JUnit3StyleFixture.class.getName() + "$Inner");
    }

    @Test
    void aNamedClassTheLoaderCannotProduceFailsTheList(@TempDir Path root) {
        DiscoveryFailures loads = DiscoveryFailures.loading(
                root,
                List.of(JUnit3StyleFixture.class.getName(), "com.example.AbsentTest"),
                getClass().getClassLoader());
        ByteArrayOutputStream err = new ByteArrayOutputStream();
        assertThat(loads.report(new PrintStream(err, true, StandardCharsets.UTF_8)))
                .isTrue();
        assertThat(err.toString(StandardCharsets.UTF_8))
                .contains("1 class could not be loaded during discovery: com.example.AbsentTest");
    }

    @Test
    void aSelectionOfMethodsOrATagExpressionIsListedByADiscovery() {
        TagFilters none = new TagFilters(List.of(), List.of(), List.of());
        assertThat(VintageNames.listable(List.of(), none)).isTrue();
        assertThat(VintageNames.listable(MethodSelection.parse(List.of("a.BTest#c")), none))
                .isFalse();
        assertThat(VintageNames.listable(List.of(), new TagFilters(List.of("slow"), List.of(), List.of())))
                .isFalse();
    }

    private static void copy(Path root, Class<?>... classes) throws IOException {
        for (Class<?> c : classes) {
            Path file = root.resolve(c.getName().replace('.', '/') + ".class");
            Files.createDirectories(Objects.requireNonNull(file.getParent()));
            Files.write(file, bytesOf(c));
        }
    }

    private static byte[] bytesOf(Class<?> c) throws IOException {
        try (InputStream in = Objects.requireNonNull(
                c.getResourceAsStream("/" + c.getName().replace('.', '/') + ".class"), c.getName())) {
            return in.readAllBytes();
        }
    }
}
