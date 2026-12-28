// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.runtime.base.GenerateOps;
import cc.jumpkick.wire.protocol.GeneratedFiles;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Every key {@code jk.toml} takes reaches both exports: the files they write differ for it, or a
 * warning names it. The keys are the parser's own lists, so a new one fails here until {@link
 * #WRITTEN} has an example of it and the exporters write it or warn.
 */
class ExportedKeysTest {

    @TempDir
    Path dir;

    /** A project every example below adds one key to; the lines a {@code #} names are where they go. */
    private static final String PROJECT = """
            name = "app"
            version = "1.0.0"
            #top

            [java]
            group = "com.acme"
            version = 11
            #java
            """;

    /** What says which project this is, and what the exports are made of. */
    private static final Set<String> IDENTITY = Set.of("name", "version", "workspace", "java.group", "java.version");

    private static final String APP = "[java.application]\nmain = \"a.Main\"\n";
    private static final String NATIVE = APP + "native = true\n[java.native]\n";
    private static final String DEPENDENCY = "[java.dependencies]\n";
    private static final String REPOSITORY = "[java.repositories.corp]\nurl = \"https://repo.example.com/m2\"\n";

    /**
     * An example of each key by its path from the root: a line of the top or of {@code [java]}, or
     * tables of its own. One whose whole table is left out is judged by the table.
     */
    private static final Map<String, String> WRITTEN = new LinkedHashMap<>();

    private static void key(String key, String example) {
        WRITTEN.put(key, example);
    }

    static {
        key("description", "description = \"An app\"");
        key("pack", "pack = \"node\"");
        key("uses", "[uses]\nweb = \"bundle\"");
        key("env", "[env]\nvars = [{ A = \"b\" }]");
        key("env.require", "[env]\nrequire = [\"A\"]");
        key("env.vars", "[env]\nvars = [{ A = \"b\" }]");
        key("env.inherit", "[env]\ninherit = false");
        key("env.scope", "[env]\nscope = [\"A_*\"]");
        key("config", "[config]");
        key("profiles", "[profiles.ci]\nenv = { A = \"b\" }");
        key("format", "[format]\nenforce = true");
        key("guards", "[guards]\non-build = true");
        key("release", "[release]\ntag = \"v{version}\"");
        key("publish", "[publish]\nsign = false");
        key("image", "[image]\nregistry = \"example.com\"");
        key("graph", "[graph]\nanchor-tail = \"off\"");
        key("run", "[run]\nlog = \"run.log\"");
        key("dev", "[dev]\nready = \"/health\"");
        key("audit", "[[audit.ignore]]\nid = \"CVE-1\"\nreason = \"unused\"");

        key("test", "[test]\nenv = [{ A = \"b\" }]");
        key("test.workers", "[test]\nworkers = 2");
        key("test.serial-tags", "[test]\nserial-tags = [\"slow\"]");
        key("test.network", "[test]\nnetwork = \"allowed\"");
        key("test.coverage", "[test]\ncoverage = true");
        key("test.failures", "[test]\nfailures = \"report\"");
        key("test.fast-method-budget", "[test]\nfast-method-budget = \"1s\"");
        key("test.cache", "[test]\ncache = \"module\"");
        key("test.idle-timeout", "[test]\nidle-timeout = \"30s\"");
        key("test.tools", "[test]\ntools = [\"git\"]");
        key("test.locale", "[test]\nlocale = \"de-DE\"");
        key("test.timezone", "[test]\ntimezone = \"Europe/Berlin\"");
        key("test.suites", "[test.suites.slow]\ntags = [\"slow\"]");
        key("test.env", "[test]\nenv = [{ A = \"b\" }]");
        key("test.guard-suites", "[test]\nguard-suites = [\"slow\"]");
        key("test.quarantine", "[test]\nquarantine = false");

        key("java.jdk", "jdk = { vendor = \"temurin\", version = \"25\" }");
        key("java.layout", "layout = \"simple\"");
        key("java.sources", "sources = \"publish\"");
        key("java.javadoc", "javadoc = \"disabled\"");
        key("java.kotlin", "kotlin = \"2.4.20\"");
        key("java.groovy", "groovy = \"5.0.0\"");
        key("java.scala", "scala = \"3.3.0\"");
        key("java.multi-release", "[java.multi-release]\n26 = \"src/main/java26\"");
        key("java.node", "[java.node]\nversion = \"24\"");
        key("java.manifest", "[java.manifest]\nBuilt-For = \"acme\"");
        key("java.plugins", "[java.plugins]\nx = { path = \"x.jar\", sha256 = \"" + "ab".repeat(32) + "\" }");
        key("java.variants", "[java.variants.flavor.free]\n");
        key("java.features", "[java.features]\ndefault = []\nextra = { deps = [] }");
        key(
                "java.kotlin-plugins",
                "[[java.kotlin-plugins]]\ncoordinate = \"com.example:p:1.0\"\nid = \"com.example.p\"");
        key("java.install", "[java.install]\ndestination = \"jk\"");
        key("java.resolve", "[java.resolve]\nunmapped = \"strict\"");
        key("java.deny", "[java.deny]\nyanked = \"allow\"");
        key("java.cache", "[java.cache]\nmax = 1");
        key("java.m2", "[java.m2]\nintegration = false");
        key("java.forge", "[java.forge]\nurl = \"https://example.com\"");
        key("java.jvm", "[java.jvm]\ngc = \"zgc\"");
        key("java.dokka", "[java.dokka]\nformat = \"html\"");
        key("java.includes", "[java.includes]\nplatform = \"../platform\"");
        key("java.build-info", "[java.build-info]");
        key("java.resources", "[java.resources]\ndirs = [\"templates\"]");
        key("java.jar", "[java.jar]\nexclude = [\"**/*.txt\"]");
        key("java.jlink", "[java.jlink]\nstrip-debug = true");
        key("java.image", APP + "[java.image]\nmain = \"a.Main\"");
        key("java.nullness", "[java.nullness]\ninclude = [\"a\"]");
        key("java.publish", "[java.publish]\nurl = \"https://example.com\"");
        key("java.format", "[java.format]\noptimize-imports = true");
        key("java.war", "[java.war]");
        key("java.war.name", "[java.war]\nname = \"x\"");
        key("java.war.webapp", "[java.war]\nwebapp = \"web\"");

        key("java.javac", "[java.javac]\nargs = [\"-parameters\"]");
        key("java.javac.args", "[java.javac]\nargs = [\"-parameters\"]");
        key("java.javac.plugins", "[java.javac.plugins.ErrorProne]\noptions = []");
        key("java.javac.test", "[java.javac.test]\nargs = [\"-parameters\"]");
        key("java.javac.source-target", "[java.javac]\nsource-target = true");

        key("java.kotlinc", "[java.kotlinc]\nargs = [\"-progressive\"]");
        key("java.kotlinc.args", "[java.kotlinc]\nargs = [\"-progressive\"]");
        key("java.kotlinc.test", "[java.kotlinc.test]\nargs = [\"-progressive\"]");

        key("java.application", APP);
        key("java.application.main", APP);
        key("java.application.assembly", APP + "assembly = true");
        key("java.application.minified", APP + "minified = true");
        key("java.application.native", APP + "native = true");
        key("java.application.config", APP + "config = \"conf\"");
        key("java.application.relocate", APP + "assembly = true\nrelocate = { \"com.x\" = \"a.x\" }");
        key("java.application.jvm-args", APP + "jvm-args = [\"-Xmx64m\"]");
        key("java.application.lib-dir", APP + "lib-dir = true");
        key("java.application.lib-versions", APP + "lib-dir = true\nlib-versions = false");
        key("java.application.lib-exclude", APP + "lib-dir = true\nlib-exclude = [\"x\"]");

        key("java.native", NATIVE);
        key("java.native.enabled", "[java.native]\nenabled = true");
        key("java.native.main", NATIVE + "main = \"a.Other\"");
        key("java.native.name", NATIVE + "name = \"x\"");
        key("java.native.args", NATIVE + "args = [\"-O3\"]");
        key("java.native.graal", NATIVE + "graal = { version = \"25\" }");
        key("java.native.metadata-repository", NATIVE + "metadata-repository = \"1.0.0\"");

        key("java.build", "[java.build]\nextra-src = [\"more\"]");
        key("java.build.order-after", "[java.build]\norder-after = [\"x\"]");
        key("java.build.test-plugin-jars", "[java.build]\ntest-plugin-jars = [\"x\"]");
        key("java.build.lint", "[java.build]\nlint = false");
        key("java.build.debug", "[java.build]\ndebug = \"none\"");
        key("java.build.ksp-options", "[java.build]\nksp-options = [\"a=b\"]");
        key("java.build.ksp-version", "[java.build]\nksp-version = \"2.3.0\"");
        key("java.build.extra-src", "[java.build]\nextra-src = [\"more\"]");
        key("java.build.generated-src", "[java.build]\ngenerated-src = [\"gen\"]");
        key("java.build.include-src", "[java.build]\ninclude-src = [\"a/**\"]");
        key("java.build.exclude-src", "[java.build]\nexclude-src = [\"a/**\"]");
        key("java.build.module-services", "[java.build]\nmodule-services = true");
        key("java.build.cache-heavy-outputs", "[java.build]\ncache-heavy-outputs = false");
        key("java.build.logic", "[java.build]\nlogic = \"scripts\"");

        key("java.test", "[java.test]\njvm-args = [\"-Xmx64m\"]");
        key("java.test.jvm-args", "[java.test]\njvm-args = [\"-Xmx64m\"]");
        key("java.test.system-properties", "[java.test]\nsystem-properties = { a = \"b\" }");
        key("java.test.classes-per-jvm", "[java.test]\nclasses-per-jvm = 1");
        key("java.test.rerun-apart", "[java.test]\nrerun-apart = false");
        key("java.test.assertions", "[java.test]\nassertions = false");
        key("java.test.exclude-dependencies", "[java.test]\nexclude-dependencies = [\"a:b\"]");
        key("java.test.fixtures", "[java.test]\nfixtures = \"src/testFixtures/java\"");
        key("java.test.extra-src", "[java.test]\nextra-src = [\"more\"]");
        key("java.test.include-src", "[java.test]\ninclude-src = [\"a/**\"]");
        key("java.test.exclude-src", "[java.test]\nexclude-src = [\"a/**\"]");
        key("java.test.exclude-classes", "[java.test]\nexclude-classes = [\"*Slow\"]");
        key("java.test.include-classes", "[java.test]\ninclude-classes = [\"*Test\"]");
        key("java.test.nested-classes", "[java.test]\nnested-classes = true");
        key("java.test.on-jar", "[java.test]\non-jar = true");
        key("java.test.jdk", "[java.test]\njdk = \"26\"");
        key("java.test.failure-snapshot", "[java.test]\nfailure-snapshot = true");
        key(
                "java.test.suites",
                "[test.suites.slow]\ntags = [\"slow\"]\n[java.test.suites.slow]\njvm-args = [\"-Xmx64m\"]");

        for (String table : List.of(
                "export-dependencies",
                "dependencies",
                "provided-dependencies",
                "runtime-dependencies",
                "test-dependencies",
                "processor-dependencies",
                "test-processor-dependencies",
                "platform-dependencies",
                "managed-dependencies",
                "dev-dependencies",
                "test-dev-dependencies")) {
            key("java." + table, "[java." + table + "]\nx = \"com.example:x:1.0\"");
        }
        String entry = "java.dependencies.x.";
        String named = DEPENDENCY + "x = { group = \"com.example\", name = \"y\", version = \"1.0\" }";
        key(entry + "group", named);
        key(entry + "name", named);
        key(entry + "version", named);
        key(entry + "git", DEPENDENCY + "x = { git = \"https://example.com/x.git\", tag = \"v1\" }");
        key(entry + "path", DEPENDENCY + "x = { path = \"../x\" }");
        key(
                entry + "sha256",
                DEPENDENCY + "x = { group = \"com.example\", name = \"x\", version = \"1.0\", sha256 = \""
                        + "ab".repeat(32) + "\" }");
        key(entry + "workspace", DEPENDENCY + "x = { workspace = true }");
        key(entry + "optional", coordinate("optional = true"));
        key(entry + "kind", coordinate("kind = \"tests\"").replace("[java.", "[java.test-"));
        key(entry + "classifier", coordinate("classifier = \"jdk8\""));
        key(entry + "exclude", coordinate("exclude = [\"a:b\"]"));
        key(entry + "features", coordinate("features = [\"a\"]"));
        key(entry + "default-features", coordinate("default-features = false"));

        String repository = "java.repositories.corp.";
        key("java.repositories", REPOSITORY);
        key(repository + "url", REPOSITORY);
        key(repository + "publish-url", REPOSITORY + "publish-url = \"https://example.com/up\"");
        key(repository + "token", REPOSITORY + "token = \"env:T\"");
        String login = REPOSITORY + "username = \"env:U\"\npassword = \"env:P\"";
        key(repository + "username", login);
        key(repository + "password", login);
        String bucket = "[java.repositories.corp]\nurl = \"s3://bucket/m2\"\nregion = \"us-east-1\"\n";
        key(repository + "region", bucket);
        key(repository + "endpoint", bucket + "endpoint = \"https://s3.example.com\"");
        String keys = bucket + "access-key = \"env:A\"\nsecret-key = \"env:S\"";
        key(repository + "access-key", keys);
        key(repository + "secret-key", keys);
        key(repository + "session-token", keys + "\nsession-token = \"env:T\"");
        key(repository + "groups", REPOSITORY + "groups = [\"com.example\"]");
        key(
                repository + "allow-insecure",
                "[java.repositories.corp]\nurl = \"http://repo.example.com/m2\"\nallow-insecure = true");
        key(repository + "releases", REPOSITORY + "releases = false");
        key(repository + "snapshots", REPOSITORY + "snapshots = false");
        key(repository + "blocked", REPOSITORY + "blocked = true");
    }

    private static String coordinate(String key) {
        return DEPENDENCY + "x = { group = \"com.example\", name = \"x\", version = \"1.0\", " + key + " }";
    }

    /** Keys no other tool has a use for, or a case for: what the export writes holds without them. */
    private static final Map<String, String> NOTHING_TO_SAY = Map.of(
            "env.optional", "both tools hand their tests the caller's whole environment",
            "java.plugin-dependencies", "jk lock's own; jk refuses it in a manifest",
            "java.dependencies.x.tag", "part of a git source, which is named",
            "java.dependencies.x.branch", "part of a git source, which is named",
            "java.dependencies.x.rev", "part of a git source, which is named",
            "java.dependencies.x.verify-signed", "jk refuses it",
            "java.dependencies.x.fixtures", "a workspace member's alone: GenerateOpsTest",
            "java.repositories.corp.allow-unverified", "neither tool refuses an artifact without a checksum",
            "java.repositories.corp.optional", "both tools go on past a repository without the artifact",
            "java.repositories.corp.blocked", "never asked, so it is left out");

    @Test
    void every_key_is_written_or_named_in_a_warning() throws IOException {
        List<String> wrong = new ArrayList<>();
        List<GeneratedFiles> plain = new ArrayList<>();
        for (String kind : KINDS) plain.add(export(PROJECT, kind));
        for (String key : keys()) {
            if (IDENTITY.contains(key) || NOTHING_TO_SAY.containsKey(key)) continue;
            String example = WRITTEN.get(key);
            if (example == null) {
                wrong.add(key + ": no example; write or warn of it in both exports, then add one");
                continue;
            }
            int dot = key.lastIndexOf('.');
            String name = key.substring(dot + 1);
            String table = "[" + key.substring(0, Math.max(dot, 0)) + "] dropped"; // the table whole
            for (String kind : KINDS) {
                GeneratedFiles without = plain.get(KINDS.indexOf(kind));
                GeneratedFiles out = export(with(key, example), kind);
                if (out.error() != null) {
                    wrong.add(key + ": " + kind + ": " + out.error());
                    continue;
                }
                List<String> said = new ArrayList<>(out.notes());
                said.removeAll(without.notes());
                boolean written = !out.contents().equals(without.contents());
                if (!written && said.stream().noneMatch(n -> n.contains(name) || n.contains(table))) {
                    wrong.add(key + ": " + kind + " neither writes it nor names it: " + said);
                }
            }
        }
        assertThat(wrong).isEmpty();
    }

    private static final List<String> KINDS = List.of("export-maven", "export-gradle");

    /** Every key's path, from the lists the parser judges a manifest by; {@code x} and {@code corp} name an entry. */
    private static Set<String> keys() {
        Set<String> out = new LinkedHashSet<>(JavaTable.CORE);
        out.remove(WorkspaceGroup.TABLE); // a folder of workspaces is no project
        add(out, "env", ManifestEnv.ENV_KEYS);
        add(out, "test", ManifestBuildTable.TEST_KEYS);
        add(out, "java", JavaTable.modelKeys());
        add(out, "java.build", ManifestBuildTable.BUILD_KEYS);
        add(out, "java.test", ManifestBuildTable.JAVA_TEST_KEYS);
        add(out, "java.application", ManifestTables.APPLICATION_KEYS);
        add(out, "java.native", ManifestBuild.NATIVE_KEYS);
        add(out, "java.javac", ManifestBuild.JAVAC_KEYS);
        add(out, "java.kotlinc", ManifestKotlinc.KEYS);
        add(out, "java.war", ManifestTables.WAR_KEYS);
        add(out, "java.dependencies.x", DependencyEntryKeys.DEPENDENCY);
        add(out, "java.repositories.corp", RepositoryToml.REPOSITORY_KEYS);
        return out;
    }

    private static void add(Set<String> out, String table, Collection<String> keys) {
        for (String key : keys) out.add(table + "." + key);
    }

    private static String with(String key, String example) {
        if (example.startsWith("[")) return PROJECT + example + "\n";
        return PROJECT.replace(key.startsWith("java.") ? "#java" : "#top", example);
    }

    private GeneratedFiles export(String toml, String kind) throws IOException {
        Files.createDirectories(dir.resolve("scripts"));
        Files.writeString(dir.resolve("scripts/build.gradle.kts"), "");
        for (String source : List.of("java/A.java", "kotlin/B.kt", "groovy/C.groovy", "scala/D.scala")) {
            Path file = dir.resolve("src/main").resolve(source);
            Files.createDirectories(file.getParent());
            Files.writeString(file, "");
        }
        Files.writeString(dir.resolve("jk.toml"), toml);
        JkBuildParser.dropMemos();
        return GenerateOps.generate(dir, kind, Map.of(), d -> null);
    }
}
