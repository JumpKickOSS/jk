// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

/**
 * Registry of jk's child-JVM plugin jars. Locates each by Maven coordinate
 * ({@code cc.jumpkick:<artifactId>:<version>}), in order: {@code -D} jar property, then the
 * first-party stores ({@code repos/jk-local}, the official repository's, Central's), then a
 * one-shot fetch from the official JumpKick Maven repository into that repository's store. A jar
 * from the official repository's or Central's store, or from the fetch, runs only once it hashes
 * to what the signed release of its version lists.
 */
public enum PluginJar {
    TEST_RUNNER("jk-test-runner", "jk.test.runner.jar"),
    KOTLIN_COMPILER("jk-kotlin-compiler", "jk.kotlin.plugin.jar"),
    GROOVY_COMPILER("jk-groovy-compiler", "jk.groovy.plugin.jar"),
    JAVA_COMPILER("jk-java-compiler", "jk.java.plugin.jar"),
    AUDITOR("jk-auditor", "jk.auditor.plugin.jar"),
    PUBLISHER("jk-publisher", "jk.publisher.plugin.jar"),
    IMAGE_BUILDER("jk-image-builder", "jk.image-builder.plugin.jar"),
    FORMATTER("jk-formatter", "jk.formatter.plugin.jar"),
    SPRING_BOOT("jk-spring-boot", "jk.spring-boot.plugin.jar"),
    GRAILS("jk-grails", "jk.grails.plugin.jar"),
    QUARKUS("jk-quarkus", "jk.quarkus.plugin.jar"),
    MICRONAUT("jk-micronaut", "jk.micronaut.plugin.jar"),
    ANDROID("jk-android", "jk.android.plugin.jar"),
    PROTOBUF("jk-protobuf", "jk.protobuf.plugin.jar"),
    GENERATOR("jk-generator", "jk.generator.plugin.jar"),
    OPENAPI("jk-openapi", "jk.openapi.plugin.jar"),
    LOCALIZER("jk-localizer", "jk.localizer.plugin.jar"),
    ANTLR("jk-antlr", "jk.antlr.plugin.jar"),
    TAGLIB("jk-taglib", "jk.taglib.plugin.jar"),
    JENKINS_TEST("jk-jenkins-test", "jk.jenkins-test.plugin.jar"),
    AVRO("jk-avro", "jk.avro.plugin.jar"),
    SCHEMA_REGISTRY("jk-schema-registry", "jk.schema-registry.plugin.jar"),
    JSON_SCHEMA("jk-json-schema", "jk.json-schema.plugin.jar"),
    ASYNCAPI("jk-asyncapi", "jk.asyncapi.plugin.jar"),
    JAXB("jk-jaxb", "jk.jaxb.plugin.jar"),
    JOOQ("jk-jooq", "jk.jooq.plugin.jar"),
    LINT("jk-lint", "jk.lint.plugin.jar"),
    MINIFIED("jk-minified", "jk.minified.plugin.jar"),
    HIBERNATE("jk-hibernate", "jk.hibernate.plugin.jar"),
    INTELLIJ("jk-intellij", "jk.intellij.plugin.jar"),
    JAVAFX("jk-javafx", "jk.javafx.plugin.jar"),
    HELIDON("jk-helidon", "jk.helidon.plugin.jar"),
    GRAPH("jk-graph", "jk.graph.plugin.jar");

    private final String artifactId;
    private final String jarProperty;

    PluginJar(String artifactId, String jarProperty) {
        this.artifactId = artifactId;
        this.jarProperty = jarProperty;
    }

    /** The group every first-party worker publishes under. */
    public static final String GROUP = "cc.jumpkick";

    /** Maven artifactId the plugin publishes under (group is always {@link #GROUP}). */
    public String artifactId() {
        return artifactId;
    }

    /** System property that overrides jar location (tests / dev). */
    public String jarProperty() {
        return jarProperty;
    }
}
