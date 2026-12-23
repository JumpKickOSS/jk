// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.Project;
import cc.jumpkick.model.VersionSelector;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class LanguagesTest {

    @Test
    void infers_scala_from_simple_hello_scala(@TempDir Path tmp) throws Exception {
        Files.createDirectories(tmp.resolve("src"));
        Files.writeString(tmp.resolve("src/Hello.scala"), "object Hello");
        Project project = Project.builder("com.example", "hello", "1.0.0").build();
        Languages langs = Languages.resolve(project, tmp);
        assertThat(langs.scala()).isTrue();
        assertThat(langs.java()).isFalse();
        assertThat(langs.kotlin()).isFalse();
        assertThat(langs.groovy()).isFalse();
    }

    @Test
    void infers_scala_from_traditional_src_main_scala(@TempDir Path tmp) throws Exception {
        Files.createDirectories(tmp.resolve("src/main/scala"));
        Files.writeString(tmp.resolve("src/main/scala/Hello.scala"), "object Hello");
        Project project = Project.builder("com.example", "hello", "1.0.0").build();
        assertThat(Languages.resolve(project, tmp).scala()).isTrue();
    }

    @Test
    void explicit_java_without_scala_sources_does_not_enable_scala(@TempDir Path tmp) throws Exception {
        Files.createDirectories(tmp.resolve("src"));
        Files.writeString(tmp.resolve("src/Main.java"), "class Main {}");
        Project project =
                Project.builder("com.example", "hello", "1.0.0").java(25).build();
        Languages langs = Languages.resolve(project, tmp);
        assertThat(langs.java()).isTrue();
        assertThat(langs.scala()).isFalse();
    }

    @Test
    void explicit_scala_pin_enables_scala_without_sources(@TempDir Path tmp) {
        Project project = Project.builder("com.example", "hello", "1.0.0")
                .scala(VersionSelector.parse("3"))
                .build();
        assertThat(Languages.resolve(project, tmp).scala()).isTrue();
        assertThat(project.languageName()).isEqualTo("scala");
    }

    @Test
    void a_checkout_under_a_resources_shaped_path_still_infers_its_languages(@TempDir Path tmp) throws Exception {
        // The module lives at .../src/work/resources/app — a shape the traditional rule must not
        // read from above the walk root.
        Path module = tmp.resolve("src/work/resources/app");
        Files.createDirectories(module.resolve("src/main/kotlin"));
        Files.writeString(module.resolve("src/main/kotlin/App.kt"), "fun main() {}");
        Project project = Project.builder("com.example", "hello", "1.0.0").build();
        assertThat(Languages.resolve(project, module).kotlin()).isTrue();
        assertThat(Languages.anySourceUnder(module.resolve("src"), ".kt")).isTrue();
    }

    /** A template under a resource tree is a file, not a source; a package named resources is one. */
    @Test
    void files_under_a_resource_tree_are_no_sources_and_a_package_named_resources_is(@TempDir Path tmp)
            throws Exception {
        Files.createDirectories(tmp.resolve("src/main/resources/templates"));
        Files.writeString(tmp.resolve("src/main/resources/templates/Hello.kt"), "fun unused() {}");
        Files.writeString(tmp.resolve("src/main/resources/templates/Util.groovy"), "class Util {}");
        Files.writeString(Files.createDirectories(tmp.resolve("resources")).resolve("Snippet.kt"), "fun unused() {}");
        Project project = Project.builder("com.example", "hello", "1.0.0").build();

        assertThat(Languages.anySourceUnder(tmp, ".kt")).isFalse();
        assertThat(Languages.anySourceUnder(tmp.resolve("src"), ".kt")).isFalse();
        assertThat(Languages.resolve(project, tmp).kotlin()).isFalse();
        assertThat(Languages.resolve(project, tmp).groovy()).isFalse();
        assertThat(Languages.anySourceUnder(tmp.resolve("src/main/resources"), ".kt"))
                .as("a walk rooted inside the resource tree sees files, not sources")
                .isTrue();

        Path kotlin = Files.createDirectories(tmp.resolve("src/main/kotlin/com/resources"));
        Files.writeString(kotlin.resolve("Lib.kt"), "package com.resources; class Lib");
        assertThat(Languages.anySourceUnder(tmp.resolve("src"), ".kt")).isTrue();
        assertThat(Languages.resolve(project, tmp).kotlin()).isTrue();
    }
}
