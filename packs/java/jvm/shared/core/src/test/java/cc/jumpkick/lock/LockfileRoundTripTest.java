// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.InstallDestination;
import cc.jumpkick.model.Scope;
import java.time.Instant;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.junit.jupiter.api.Test;

class LockfileRoundTripTest {

    @Test
    void the_jdk_the_variants_were_chosen_for_round_trips() {
        Lockfile bounded = Lockfile.empty("test").withVariants(new Lockfile.VariantJdk(17, 11, 20));
        Lockfile open = Lockfile.empty("test").withVariants(new Lockfile.VariantJdk(25, 21, Integer.MAX_VALUE));

        assertThat(LockfileWriter.render(bounded)).contains("""

                [variants]
                jdk = 17
                jdk-lowest = 11
                jdk-highest = 20
                """);
        assertThat(LockfileWriter.render(open)).doesNotContain("jdk-highest");
        assertThat(LockfileReader.parse(LockfileWriter.render(bounded)).variants())
                .isEqualTo(bounded.variants());
        assertThat(LockfileReader.parse(LockfileWriter.render(open)).variants()).isEqualTo(open.variants());
        assertThat(LockfileReader.parse(LockfileWriter.render(Lockfile.empty("test")))
                        .variants())
                .isNull();
    }

    @Test
    void empty_lockfile_renders_deterministically() {
        Lockfile lock = Lockfile.empty("0.1.0-SNAPSHOT");
        String rendered = LockfileWriter.render(lock);

        // The header is deterministic; a floor-less lock is stamped with the FORMAT floor —
        // never the running version (the floor moves only when the lock format requires it).
        assertThat(rendered).startsWith("""
                version = 1
                generated-by = "jk 0.1.0-SNAPSHOT"
                resolution-algorithm = "pubgrub-v1"
                """);
        assertThat(rendered).contains("\njk-min = \"" + LockfileWriter.FORMAT_FLOOR + "\"\n");
        assertThat(rendered).doesNotContain("jk = {");
    }

    /**
     * A lock read with a floor below the format floor (written before the manifest shape it now
     * locks) is rewritten at the format floor: an older jk must refuse the project, not misread it.
     */
    @Test
    void a_rewritten_lock_never_keeps_a_floor_below_the_format_floor() {
        String old = """
                version = 1
                generated-by = "jk 0.10.0"
                resolution-algorithm = "pubgrub-v1"
                jk-min = "0.10"
                """;
        Lockfile read = LockfileReader.parse(old);
        assertThat(read.jkMin()).isEqualTo("0.10");

        String rewritten = LockfileWriter.render(read);

        assertThat(rewritten).contains("\njk-min = \"" + LockfileWriter.FORMAT_FLOOR + "\"\n");
        assertThat(LockfileReader.parse(rewritten).jkMin()).isEqualTo(LockfileWriter.FORMAT_FLOOR);
    }

    /**
     * 0.52.0 broke compatibility (jdk is a table only; rule packs are locked with source and
     * checksum), so a lock 0.51.1 wrote is rewritten at 0.52.0 and 0.51.1 refuses it.
     */
    @Test
    void a_lock_the_last_breaking_line_wrote_is_raised_to_0_52_0() {
        String old = """
                version = 1
                generated-by = "jk 0.51.1"
                resolution-algorithm = "pubgrub-v1"
                jk-min = "0.51.1"
                """;

        assertThat(LockfileReader.parse(LockfileWriter.render(LockfileReader.parse(old)))
                        .jkMin())
                .isEqualTo("0.52.0");
    }

    /**
     * A row this machine's installs served records that, and no directory: {@code
     * source = "local-install"} reads back as written, a bare source with no {@code +<url>}.
     */
    @Test
    void a_row_from_a_local_install_names_no_directory_and_round_trips() {
        Lockfile lock = new Lockfile(
                Lockfile.CURRENT_VERSION,
                "jk 0.1.0-SNAPSHOT",
                Lockfile.RESOLUTION_ALGORITHM,
                List.of(new Lockfile.Artifact(
                        "zz:liba", "0.1.0-SNAPSHOT", "local-install", "sha256:abcd", null, List.of())));

        String rendered = LockfileWriter.render(lock);

        assertThat(rendered).contains("source   = \"local-install\"").doesNotContain("file:");
        Lockfile.Artifact row = LockfileReader.parse(rendered).artifacts().getFirst();
        assertThat(row.source()).isEqualTo("local-install");
        assertThat(RepoSource.parse(row.source()).name()).isNull();
        assertThat(row.version()).isEqualTo("0.1.0-SNAPSHOT");
        assertThat(row.checksumHex()).isEqualTo("abcd");
    }

    @Test
    void jk_floor_round_trips_and_the_retired_artifact_pin_is_refused() {
        Lockfile lock = Lockfile.empty("0.1.0-SNAPSHOT").withJkMin("9.1.0");
        String rendered = LockfileWriter.render(lock);
        assertThat(rendered).contains("jk-min = \"9.1.0\"");
        assertThat(LockfileReader.parse(rendered).jkMin()).isEqualTo("9.1.0");

        // `jk-min` is the only spelling of the floor; the retired `jk = { version, sha256 }` table is
        // an unknown key, not a fallback.
        String retired = """
                version = 1
                generated-by = "jk 0.9.0"
                resolution-algorithm = "pubgrub-v1"
                jk = { version = "0.9.0", sha256 = "abcd" }
                """;
        assertThatThrownBy(() -> LockfileReader.parse(retired))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("unknown top-level key")
                .hasMessageContaining("jk");
    }

    @Test
    void git_source_package_round_trips() {
        Lockfile.Artifact.GitInfo git = new Lockfile.Artifact.GitInfo(
                "https://github.com/acme/widgets", "3f2a9c1b4d5e6f70819203a4b5c6d7e8f9012345", "tag:v1.4.0");
        Lockfile lock = new Lockfile(
                Lockfile.CURRENT_VERSION,
                "jk test",
                Lockfile.RESOLUTION_ALGORITHM,
                List.of(new Lockfile.Artifact(
                        "com.acme:widgets",
                        "1.4.0",
                        "git+https://github.com/acme/widgets",
                        "sha256:abcd",
                        null,
                        List.of(Scope.MAIN),
                        List.of(),
                        null,
                        git)));

        String rendered = LockfileWriter.render(lock);
        assertThat(rendered)
                .contains("git      = \"https://github.com/acme/widgets\"")
                .contains("rev      = \"3f2a9c1b4d5e6f70819203a4b5c6d7e8f9012345\"")
                .contains("ref      = \"tag:v1.4.0\"");

        Lockfile reparsed = LockfileReader.parse(rendered);
        assertThat(reparsed.artifacts()).singleElement().satisfies(p -> assertThat(p.git())
                .isEqualTo(git));
    }

    @Test
    void packages_render_sorted_by_name_then_version() {
        Lockfile lock = new Lockfile(
                Lockfile.CURRENT_VERSION,
                "jk 0.1.0-SNAPSHOT",
                Lockfile.RESOLUTION_ALGORITHM,
                List.of(
                        new Lockfile.Artifact(
                                "com.b:beta",
                                "1.0.0",
                                "central+https://repo.maven.apache.org/maven2/",
                                "sha256:bbbb",
                                null,
                                List.of()),
                        new Lockfile.Artifact(
                                "com.a:alpha",
                                "2.0.0",
                                "central+https://repo.maven.apache.org/maven2/",
                                "sha256:aaaa",
                                null,
                                List.of("com.b:beta@1.0.0"))));

        String rendered = LockfileWriter.render(lock);
        int alphaIdx = rendered.indexOf("com.a:alpha");
        int betaIdx = rendered.indexOf("com.b:beta");
        assertThat(alphaIdx).isPositive();
        assertThat(betaIdx).isGreaterThan(alphaIdx);
    }

    @Test
    void round_trip_preserves_content() {
        Lockfile original = new Lockfile(
                Lockfile.CURRENT_VERSION,
                "jk 0.1.0-SNAPSHOT",
                Lockfile.RESOLUTION_ALGORITHM,
                List.of(new Lockfile.Artifact(
                        "com.example:widget",
                        "1.2.3",
                        "central+https://repo.maven.apache.org/maven2/",
                        "sha256:0123abcd",
                        null,
                        List.of("com.example:dep@2.0.0"))));

        String rendered = LockfileWriter.render(original);
        Lockfile parsed = LockfileReader.parse(rendered);

        assertThat(parsed.version()).isEqualTo(original.version());
        assertThat(parsed.generatedBy()).isEqualTo(original.generatedBy());
        assertThat(parsed.resolutionAlgorithm()).isEqualTo(original.resolutionAlgorithm());
        assertThat(parsed.artifacts()).hasSize(1);
        assertThat(parsed.artifacts().getFirst().name()).isEqualTo("com.example:widget");
        assertThat(parsed.artifacts().getFirst().deps()).containsExactly("com.example:dep@2.0.0");
    }

    /** An edge line is the picked package at its picked version and nothing else. */
    @Test
    void an_edge_is_the_picked_version_alone() {
        Lockfile original = new Lockfile(
                Lockfile.CURRENT_VERSION,
                "jk 0.13.3",
                Lockfile.RESOLUTION_ALGORITHM,
                List.of(new Lockfile.Artifact(
                        "com.example:widget:jar:",
                        "1.2.3",
                        "central+https://repo.maven.apache.org/maven2/",
                        "sha256:0123abcd",
                        null,
                        List.of(Scope.MAIN),
                        List.of("com.example:other:jar:@1.0", "com.example:dep:jar:@2.0.0"))));

        String rendered = LockfileWriter.render(original);
        assertThat(rendered)
                .contains("deps = [\n  \"com.example:dep:jar:@2.0.0\",\n  \"com.example:other:jar:@1.0\",\n]")
                .doesNotContain("<-");

        Lockfile.Artifact parsed = LockfileReader.parse(rendered).artifacts().getFirst();
        assertThat(parsed.deps()).containsExactly("com.example:dep:jar:@2.0.0", "com.example:other:jar:@1.0");
    }

    /** A deps entry is one {@code module@version} token; anything with a space in it is not this format. */
    @Test
    void a_deps_entry_that_is_not_module_at_version_is_refused() {
        String lock = LockfileWriter.render(new Lockfile(
                        Lockfile.CURRENT_VERSION,
                        "jk 0.13.3",
                        Lockfile.RESOLUTION_ALGORITHM,
                        List.of(new Lockfile.Artifact(
                                "com.example:widget:jar:",
                                "1.2.3",
                                "central+https://repo.maven.apache.org/maven2/",
                                "sha256:0123abcd",
                                null,
                                List.of("com.example:dep:jar:@2.0.0")))))
                .replace("\"com.example:dep:jar:@2.0.0\"", "\"com.example:dep:jar:@2.0.0 <- [2.0,3.0)\"");

        assertThatThrownBy(() -> LockfileReader.parse(lock))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("com.example:dep:jar:@2.0.0 <- [2.0,3.0)")
                .hasMessageContaining("jk lock");
    }

    @Test
    void excluded_by_lines_round_trip_sorted() {
        Lockfile original = new Lockfile(
                Lockfile.CURRENT_VERSION,
                "jk 0.13.3",
                Lockfile.RESOLUTION_ALGORITHM,
                List.of(new Lockfile.Artifact(
                        "com.example:widget:jar:",
                        "1.2.3",
                        "central+https://repo.maven.apache.org/maven2/",
                        "sha256:0123abcd",
                        null,
                        List.of(Scope.MAIN),
                        List.of(),
                        null,
                        null,
                        null,
                        List.of("com.example:noise <- jk.toml:widget", "com.acme:util <- com.example:widget@1.2.3"))));

        String rendered = LockfileWriter.render(original);
        assertThat(rendered)
                .contains("excluded-by = [\n  \"com.acme:util <- com.example:widget@1.2.3\",\n"
                        + "  \"com.example:noise <- jk.toml:widget\",\n]");

        Lockfile.Artifact parsed = LockfileReader.parse(rendered).artifacts().getFirst();
        assertThat(parsed.excludedBy())
                .containsExactly("com.acme:util <- com.example:widget@1.2.3", "com.example:noise <- jk.toml:widget");
        assertThat(LockfileReader.parse(LockfileWriter.render(original))
                        .artifacts()
                        .getFirst()
                        .deps())
                .isEmpty();
    }

    /** A row only some platforms take says which; a row every platform takes says nothing. */
    @Test
    void platforms_round_trip_sorted_and_survive_every_with() {
        Lockfile original = new Lockfile(
                Lockfile.CURRENT_VERSION,
                "jk 0.73.0",
                Lockfile.RESOLUTION_ALGORITHM,
                List.of(
                        new Lockfile.Artifact(
                                        "org.openjfx:javafx-graphics:jar:mac-aarch64",
                                        "27.0.1",
                                        "central+https://repo.maven.apache.org/maven2/",
                                        "sha256:0123abcd",
                                        null,
                                        List.of(Scope.MAIN),
                                        List.of())
                                .withPlatforms(List.of("darwin-arm64", "darwin-amd64")),
                        new Lockfile.Artifact(
                                "org.openjfx:javafx-graphics:jar:",
                                "27.0.1",
                                "central+https://repo.maven.apache.org/maven2/",
                                "sha256:4567abcd",
                                null,
                                List.of(Scope.MAIN),
                                List.of())));

        String rendered = LockfileWriter.render(original);
        assertThat(rendered).contains("platforms = [\"darwin-amd64\", \"darwin-arm64\"]\n");
        assertThat(rendered.split("platforms = ", -1)).hasSize(2);

        List<Lockfile.Artifact> parsed = LockfileReader.parse(rendered).artifacts();
        Lockfile.Artifact mac = parsed.stream()
                .filter(a -> a.name().endsWith(":mac-aarch64"))
                .findFirst()
                .orElseThrow();
        assertThat(mac.platforms()).containsExactly("darwin-amd64", "darwin-arm64");
        assertThat(mac.withScopes(List.of(Scope.TEST))
                        .withLicenses(List.of("MIT"))
                        .withDeps(List.of("g:a:jar:@1"))
                        .platforms())
                .isEqualTo(mac.platforms());
        assertThat(mac.takenOn("darwin-arm64")).isTrue();
        assertThat(mac.takenOn("linux-amd64")).isFalse();
        assertThat(mac.takenOn(null)).isFalse();
        Lockfile.Artifact plain = parsed.stream()
                .filter(a -> a.name().endsWith(":jar:"))
                .findFirst()
                .orElseThrow();
        assertThat(plain.platforms()).isEmpty();
        assertThat(plain.takenOn(null)).isTrue();
    }

    @Test
    void added_by_lines_round_trip_sorted() {
        Lockfile original = new Lockfile(
                Lockfile.CURRENT_VERSION,
                "jk 0.13.3",
                Lockfile.RESOLUTION_ALGORITHM,
                List.of(new Lockfile.Artifact(
                                "io.quarkus:quarkus-rest-kotlin:jar:",
                                "3.40.1",
                                "central+https://repo.maven.apache.org/maven2/",
                                "sha256:0123abcd",
                                null,
                                List.of(Scope.MAIN),
                                List.of())
                        .withAddedBy(List.of(
                                "io.quarkus:quarkus-rest when io.quarkus:quarkus-kotlin",
                                "io.quarkus:quarkus-other when io.quarkus:quarkus-kotlin"))));

        String rendered = LockfileWriter.render(original);
        assertThat(rendered.substring(rendered.indexOf("[[artifact]]")))
                .contains("added-by = [\n  \"io.quarkus:quarkus-other when io.quarkus:quarkus-kotlin\",\n"
                        + "  \"io.quarkus:quarkus-rest when io.quarkus:quarkus-kotlin\",\n]");

        Lockfile.Artifact parsed = LockfileReader.parse(rendered).artifacts().getFirst();
        assertThat(parsed.addedBy())
                .containsExactly(
                        "io.quarkus:quarkus-other when io.quarkus:quarkus-kotlin",
                        "io.quarkus:quarkus-rest when io.quarkus:quarkus-kotlin");
        assertThat(parsed.withScopes(List.of(Scope.TEST)).addedBy()).isEqualTo(parsed.addedBy());
    }

    /** A tool row is one digest, one per platform as dotted {@code sha256.<classifier>} keys, or a URL's. */
    @Test
    void tool_rows_round_trip() {
        Lockfile lock = Lockfile.empty("test")
                .withTools(List.of(
                        new ToolEntry(
                                "com.google.protobuf:protoc",
                                "4.33.1",
                                "exe",
                                null,
                                null,
                                Map.of("osx-aarch_64", "a".repeat(64), "linux-x86_64", "b".repeat(64))),
                        ToolEntry.single(Coordinate.parse("com.android.tools:r8:9.5.28"), "c".repeat(64)),
                        ToolEntry.atUrl("https://example.com/rules.xml", "d".repeat(64))));
        String rendered = LockfileWriter.render(lock);
        assertThat(rendered)
                .contains("[[tool]]\ncoordinate = \"com.google.protobuf:protoc\"")
                .contains("type       = \"exe\"")
                .contains("sha256.linux-x86_64 = ")
                .contains("checksum   = \"sha256:" + "c".repeat(64) + "\"")
                .contains("[[tool]]\nurl      = \"https://example.com/rules.xml\"\nchecksum = \"sha256:"
                        + "d".repeat(64));
        Lockfile back = LockfileReader.parse(rendered);
        assertThat(back.tools()).containsExactlyInAnyOrderElementsOf(lock.tools());
        assertThat(back.toolRow(Coordinate.parse("com.google.protobuf:protoc:4.33.1:osx-aarch_64!exe")))
                .isNotNull()
                .extracting(row -> row.sha256Hex("osx-aarch_64"))
                .isEqualTo("a".repeat(64));
        assertThat(back.toolRow(Coordinate.parse("com.google.protobuf:protoc:4.33.1:windows-x86_64!exe")))
                .isNull();
        assertThat(ToolEntry.urlSha256In(back.tools(), "https://example.com/rules.xml"))
                .isEqualTo("d".repeat(64));
    }

    /** A classifier holding a dot is one quoted key, read back by the row grammar and by TOML alike. */
    @Test
    void a_tool_classifier_with_a_dot_round_trips() {
        Lockfile lock = Lockfile.empty("test")
                .withTools(List.of(
                        new ToolEntry("com.example:jre", "8", "zip", null, null, Map.of("jdk1.8", "a".repeat(64)))));
        String rendered = LockfileWriter.render(lock);
        assertThat(rendered).contains("sha256.\"jdk1.8\" = ");
        assertThat(LockfileReader.readRows(rendered, "<string>").tools()).containsExactlyElementsOf(lock.tools());
        assertThat(LockfileReader.readToml(rendered, "<string>").tools()).containsExactlyElementsOf(lock.tools());
    }

    /**
     * A closure a plugin resolved is one row naming the plugin and closure, the module it answers
     * for, the plugin that answered, the digest of its inputs, and each file with its own digest on
     * one line — POMs among them — written after every other tool row.
     */
    @Test
    void a_resolved_closure_round_trips_with_each_file_on_one_line() {
        Map<Coordinate, String> files = new LinkedHashMap<>();
        files.put(Coordinate.parse("io.quarkus:quarkus-arc-deployment:3.40.1"), "e".repeat(64));
        files.put(Coordinate.parse("io.quarkus:quarkus-arc-deployment:3.40.1!pom"), "f".repeat(64));
        Lockfile lock = Lockfile.empty("test")
                .withTools(List.of(
                        ToolEntry.resolved(
                                "quarkus/deployment", "api", "quarkus 1.0.0 jk 0.50.2", "9".repeat(64), files),
                        ToolEntry.resolved(
                                "quarkus/deployment", null, "quarkus 1.0.0 jk 0.50.2", "8".repeat(64), files),
                        ToolEntry.single(Coordinate.parse("com.android.tools:r8:9.5.28"), "c".repeat(64))));
        String rendered = LockfileWriter.render(lock);
        assertThat(rendered)
                .contains("[[tool]]\nresolved-by = \"quarkus/deployment\"\nmodule      = \"api\"\n"
                        + "plugin      = \"quarkus 1.0.0 jk 0.50.2\"\ninputs      = \"sha256:" + "9".repeat(64)
                        + "\"\nfiles = [\n  \"io.quarkus:quarkus-arc-deployment:3.40.1 sha256:" + "e".repeat(64)
                        + "\",\n  \"io.quarkus:quarkus-arc-deployment:3.40.1!pom sha256:" + "f".repeat(64) + "\",\n]");
        assertThat(rendered.indexOf("resolved-by")).isGreaterThan(rendered.indexOf("com.android.tools:r8"));

        Lockfile back = LockfileReader.parse(rendered);
        assertThat(back.tools()).containsExactlyInAnyOrderElementsOf(lock.tools());
        ToolEntry row = Objects.requireNonNull(ToolEntry.resolvedIn(back.tools(), "quarkus/deployment", "api"));
        assertThat(row.files()).isEqualTo(files);
        assertThat(row.inputsHex()).isEqualTo("9".repeat(64));
        assertThat(Objects.requireNonNull(ToolEntry.resolvedIn(back.tools(), "quarkus/deployment", ""))
                        .inputsHex())
                .as("the lock's own module")
                .isEqualTo("8".repeat(64));
        assertThat(ToolEntry.resolvedIn(back.tools(), "quarkus/deployment", "web"))
                .isNull();
        // A resolved row pins its files itself: it is no single-artifact row and no tool closure.
        assertThat(back.toolRow(Coordinate.parse("io.quarkus:quarkus-arc-deployment:3.40.1")))
                .isNull();
        assertThat(row.isClosure()).isFalse();
    }

    /** A resolved row carries its plugin, inputs and files alone; a file without its digest is refused. */
    @Test
    void a_resolved_row_refuses_what_it_cannot_carry() {
        String header = LockfileWriter.render(Lockfile.empty("test"));
        assertThatThrownBy(() -> LockfileReader.parse(header + """

                        [[tool]]
                        resolved-by = "quarkus/deployment"
                        plugin      = "quarkus 1.0.0"
                        inputs      = "sha256:%s"
                        files = ["io.quarkus:quarkus-arc-deployment:3.40.1"]
                        """.formatted("9".repeat(64))))
                .hasMessageContaining("io.quarkus:quarkus-arc-deployment:3.40.1")
                .hasMessageContaining("<coordinate> sha256:<hex>");
        assertThatThrownBy(() -> LockfileReader.parse(header + """

                        [[tool]]
                        resolved-by = "quarkus/deployment"
                        files = []
                        """)).hasMessageContaining("inputs");
    }

    /**
     * A digest names a file in the store, so a lock row's digest is 64 hex digits and nothing else:
     * a path segment or a {@code ..} smuggled in as one is refused where the lock is read.
     */
    @Test
    void a_digest_that_is_not_hex_is_refused_where_the_lock_is_read() {
        String traversal = "abcd" + "/".repeat(42) + "../../../.ssh/id_x";
        assertThatThrownBy(() -> ToolEntry.resolved(
                        "quarkus/deployment",
                        null,
                        "quarkus 1.0.0",
                        "9".repeat(64),
                        Map.of(Coordinate.parse("x:y:1"), traversal.substring(0, 64))))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("x:y:1");
        assertThatThrownBy(() -> ToolEntry.single(Coordinate.parse("x:y:1"), "../" + "a".repeat(61)))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("sha256:<hex>");
        assertThatThrownBy(() -> ToolEntry.single(Coordinate.parse("x:y:1"), "a".repeat(63)))
                .isInstanceOf(IllegalArgumentException.class);
        assertThatThrownBy(() -> new ToolEntry("x:y", "1", "exe", null, null, Map.of("linux-x86_64", "z".repeat(64))))
                .hasMessageContaining("sha256.linux-x86_64");
    }

    @Test
    void kotlin_version_round_trips() {
        Lockfile original = Lockfile.empty("0.1.0-SNAPSHOT", JdkPin.suggested("temurin", "25.0.3"))
                .withKotlin("2.3.21");
        String rendered = LockfileWriter.render(original);
        assertThat(rendered).contains("kotlin = \"2.3.21\"");

        Lockfile parsed = LockfileReader.parse(rendered);
        assertThat(parsed.kotlin()).isEqualTo("2.3.21");
        assertThat(parsed.jdk()).isEqualTo(JdkPin.suggested("temurin", "25.0.3"));
    }

    @Test
    void jdk_and_graal_pins_round_trip() {
        Lockfile original = Lockfile.empty("0.1.0-SNAPSHOT", JdkPin.suggested("temurin", "25.0.4.1"))
                .withGraal(GraalPin.suggested("graalvm-ce", "25.0.4"));
        String rendered = LockfileWriter.render(original);
        assertThat(rendered)
                .contains("[jdk]\nsuggested-vendor = \"temurin\"\nsuggested-version = \"25.0.4.1\"\n")
                .contains("[graal]\nsuggested-vendor = \"graalvm-ce\"\nsuggested-version = \"25.0.4\"\n")
                .doesNotContain("jdk = ")
                .doesNotContain("required-");
        Lockfile parsed = LockfileReader.parse(rendered);
        assertThat(parsed.jdk()).isEqualTo(original.jdk());
        assertThat(parsed.graal()).isEqualTo(original.graal());
    }

    @Test
    void required_pins_round_trip_and_leave_the_suggestion_out() {
        Lockfile original = Lockfile.empty("0.1.0-SNAPSHOT", new JdkPin("", "25", "microsoft", ""))
                .withGraal(new GraalPin("", "", "graalvm-ce", "25.0.4"));
        String rendered = LockfileWriter.render(original);
        assertThat(rendered)
                .contains("[jdk]\nsuggested-version = \"25\"\nrequired-vendor = \"microsoft\"\n")
                .contains("[graal]\nrequired-vendor = \"graalvm-ce\"\nrequired-version = \"25.0.4\"\n");
        Lockfile parsed = LockfileReader.parse(rendered);
        assertThat(parsed.jdk()).isEqualTo(original.jdk());
        assertThat(parsed.graal()).isEqualTo(original.graal());
    }

    @Test
    void the_old_vendor_version_shape_is_rejected_rather_than_guessed_at() {
        String legacy = """
                version = 1
                generated-by = "jk 0.1.0"
                resolution-algorithm = "nearest-wins"

                [jdk]
                vendor  = "temurin"
                version = "25.0.4"
                """;
        assertThatThrownBy(() -> LockfileReader.parse(legacy))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("re-run `jk lock`");
    }

    @Test
    void any_version_other_than_one_is_rejected() {
        for (int v : new int[] {0, 2, 3}) {
            String lock = """
                    version = %d
                    generated-by = "jk 0.1.0"
                    resolution-algorithm = "pubgrub-v1"
                    """.formatted(v);
            assertThatThrownBy(() -> LockfileReader.parse(lock))
                    .isInstanceOf(IllegalArgumentException.class)
                    .hasMessageContaining("schema version " + v + " is not supported")
                    .hasMessageContaining("this JumpKick reads v1");
        }
    }

    @Test
    void absent_kotlin_is_not_rendered() {
        String rendered = LockfileWriter.render(Lockfile.empty("0.1.0-SNAPSHOT"));
        assertThat(rendered).doesNotContain("kotlin =");
        assertThat(LockfileReader.parse(rendered).kotlin()).isNull();
    }

    @Test
    void scala_compiler_pin_round_trips() {
        Lockfile original = Lockfile.empty("0.1.0-SNAPSHOT").withScala("3.8.4");
        String rendered = LockfileWriter.render(original);
        assertThat(rendered).contains("scala = \"3.8.4\"");
        assertThat(LockfileReader.parse(rendered).scala()).isEqualTo("3.8.4");
        assertThat(LockfileWriter.render(Lockfile.empty("0.1.0-SNAPSHOT"))).doesNotContain("scala =");
    }

    @Test
    void module_entries_round_trip() {
        Lockfile original = Lockfile.empty("0.1.0-SNAPSHOT")
                .withModules(List.of(
                        new ModuleEntry(".", "com.example", "root", "1.2.3", 25, null, null, "Root", null, null),
                        new ModuleEntry(
                                "lib",
                                "com.example",
                                "lib",
                                "1.2.3",
                                25,
                                "2.4.10",
                                null,
                                null,
                                "publish",
                                false,
                                InstallDestination.JK)));

        String rendered = LockfileWriter.render(original);
        assertThat(rendered)
                .contains("[[module]]")
                .contains("path    = \".\"")
                .contains("path    = \"lib\"")
                .contains("version = \"1.2.3\"")
                .doesNotContain("jdk     =")
                .contains("java    = 25")
                .contains("kotlin  = \"2.4.10\"")
                .contains("sources = \"publish\"")
                .contains("m2.integration = false")
                .contains("install.destination = \"jk\"");

        // Whole records, not selected keys: a component the writer forgets to emit is a silent
        // data loss on the next read, and a per-field assertion list never notices the new one.
        Lockfile parsed = LockfileReader.parse(rendered);
        assertThat(parsed.modules()).containsExactlyElementsOf(original.modules());
    }

    @Test
    void module_scala_pin_round_trips() {
        Lockfile original = Lockfile.empty("0.1.0-SNAPSHOT")
                .withModules(List.of(new ModuleEntry(
                        ".", "com.example", "app", "1.0.0", 25, null, null, "3", null, null, null, null)));
        String rendered = LockfileWriter.render(original);
        assertThat(rendered).contains("scala   = \"3\"");
        assertThat(LockfileReader.parse(rendered).modules().getFirst().scala()).isEqualTo("3");
    }

    /**
     * The reachability-metadata repository is an input to {@code native-image} and therefore a lock
     * fact. It sits in its own {@code [native]} table rather than an {@code [[artifact]]}
     * row: it is on no classpath and in no scope, and the artifact table is the solver's output.
     */
    @Test
    void the_native_metadata_pin_round_trips() {
        Lockfile original = Lockfile.empty("0.1.0-SNAPSHOT")
                .withNativeMetadata(new Lockfile.NativeMetadata("1.2.0", "sha256:" + "ab".repeat(32)))
                .withArtifacts(List.of(new Lockfile.Artifact(
                        "com.example:widget", "1.0.0", "central", null, null, List.of(Scope.MAIN), List.of())));
        String rendered = LockfileWriter.render(original);

        assertThat(rendered).contains("[native]\nmetadata-repository = \"1.2.0\"\n");
        // The [[artifact]] rows below must not have been swallowed into [native].
        Lockfile parsed = LockfileReader.parse(rendered);
        assertThat(parsed.artifacts()).hasSize(1);
        assertThat(parsed.nativeMetadata()).isEqualTo(original.nativeMetadata());
        assertThat(Objects.requireNonNull(parsed.nativeMetadata()).checksumHex())
                .isEqualTo("ab".repeat(32));
    }

    /** Locks written before the pin existed read as "no pin", not as a version to guess at. */
    @Test
    void a_lock_without_the_native_table_has_no_pin() {
        assertThat(LockfileReader.parse("""
                        version = 1
                        generated-by = "jk 0.9.0"
                        resolution-algorithm = "pubgrub-v1"
                        """).nativeMetadata()).isNull();
        // A table with no version is the same as no table: there is nothing to extract.
        assertThat(LockfileReader.parse("""
                        version = 1
                        generated-by = "jk 0.9.0"
                        resolution-algorithm = "pubgrub-v1"

                        [native]
                        checksum = "sha256:dead"
                        """).nativeMetadata()).isNull();
    }

    @Test
    void plugin_rows_pin_a_jar_by_checksum_or_a_workspace_module_by_path() {
        Lockfile original = Lockfile.empty("0.1.0-SNAPSHOT")
                .withPlugins(List.of(
                        Lockfile.PluginEntry.fetched(
                                "com.acme:rules",
                                "2.0.0",
                                "sha256:" + "ab".repeat(32),
                                "jumpkick+https://jumpkick.build/repo/"),
                        Lockfile.PluginEntry.workspace("cc.jumpkick:jk-guards-junit", "0.1.0", "shared/guard-api")));
        String rendered = LockfileWriter.render(original);
        assertThat(rendered)
                .contains("source     = \"jumpkick+https://jumpkick.build/repo/\"")
                .contains("checksum   = \"sha256:" + "ab".repeat(32) + "\"")
                .contains("path       = \"shared/guard-api\"");

        Lockfile parsed = LockfileReader.parse(rendered);
        assertThat(parsed.plugins()).containsExactlyInAnyOrderElementsOf(original.plugins());
        Lockfile.PluginEntry workspace = parsed.plugins().stream()
                .filter(Lockfile.PluginEntry::isWorkspace)
                .findFirst()
                .orElseThrow();
        assertThat(workspace.checksum()).isNull();
        assertThat(workspace.sha256Hex()).isNull();
        assertThat(workspace.path()).isEqualTo("shared/guard-api");

        // A digest and a module path together say nothing about which one verifies.
        assertThatThrownBy(() -> new Lockfile.PluginEntry("com.acme:rules", "2.0.0", "sha256:00", "rules"))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("both `checksum` and `path`");
        String both = """
                version = 1
                generated-by = "jk 0.1.0"
                resolution-algorithm = "pubgrub-v1"

                [[plugin]]
                coordinate = "com.acme:rules"
                version    = "2.0.0"
                checksum   = "sha256:00"
                path       = "rules"
                """;
        assertThatThrownBy(() -> LockfileReader.parse(both))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("both `checksum` and `path`");
    }

    /** A first-party plugin at a pre-release version is the version and nothing else. */
    @Test
    void a_version_only_plugin_row_round_trips_without_a_digest() {
        Lockfile original = Lockfile.empty("0.13.3")
                .withPlugins(List.of(Lockfile.PluginEntry.versionOnly("cc.jumpkick:jk-minified", "0.13.3")));
        String rendered = LockfileWriter.render(original);
        assertThat(rendered)
                .contains("coordinate = \"cc.jumpkick:jk-minified\"")
                .contains("version    = \"0.13.3\"")
                .doesNotContain("checksum")
                .doesNotContain("path       =");

        Lockfile.PluginEntry parsed = LockfileReader.parse(rendered).plugins().getFirst();
        assertThat(parsed).isEqualTo(original.plugins().getFirst());
        assertThat(parsed.isVersionOnly()).isTrue();
        assertThat(parsed.isWorkspace()).isFalse();
        assertThat(parsed.sha256Hex()).isNull();
    }

    /** The writer's build and its time sit beside {@code generated-by}; a lock without them reads as unstamped. */
    @Test
    void the_writers_build_and_its_time_round_trip() {
        Instant at = Instant.parse("2026-09-17T15:57:16Z");
        Lockfile lock = Lockfile.empty("0.13.7").withWriterBuild(new WriterBuild("4ee07400a592", at));
        String rendered = LockfileWriter.render(lock);

        assertThat(rendered)
                .contains("generated-by = \"jk 0.13.7\"\ngenerated-by-build = \"4ee07400a592\"\n"
                        + "generated-by-build-time = \"2026-09-17T15:57:16Z\"\n");
        assertThat(LockfileReader.parse(rendered).writerBuild()).isEqualTo(new WriterBuild("4ee07400a592", at));
        assertThat(LockfileReader.parse(LockfileWriter.render(Lockfile.empty("0.13.7")))
                        .writerBuild())
                .isNull();
        assertThat(LockfileReader.parse(rendered.replace("2026-09-17T15:57:16Z", "yesterday"))
                        .writerBuild())
                .as("a time that does not parse keeps the id and drops the order")
                .isEqualTo(new WriterBuild("4ee07400a592", null));
    }
}
