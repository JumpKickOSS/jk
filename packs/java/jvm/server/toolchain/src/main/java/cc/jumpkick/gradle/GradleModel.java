// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.RelocationRules;
import cc.jumpkick.jsonl.Jsonl;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.version.LanguageCompiler;
import cc.jumpkick.version.Versions;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The project model Gradle writes for {@code jk import} (the init script {@code
 * jk-import-model.init.gradle}): the build, each of its projects, and per project the plugins it
 * applies, the dependencies each configuration declares, its toolchain, source roots, the BOMs its
 * {@code dependencyManagement} block imports and the tasks its scripts register. Read from the
 * JSON the fork leaves behind.
 */
record GradleModel(
        String gradleVersion,
        String rootName,
        List<Repository> settingsRepositories,
        List<IncludedBuild> includedBuilds,
        List<Project> projects,
        /** What of the settings the init script could not read. */
        List<Unread> unread) {

    /** Something of the build the init script could not read, and the failure in one line. */
    record Unread(String what, String why) {}

    /** The {@code war} task: its file's name and the directory of its web application, null where it names none. */
    record War(@Nullable String name, @Nullable String webapp) {}

    /** A build the settings include ({@code includeBuild}); {@code dir} is root-relative. None of its projects is here. */
    record IncludedBuild(String name, String dir) {}

    /**
     * A Maven repository a project or the settings declare: {@code groups} are the groups its
     * {@code content { }} filter includes ({@code g.*} for a group with its subgroups), {@code
     * unmappedContent} the filters that name less than a whole group.
     */
    record Repository(
            String url,
            String name,
            List<String> groups,
            List<String> unmappedContent,
            @Nullable Credential credential,
            /** False under {@code mavenContent { snapshotsOnly() }}. */
            boolean releases,
            /** False under {@code mavenContent { releasesOnly() }}. */
            boolean snapshots) {}

    /**
     * A repository's credential as the names of the environment variables holding it, never its
     * value. {@code kind} is {@code header} (one secret), {@code password} (a username and a
     * secret) or the Gradle type of another; {@code username} is a literal username no variable
     * holds. A null name is a value no variable of the build's environment holds.
     */
    record Credential(
            String kind,
            @Nullable String secretEnv,
            @Nullable String usernameEnv,
            @Nullable String username) {}

    /** One Gradle project; {@code dir} is root-relative with {@code /} separators, empty for the root. */
    record Project(
            String path,
            String name,
            String dir,
            String group,
            String version,
            @Nullable String description,
            List<String> plugins,
            List<String> pluginClasses,
            Map<String, String> pluginVersions,
            @Nullable Java java,
            @Nullable String kotlinVersion,
            /** The {@code compileKotlin} task's {@code jvmTarget} as a major; {@code 0} when unset. */
            int kotlinJvmTarget,
            @Nullable String mainClass,
            /** {@code applicationDefaultJvmArgs}. */
            List<String> jvmArgs,
            boolean bootBuildInfo,
            Map<String, String> manifest,
            List<Repository> repositories,
            List<SourceSet> sourceSets,
            List<Configuration> configurations,
            Map<String, String> managedVersions,
            /** {@code group:artifact} → what {@code dependencyManagement { }} leaves out below it, whatever brings it. */
            Map<String, List<String>> managedExclusions,
            @Nullable String springBootBom,
            List<String> importedBoms,
            List<Task> tasks,
            /** The {@code shadowJar} task's relocators, in order; empty without the Shadow plugin. */
            List<RelocationRules.Relocation> relocations,
            /** The xjc plugin's configuration; null when the project does not apply it. */
            @Nullable Xjc xjc,
            /** The Avro plugin's configuration; null when the project does not apply it. */
            @Nullable Avro avro,
            /** {@code group:artifact} → the highest version the project's classpaths resolve it to. */
            Map<String, String> resolved,
            /** {@code group:artifact} → the version the program runs with, where another class path has another. */
            Map<String, String> running,
            /** What its tests have under a library of the program's, which excludes it there: {@code group:artifact} → version. */
            Map<String, String> testsReach,
            /** The versions of kotlin-stdlib its libraries ask for, whichever it resolves to. */
            List<String> kotlinStdlibAsked,
            /** {@code group:artifact} → the versions its own platforms, and those they import, give it. */
            Map<String, Set<String>> supplied,
            /** {@code group:artifact} → the version a rule or a force of the build gives it. */
            Map<String, String> ruledVersions,
            /** {@code group:artifact} → the version {@code dependencyManagement { }} gives it by name. */
            Map<String, String> overriddenVersions,
            /** {@code group:artifact}, or {@code project :x} → what Gradle puts in its place. */
            Map<String, Substitute> substituted,
            /** The libraries a published one asks for in another version than it gets. */
            List<Held> heldBack,
            /** What it runs with and ships: {@code group:artifact} of a module, the path of a project. */
            Set<String> shipped,
            /**
             * What the war plugin leaves out of the war though more than what declares it asks for it, {@code compileOnly} included:
             * {@code group:artifact:version}, with {@code :managed} after it where the project manages that.
             */
            List<String> leftOut,
            /** What {@code compileJava} hands javac, argument providers included; null without the task. */
            @Nullable List<String> mainCompilerArgs,
            /** What {@code compileTestJava} hands javac; null without the task. */
            @Nullable List<String> testCompilerArgs,
            /** The {@code test} task's own JVM settings; null without the task. */
            @Nullable TestTask test,
            /** {@code base.archivesName}; null without the base plugin. */
            @Nullable String archivesName,
            List<Publication> publications,
            /** Per Gradle plugin id, the properties its import rule asked the init script to read. */
            Map<String, Map<String, Object>> ruled,
            /** Per source or schema directory under the build directory, the tasks that write it. */
            Map<String, List<Producer>> producers,
            /** The Confluent schema-registry plugin's configuration; null when the project does not apply it. */
            @Nullable SchemaRegistry schemaRegistry,
            /** The AsyncAPI spec files sngular's scs-multiapi plugin generates from; empty without it. */
            List<AsyncApiSpec> asyncApiSpecs,
            /** The {@code jar} task's exclude patterns (entry paths, Ant style); empty without any. */
            List<String> jarExcludes,
            /** The project-relative directory Gradle builds into, {@code build} unless the build moves it. */
            String buildDir,
            /** The {@code group:artifact} of each library an included build's project stands in for. */
            List<String> fromIncluded,
            /** The {@code Test} tasks beside {@code test}. */
            List<OtherTests> otherTests,
            /** What fills the resources and the jar beside the source sets' own files. */
            List<Contents> contents,
            /** Per source set, the arguments its Kotlin compile is given, in kotlinc's spelling. */
            Map<String, List<String>> kotlinArgs,
            /** Per Kotlin compiler plugin id, the options the build gives it, {@code key=value}. */
            Map<String, List<String>> kotlinPlugins,
            /** The {@code war} task's file name and web application; null without the task. */
            @Nullable War war,
            /** What of the project the init script could not read. */
            List<Unread> unread,
            /** What it read and this model has no field for, in the report's words. */
            List<String> notCarried) {

        boolean isRoot() {
            return dir.isEmpty();
        }

        /** The tasks known to write {@code dir}, as {@code task y (plugin)}; null when none is. */
        @Nullable
        String writersOf(String dir) {
            List<Producer> writers = producers.getOrDefault(dir, List.of());
            return writers.isEmpty()
                    ? null
                    : String.join(", ", writers.stream().map(Producer::describe).toList());
        }

        /** {@code dir}, followed by the tasks known to write it in parentheses. */
        String withWriters(String dir) {
            String writers = writersOf(dir);
            return writers == null ? dir : dir + " (" + writers + ")";
        }

        boolean applies(String pluginId) {
            return plugins.contains(pluginId);
        }

        /** A project that compiles something: any JVM language plugin, or a declared dependency. */
        boolean hasJvmSources() {
            for (String jvm : JVM_PLUGINS) {
                if (plugins.contains(jvm)) return true;
            }
            return false;
        }
    }

    /** The plugin of a project that is only versions. */
    static final String JAVA_PLATFORM = "java-platform";

    /** The plugins whose application makes a project a compiled module. */
    static final List<String> JVM_PLUGINS = List.of(
            "java",
            "java-library",
            "application",
            "war",
            "groovy",
            "scala",
            "org.jetbrains.kotlin.jvm",
            "org.jetbrains.kotlin.multiplatform");

    /**
     * The java extension: toolchain language version, source and target compatibility. {@code vendor}
     * is the toolchain's {@code JvmVendorSpec} when the build names one, else null; {@code runs} is
     * the JDK Gradle runs on, which compiles where there is no toolchain.
     */
    record Java(int toolchain, @Nullable String vendor, int source, int target, int runs) {}

    /**
     * A source set's Java compile task: its {@code options.release} ({@code 0} for none), its own
     * source and target compatibility, and what it hands javac. {@code processors} are the
     * dependencies that give its annotation processors, kapt's and KSP's among them; null where Gradle
     * does not say (before 5.0 it searched the class path too). {@code registers} names what of the
     * class path of a compile without any is a processor all the same.
     */
    record Compile(
            String task,
            int release,
            int source,
            int target,
            List<String> args,
            @Nullable List<Dependency> processors,
            List<String> registers) {}

    /**
     * The {@code com.github.bjornvester.xjc} extension: the schema directory, the one package the
     * generated classes go to (null for the namespace-derived ones), binding files and xjc options.
     * Paths are project-relative.
     */
    record Xjc(
            @Nullable String xsdDir,
            @Nullable String defaultPackage,
            List<String> bindingFiles,
            List<String> options) {}

    /**
     * The {@code com.github.davidmc24.gradle.plugin.avro} extension and its {@code generateAvroJava}
     * task: the directories it reads schemas from and the project's build directory, both
     * project-relative. Its generator options are the plugin's import rule's to read.
     */
    record Avro(List<String> sources, @Nullable String buildDir) {}

    /**
     * A task whose outputs hold a generated directory: its name, declared type and the id of the
     * plugin whose jar holds the type, null when no applied plugin's does.
     */
    record Producer(String task, String type, @Nullable String plugin) {

        /** {@code task sharedSchemasLoader (kafka-helper)}: the plugin id's last segment. */
        String describe() {
            return "task " + task + (plugin == null ? "" : " (" + plugin.substring(plugin.lastIndexOf('.') + 1) + ")");
        }
    }

    /**
     * The {@code com.github.imflog.kafka-schema-registry-gradle-plugin} extension: the registry URL,
     * whether it sends basic auth and the variables holding the key and secret (null where none is
     * known), the subjects its {@code download} block names, and whether its register or
     * compatibility blocks name any.
     */
    record SchemaRegistry(
            @Nullable String url,
            boolean auth,
            @Nullable String usernameEnv,
            @Nullable String passwordEnv,
            List<Download> subjects,
            boolean registers) {}

    /**
     * One {@code download} subject: its name or, when {@code regex}, a pattern; its version, null for
     * the latest; the project-relative directory the plugin writes it to.
     */
    record Download(String subject, @Nullable Integer version, boolean regex, String output) {}

    /**
     * One AsyncAPI spec a code generator reads: its project-relative path (null when it comes from a
     * published artifact, named by {@code artifact}), the model packages its settings name, and
     * whether it also generates consumer or producer code.
     */
    record AsyncApiSpec(
            @Nullable String path,
            List<String> modelPackages,
            boolean generatesCode,
            @Nullable String artifact) {}

    /**
     * A source set: its source roots, its classes directories, the output directories its build
     * registers ({@code output.dir(...)}) with the tasks that write them, and its Java sources'
     * {@code include} and {@code exclude} patterns ({@code sourceSets { main { java { exclude … } } }}),
     * over a file's path under its root.
     */
    record SourceSet(
            String name,
            List<String> java,
            List<String> resources,
            List<String> kotlin,
            List<String> groovy,
            List<String> scala,
            List<String> classes,
            List<OutputDir> outputs,
            List<String> includes,
            List<String> excludes,
            /** The directories tasks of the build generate sources into for its compile, beside its roots. */
            List<String> generated,
            /** Null where Gradle has no Java compile for it, or could not say. */
            @Nullable Compile compile,
            /** Its Kotlin compile's {@code jvmTarget} as a major; {@code 0} without one. */
            int kotlinJvmTarget) {

        /** The roots a language that compiles with Java's reads: {@code groovy} or {@code scala}. */
        List<String> rootsOf(LanguageCompiler compiler) {
            return switch (compiler) {
                case GROOVY -> groovy;
                case SCALA -> scala;
                case KOTLIN -> kotlin;
            };
        }
    }

    /** A source set's registered output directory: the Copy tasks writing into it, and any other task. */
    record OutputDir(String dir, List<Copy> copies, List<Task> tasks) {}

    /**
     * A Copy task's spec, project-relative: its {@code from} paths, its regex renames in order, where
     * it lands; {@code unreadable} says what of it the import cannot follow (null when nothing).
     */
    record Copy(
            String task,
            String into,
            List<String> from,
            List<Rename> renames,
            @Nullable String unreadable) {}

    /** One {@code rename(pattern, replacement)}: Gradle's RegExpNameMapper, the first match replaced. */
    record Rename(String pattern, String replacement) {
        String apply(String name) {
            Matcher m = Pattern.compile(pattern).matcher(name);
            return m.find() ? m.replaceFirst(replacement) : name;
        }
    }

    record Configuration(
            String name,
            /** The class path its dependencies reach: {@code main}, {@code provided}, {@code runtime} or {@code test}. */
            @Nullable String feeds,
            List<Dependency> dependencies,
            List<Constraint> constraints) {}

    /**
     * One declared dependency. {@code kind} is {@code module} (Maven coordinates), {@code project}
     * (a sibling, {@code projectPath}), {@code files} or {@code other}. {@code version} is the
     * declared version, empty when the declaration carried none; {@code strict}/{@code
     * required}/{@code prefer} are the rich-version parts; {@code category} is {@code platform} or
     * {@code enforced-platform} for a BOM; {@code fixtures} marks {@code testFixtures(project(...))},
     * {@code tests} a project asked for a configuration that holds the jar of its tests.
     */
    record Dependency(
            String kind,
            String group,
            String artifact,
            String version,
            @Nullable String strict,
            @Nullable String required,
            @Nullable String prefer,
            @Nullable String category,
            boolean intransitive,
            List<String> excludes,
            @Nullable String classifier,
            @Nullable String type,
            @Nullable String projectPath,
            boolean fixtures,
            boolean tests,
            List<String> files,
            @Nullable String text) {

        String module() {
            return group + ":" + artifact;
        }

        /** This dependency on another artifact of its group. */
        Dependency withArtifact(String other) {
            return new Dependency(
                    kind,
                    group,
                    other,
                    version,
                    strict,
                    required,
                    prefer,
                    category,
                    intransitive,
                    excludes,
                    classifier,
                    type,
                    projectPath,
                    fixtures,
                    tests,
                    files,
                    text);
        }

        /** The version to write: the strict one, else the required one, else the declared or preferred one. */
        String effectiveVersion() {
            if (strict != null && !strict.isBlank()) return strict;
            if (required != null && !required.isBlank()) return required;
            if (!version.isBlank()) return version;
            return prefer == null ? "" : prefer;
        }

        boolean isPlatform() {
            return category != null && category.endsWith("platform");
        }
    }

    record Constraint(String module, String version) {}

    /** What stands in for a library: by a rule of the build, or as the winner of a {@code conflict} over one capability. */
    record Substitute(String by, boolean conflict) {}

    /** A library that another asks for as {@code asked} and gets as {@code got}. */
    record Held(String module, String asked, String got) {}

    record Task(String name, String type, String group) {}

    // The keys the init script writes. Spelled here, and only here, on the Java side so the reader
    // and its writer — Groovy, in jk-import-model.init.gradle — are paired by name.
    static final String BOOT_BUILD_INFO = "bootBuildInfo";
    static final String CATEGORY = "category";
    static final String CLASSIFIER = "classifier";
    static final String CONFIGURATIONS = "configurations";
    static final String CONSTRAINTS = "constraints";
    static final String DEPENDENCIES = "dependencies";
    static final String DESCRIPTION = "description";
    static final String EXCLUDES = "excludes";
    static final String FILES = "files";
    static final String FEEDS = "feeds";
    static final String FIXTURES = "fixtures";
    static final String GRADLE = "gradle";
    static final String IMPORTED_BOMS = "importedBoms";
    static final String INCLUDES = "includes";
    static final String INTRANSITIVE = "intransitive";
    static final String JAVA = "java";
    static final String KOTLIN = "kotlin";
    static final String KOTLIN_JVM_TARGET = "kotlinJvmTarget";
    static final String KOTLIN_VERSION = "kotlinVersion";
    static final String MAIN_CLASS = "mainClass";
    static final String MANAGED_VERSIONS = "managedVersions";
    static final String MANIFEST = "manifest";
    static final String PLUGIN_CLASSES = "pluginClasses";
    static final String PLUGIN_VERSIONS = "pluginVersions";
    static final String PLUGINS = "plugins";
    static final String PREFER = "prefer";
    static final String PROJECT_PATH = "projectPath";
    static final String PROJECTS = "projects";
    static final String RAW_STRING = "rawString";
    static final String RELEASE = "release";
    static final String RELOCATIONS = "relocations";
    static final String RESOLVED = "resolved";
    static final String REPOSITORIES = "repositories";
    static final String ARCHIVES_NAME = "archivesName";
    static final String ARTIFACT_ID = "artifactId";
    static final String COMPILE_JAVA = "compileJava";
    static final String COMPILE_TEST_JAVA = "compileTestJava";
    static final String COMPILER_ARGS = "compilerArgs";
    static final String GROUP_ID = "groupId";
    static final String INCLUDED_BUILDS = "includedBuilds";
    static final String FROM_INCLUDED = "fromIncluded";
    static final String BUILD_DIR = "buildDir";
    static final String FILTERS = "filters";
    static final String JVM_ARGS = "jvmArgs";
    static final String FORK_EVERY = "forkEvery";
    static final String READS_JAR = "readsJar";
    static final String JAR_EXCLUDES = "jarExcludes";
    static final String MACHINE_JVM_ARGS = "machineJvmArgs";
    static final String POM_DESCRIPTION = "pomDescription";
    static final String POM_NAME = "pomName";
    static final String POM_URL = "pomUrl";
    static final String PUBLICATIONS = "publications";
    static final String SYSTEM_PROPERTIES = "systemProperties";
    static final String TEST = "test";
    static final String VENDOR = "vendor";
    static final String CREDENTIAL = "credential";
    static final String RELEASES = "releases";
    static final String SNAPSHOTS = "snapshots";
    static final String GROUPS = "groups";
    static final String KIND = "kind";
    static final String NAME = "name";
    static final String SECRET_ENV = "secretEnv";
    static final String UNMAPPED_CONTENT = "unmappedContent";
    static final String URL = "url";
    static final String USERNAME = "username";
    static final String USERNAME_ENV = "usernameEnv";
    static final String REQUIRED = "required";
    static final String RESOURCES = "resources";
    static final String ROOT_NAME = "rootName";
    static final String SETTINGS_REPOSITORIES = "settingsRepositories";
    static final String SHADED_PATTERN = "shadedPattern";
    static final String SOURCE_COMPATIBILITY = "sourceCompatibility";
    static final String SOURCE_SETS = "sourceSets";
    static final String SPRING_BOOT_BOM = "springBootBom";
    static final String STRICT = "strict";
    static final String TARGET_COMPATIBILITY = "targetCompatibility";
    static final String INCLUDE_TAGS = "includeTags";
    static final String EXCLUDE_TAGS = "excludeTags";
    static final String TASKS = "tasks";
    static final String TASK = "task";
    static final String OUTPUTS = "outputs";
    static final String CLASSES = "classes";
    static final String JAVA_INCLUDES = "javaIncludes";
    static final String JAVA_EXCLUDES = "javaExcludes";
    static final String COPIES = "copies";
    static final String DIR = "dir";
    static final String FROM = "from";
    static final String INTO = "into";
    static final String RENAMES = "renames";
    static final String PATTERN = "pattern";
    static final String REPLACEMENT = "replacement";
    static final String UNREADABLE = "unreadable";
    static final String TEXT = "text";
    static final String TOOLCHAIN = "toolchain";
    static final String TYPE = "type";
    static final String XJC = "xjc";
    static final String AVRO = "avro";
    static final String AVRO_SOURCES = "sources";
    static final String RULED = "ruled";
    static final String PRODUCERS = "producers";
    static final String SCHEMA_REGISTRY = "schemaRegistry";

    /**
     * The {@code test} task's system properties with string values, its JVM arguments (its
     * {@code jvmArgs} and what its argument providers give), its {@code forkEvery} (test classes per
     * JVM, 0 for no limit), and the providers' arguments that name a path on the importing machine,
     * which are not imported.
     */
    record TestTask(
            Map<String, String> systemProperties,
            List<String> jvmArgs,
            int forkEvery,
            List<String> machineJvmArgs,
            /** The task's {@code include} patterns over class files ({@code **}{@code /*Test.class}). */
            List<String> includes,
            /** The task's {@code exclude} patterns over class files. */
            List<String> excludes,
            /** The task's {@code filter { }} patterns over class and method names, an excluded one after {@code !}. */
            List<String> filters,
            /**
             * Whether the task's classpath holds the project's own jar and not its main classes
             * (the {@code java-test-fixtures} plugin's test runtime classpath).
             */
            boolean readsJar,
            /** The JUnit Platform tags or TestNG groups the task runs alone. */
            List<String> includeTags,
            /** The tags or groups the task leaves out. */
            List<String> excludeTags,
            /** What else narrows it (engines, JUnit 4 categories, TestNG suite files), in the build's words. */
            List<String> selectors,
            /** The environment variables the task sets. */
            Map<String, String> env,
            /** Those whose value is not the import's to write, each with why. */
            List<String> envUnwritten,
            boolean ignoreFailures,
            /** The major of the {@code javaLauncher} the build gives the task itself; 0 for the project's toolchain. */
            int jdk) {}

    /** A {@code Test} task beside {@code test}, over {@code sourceSet}'s classes, and the tags it selects. */
    record OtherTests(String name, String sourceSet, List<String> includeTags, List<String> excludeTags) {}

    /**
     * What {@code task} ({@code processResources}, {@code processTestResources}, {@code jar}) does
     * beside copying {@code sourceSet}'s own files: the files whose text it expands and the values
     * they read, what it copies in, and what else it does to them.
     */
    record Contents(
            String task,
            String sourceSet,
            Map<String, String> expand,
            List<String> expanded,
            List<String> adds,
            List<String> other) {}

    /** A {@code MavenPublication}: its coordinates and the POM metadata it sets. */
    record Publication(
            String name,
            String groupId,
            String artifactId,
            @Nullable String pomName,
            @Nullable String pomDescription,
            @Nullable String pomUrl) {}

    /** Parse the JSON the init script wrote. */
    static GradleModel parse(String json) {
        List<String> described = Jsonl.objectArray(json, PROJECTS);
        Map<String, String> platforms = new LinkedHashMap<>();
        for (String p : described) {
            if (Jsonl.strArray(p, PLUGINS).contains(JAVA_PLATFORM)) platforms.put(str(p, "path"), p);
        }
        List<Project> projects = new ArrayList<>();
        for (String p : described) projects.add(parseProject(p, platforms));
        List<IncludedBuild> included = new ArrayList<>();
        for (String b : Jsonl.objectArray(json, INCLUDED_BUILDS))
            included.add(new IncludedBuild(str(b, NAME), str(b, DIR)));
        return new GradleModel(
                Jsonl.str(json, GRADLE) == null ? "" : Jsonl.requiredStr(json, GRADLE),
                Jsonl.str(json, ROOT_NAME) == null ? "" : Jsonl.requiredStr(json, ROOT_NAME),
                repositories(json, SETTINGS_REPOSITORIES),
                included,
                projects,
                unread(json));
    }

    private static List<Unread> unread(String json) {
        List<Unread> out = new ArrayList<>();
        for (String u : Jsonl.objectArray(json, "unread")) out.add(new Unread(str(u, "what"), str(u, "why")));
        return out;
    }

    private static @Nullable War war(@Nullable String json) {
        return json == null ? null : new War(Jsonl.str(json, NAME), Jsonl.str(json, "webapp"));
    }

    private static List<Repository> repositories(String json, String key) {
        List<Repository> out = new ArrayList<>();
        for (String r : Jsonl.objectArray(json, key)) {
            String c = Jsonl.nested(r, CREDENTIAL);
            out.add(new Repository(
                    str(r, URL),
                    str(r, NAME),
                    Jsonl.strArray(r, GROUPS),
                    Jsonl.strArray(r, UNMAPPED_CONTENT),
                    c == null
                            ? null
                            : new Credential(
                                    str(c, KIND),
                                    Jsonl.str(c, SECRET_ENV),
                                    Jsonl.str(c, USERNAME_ENV),
                                    Jsonl.str(c, USERNAME)),
                    Jsonl.bool(r, RELEASES, true),
                    Jsonl.bool(r, SNAPSHOTS, true)));
        }
        return out;
    }

    private static Project parseProject(String p, Map<String, String> platforms) {
        List<SourceSet> sourceSets = new ArrayList<>();
        for (String s : Jsonl.objectArray(p, SOURCE_SETS)) {
            List<OutputDir> outputs = new ArrayList<>();
            for (String o : Jsonl.objectArray(s, OUTPUTS)) {
                List<Copy> copies = new ArrayList<>();
                for (String c : Jsonl.objectArray(o, COPIES)) {
                    List<Rename> renames = new ArrayList<>();
                    for (String r : Jsonl.objectArray(c, RENAMES))
                        renames.add(new Rename(str(r, PATTERN), str(r, REPLACEMENT)));
                    copies.add(new Copy(
                            str(c, TASK), str(c, INTO), Jsonl.strArray(c, FROM), renames, Jsonl.str(c, UNREADABLE)));
                }
                List<Task> tasks = new ArrayList<>();
                for (String t : Jsonl.objectArray(o, TASKS)) tasks.add(new Task(str(t, TASK), str(t, TYPE), ""));
                outputs.add(new OutputDir(str(o, DIR), copies, tasks));
            }
            sourceSets.add(new SourceSet(
                    str(s, "name"),
                    Jsonl.strArray(s, JAVA),
                    Jsonl.strArray(s, RESOURCES),
                    Jsonl.strArray(s, KOTLIN),
                    strings(s, "groovy"),
                    strings(s, "scala"),
                    Jsonl.strArray(s, CLASSES),
                    outputs,
                    Jsonl.strArray(s, JAVA_INCLUDES),
                    Jsonl.strArray(s, JAVA_EXCLUDES),
                    strings(s, "generated"),
                    compile(Jsonl.nested(s, "compile")),
                    major(Jsonl.str(s, KOTLIN_JVM_TARGET))));
        }
        List<Configuration> configurations = new ArrayList<>();
        for (String c : Jsonl.objectArray(p, CONFIGURATIONS)) {
            List<Dependency> deps = new ArrayList<>();
            List<Constraint> constraints = new ArrayList<>();
            declared(c, platforms, new HashSet<>(), deps, constraints);
            configurations.add(new Configuration(str(c, "name"), Jsonl.str(c, FEEDS), deps, constraints));
        }
        List<Task> tasks = new ArrayList<>();
        for (String t : Jsonl.objectArray(p, TASKS))
            tasks.add(new Task(str(t, "name"), str(t, "type"), str(t, "group")));
        List<RelocationRules.Relocation> relocations = new ArrayList<>();
        for (String r : Jsonl.objectArray(p, RELOCATIONS)) {
            String pattern = Jsonl.str(r, "pattern");
            if (pattern == null) continue;
            relocations.add(new RelocationRules.Relocation(
                    pattern,
                    Jsonl.str(r, SHADED_PATTERN),
                    Jsonl.bool(r, RAW_STRING, false),
                    Jsonl.strArray(r, INCLUDES),
                    Jsonl.strArray(r, EXCLUDES)));
        }
        String compilerArgs = Jsonl.nested(p, COMPILER_ARGS);
        String testJson = Jsonl.nested(p, TEST);
        List<Publication> publications = new ArrayList<>();
        for (String pub : Jsonl.objectArray(p, PUBLICATIONS)) {
            publications.add(new Publication(
                    str(pub, NAME),
                    str(pub, GROUP_ID),
                    str(pub, ARTIFACT_ID),
                    Jsonl.str(pub, POM_NAME),
                    Jsonl.str(pub, POM_DESCRIPTION),
                    Jsonl.str(pub, POM_URL)));
        }
        String javaJson = Jsonl.nested(p, JAVA);
        Java java = javaJson == null
                ? null
                : new Java(
                        Jsonl.intValue(javaJson, TOOLCHAIN, 0),
                        Jsonl.str(javaJson, VENDOR),
                        major(Jsonl.str(javaJson, SOURCE_COMPATIBILITY)),
                        major(Jsonl.str(javaJson, TARGET_COMPATIBILITY)),
                        major(Jsonl.str(javaJson, "runs")));
        return new Project(
                str(p, "path"),
                str(p, "projectName"),
                str(p, "dir"),
                str(p, "group"),
                str(p, "version"),
                Jsonl.str(p, DESCRIPTION),
                Jsonl.strArray(p, PLUGINS),
                Jsonl.strArray(p, PLUGIN_CLASSES),
                Jsonl.strMap(p, PLUGIN_VERSIONS),
                java,
                Jsonl.str(p, KOTLIN_VERSION),
                major(Jsonl.str(p, KOTLIN_JVM_TARGET)),
                Jsonl.str(p, MAIN_CLASS),
                strings(p, "jvmArgs"),
                Jsonl.bool(p, BOOT_BUILD_INFO, false),
                Jsonl.strMap(p, MANIFEST),
                repositories(p, REPOSITORIES),
                sourceSets,
                configurations,
                Jsonl.strMap(p, MANAGED_VERSIONS),
                lists(Jsonl.nested(p, "managedExclusions")),
                Jsonl.str(p, SPRING_BOOT_BOM),
                Jsonl.strArray(p, IMPORTED_BOMS),
                tasks,
                relocations,
                xjc(Jsonl.nested(p, XJC)),
                avro(Jsonl.nested(p, AVRO)),
                resolved(Jsonl.strArray(p, RESOLVED)),
                resolved(strings(p, "running")),
                resolved(strings(p, "testsReach")),
                strings(p, "kotlinStdlibAsked"),
                supplied(strings(p, "supplied")),
                resolved(strings(p, "ruledVersions")),
                resolved(strings(p, "overriddenVersions")),
                substituted(p),
                held(p),
                Set.copyOf(strings(p, "shipped")),
                strings(p, "leftOut"),
                compilerArgs == null || !Jsonl.has(compilerArgs, COMPILE_JAVA)
                        ? null
                        : Jsonl.strArray(compilerArgs, COMPILE_JAVA),
                compilerArgs == null || !Jsonl.has(compilerArgs, COMPILE_TEST_JAVA)
                        ? null
                        : Jsonl.strArray(compilerArgs, COMPILE_TEST_JAVA),
                testTask(testJson),
                Jsonl.str(p, ARCHIVES_NAME),
                publications,
                ruled(Jsonl.nested(p, RULED)),
                producers(Jsonl.nested(p, PRODUCERS)),
                schemaRegistry(Jsonl.nested(p, SCHEMA_REGISTRY)),
                asyncApiSpecs(p),
                Jsonl.has(p, JAR_EXCLUDES) ? Jsonl.strArray(p, JAR_EXCLUDES) : List.of(),
                Jsonl.str(p, BUILD_DIR) == null ? "build" : str(p, BUILD_DIR),
                strings(p, FROM_INCLUDED),
                otherTests(p),
                contents(p),
                lists(Jsonl.nested(p, "kotlinArgs")),
                lists(Jsonl.nested(p, "kotlinPlugins")),
                war(Jsonl.nested(p, "war")),
                unread(p),
                strings(p, "notCarried"));
    }

    private static List<String> strings(String json, String key) {
        return Jsonl.has(json, key) ? Jsonl.strArray(json, key) : List.of();
    }

    private static Map<String, String> strings(@Nullable String json) {
        Map<String, String> out = new LinkedHashMap<>();
        if (json != null && MiniJson.parse(json) instanceof Map<?, ?> m) {
            m.forEach((k, v) -> out.put(String.valueOf(k), String.valueOf(v)));
        }
        return out;
    }

    private static List<OtherTests> otherTests(String project) {
        List<OtherTests> out = new ArrayList<>();
        for (String t : Jsonl.objectArray(project, "testTasks")) {
            out.add(new OtherTests(
                    str(t, NAME), str(t, "sourceSet"), strings(t, INCLUDE_TAGS), strings(t, EXCLUDE_TAGS)));
        }
        return out;
    }

    private static List<Contents> contents(String project) {
        List<Contents> out = new ArrayList<>();
        for (String c : Jsonl.objectArray(project, "copies")) {
            out.add(new Contents(
                    str(c, TASK),
                    str(c, "sourceSet"),
                    strings(Jsonl.nested(c, "expand")),
                    strings(c, "expanded"),
                    strings(c, "adds"),
                    strings(c, "other")));
        }
        return out;
    }

    private static Map<String, List<String>> lists(@Nullable String json) {
        Map<String, List<String>> out = new LinkedHashMap<>();
        if (json != null && MiniJson.parse(json) instanceof Map<?, ?> byId) {
            byId.forEach((id, options) -> out.put(
                    String.valueOf(id),
                    options instanceof List<?> l
                            ? l.stream().map(String::valueOf).toList()
                            : List.of()));
        }
        return out;
    }

    /**
     * What {@code configuration} declares, a {@code platform(project(…))} of the build's own as what
     * that {@code java-platform} project declares: its constraints, and the platforms it takes in
     * turn. jk has no module that is only versions, so each module that takes them says them.
     */
    private static void declared(
            String configuration,
            Map<String, String> platforms,
            Set<String> taken,
            List<Dependency> deps,
            List<Constraint> constraints) {
        for (String d : Jsonl.objectArray(configuration, DEPENDENCIES)) {
            Dependency dep = parseDependency(d);
            String platform = dep.kind().equals("project") ? platforms.get(dep.projectPath()) : null;
            if (platform == null) {
                if (!deps.contains(dep)) deps.add(dep);
            } else if (taken.add(dep.projectPath())) {
                for (String c : Jsonl.objectArray(platform, CONFIGURATIONS)) {
                    declared(c, platforms, taken, deps, constraints);
                }
            }
        }
        for (String k : Jsonl.objectArray(configuration, CONSTRAINTS)) {
            Constraint constraint = new Constraint(str(k, "module"), str(k, "version"));
            if (!constraints.contains(constraint)) constraints.add(constraint);
        }
    }

    /** The {@code test} task's settings; null without the task. */
    private static @Nullable TestTask testTask(@Nullable String testJson) {
        if (testJson == null) return null;
        return new TestTask(
                Jsonl.strMap(testJson, SYSTEM_PROPERTIES),
                Jsonl.strArray(testJson, JVM_ARGS),
                (int) Math.min(Integer.MAX_VALUE, Math.max(0, Jsonl.longValue(testJson, FORK_EVERY, 0))),
                Jsonl.has(testJson, MACHINE_JVM_ARGS) ? Jsonl.strArray(testJson, MACHINE_JVM_ARGS) : List.of(),
                Jsonl.has(testJson, INCLUDES) ? Jsonl.strArray(testJson, INCLUDES) : List.of(),
                Jsonl.has(testJson, EXCLUDES) ? Jsonl.strArray(testJson, EXCLUDES) : List.of(),
                Jsonl.has(testJson, FILTERS) ? Jsonl.strArray(testJson, FILTERS) : List.of(),
                Jsonl.bool(testJson, READS_JAR, false),
                strings(testJson, INCLUDE_TAGS),
                strings(testJson, EXCLUDE_TAGS),
                strings(testJson, "selectors"),
                strings(Jsonl.nested(testJson, "env")),
                strings(testJson, "envUnwritten"),
                Jsonl.bool(testJson, "ignoreFailures", false),
                Jsonl.intValue(testJson, "jdk", 0));
    }

    private static List<AsyncApiSpec> asyncApiSpecs(String project) {
        List<AsyncApiSpec> out = new ArrayList<>();
        for (String s : Jsonl.objectArray(project, "asyncApiSpecs")) {
            out.add(new AsyncApiSpec(
                    Jsonl.str(s, "specPath"),
                    Jsonl.strArray(s, "modelPackages"),
                    Jsonl.bool(s, "generatesCode", false),
                    Jsonl.str(s, "specArtifact")));
        }
        return out;
    }

    private static @Nullable SchemaRegistry schemaRegistry(@Nullable String json) {
        if (json == null) return null;
        List<Download> subjects = new ArrayList<>();
        for (String s : Jsonl.objectArray(json, "subjects")) {
            int version = Jsonl.intValue(s, "version", 0);
            subjects.add(new Download(
                    str(s, "subject"), version > 0 ? version : null, Jsonl.bool(s, "regex", false), str(s, "output")));
        }
        return new SchemaRegistry(
                Jsonl.str(json, "url"),
                Jsonl.bool(json, "auth", false),
                Jsonl.str(json, "usernameEnv"),
                Jsonl.str(json, "passwordEnv"),
                subjects,
                Jsonl.bool(json, "registers", false));
    }

    private static Map<String, List<Producer>> producers(@Nullable String json) {
        if (json == null) return Map.of();
        Map<String, List<Producer>> out = new LinkedHashMap<>();
        if (MiniJson.parse(json) instanceof Map<?, ?> byDir) {
            byDir.forEach((dir, rows) -> {
                List<Producer> list = new ArrayList<>();
                if (rows instanceof List<?> l) {
                    for (Object row : l) {
                        if (row instanceof Map<?, ?> r && r.get("task") != null) {
                            Object plugin = r.get("plugin");
                            list.add(new Producer(
                                    String.valueOf(r.get("task")),
                                    String.valueOf(r.get("type")),
                                    plugin == null ? null : String.valueOf(plugin)));
                        }
                    }
                }
                out.put(String.valueOf(dir), List.copyOf(list));
            });
        }
        return out;
    }

    private static @Nullable Xjc xjc(@Nullable String json) {
        if (json == null) return null;
        return new Xjc(
                Jsonl.str(json, "xsdDir"),
                Jsonl.str(json, "defaultPackage"),
                Jsonl.strArray(json, "bindingFiles"),
                Jsonl.strArray(json, "options"));
    }

    private static @Nullable Avro avro(@Nullable String json) {
        if (json == null) return null;
        return new Avro(Jsonl.strArray(json, AVRO_SOURCES), Jsonl.str(json, BUILD_DIR));
    }

    /** Per plugin id, each read property's value as the init script wrote it. */
    @SuppressWarnings("unchecked")
    private static Map<String, Map<String, Object>> ruled(@Nullable String json) {
        if (json == null) return Map.of();
        Map<String, Map<String, Object>> out = new LinkedHashMap<>();
        if (MiniJson.parse(json) instanceof Map<?, ?> byId) {
            byId.forEach((id, values) -> {
                if (values instanceof Map<?, ?> m) out.put(String.valueOf(id), (Map<String, Object>) m);
            });
        }
        return out;
    }

    private static @Nullable Compile compile(@Nullable String c) {
        if (c == null) return null;
        return new Compile(
                str(c, TASK),
                Jsonl.intValue(c, RELEASE, 0),
                major(Jsonl.str(c, SOURCE_COMPATIBILITY)),
                major(Jsonl.str(c, TARGET_COMPATIBILITY)),
                strings(c, "args"),
                c.contains("\"processors\"")
                        ? Jsonl.objectArray(c, "processors").stream()
                                .map(GradleModel::parseDependency)
                                .toList()
                        : null,
                strings(c, "registers"));
    }

    /** {@code group:artifact@version} rows as every version each module has. */
    private static Map<String, Set<String>> supplied(List<String> rows) {
        Map<String, Set<String>> out = new LinkedHashMap<>();
        for (String row : rows) {
            int at = row.lastIndexOf('@');
            if (at > 0)
                out.computeIfAbsent(row.substring(0, at), m -> new HashSet<>()).add(row.substring(at + 1));
        }
        return out;
    }

    private static Map<String, Substitute> substituted(String project) {
        Map<String, Substitute> out = new LinkedHashMap<>();
        for (String s : Jsonl.objectArray(project, "substituted"))
            out.put(str(s, "module"), new Substitute(str(s, "by"), Jsonl.bool(s, "conflict", false)));
        return out;
    }

    private static List<Held> held(String project) {
        List<Held> out = new ArrayList<>();
        for (String h : Jsonl.objectArray(project, "heldBack"))
            out.add(new Held(str(h, "module"), str(h, "asked"), str(h, "got")));
        return out;
    }

    /** {@code group:artifact@version} rows as each module's highest version. */
    private static Map<String, String> resolved(List<String> rows) {
        Map<String, String> out = new LinkedHashMap<>();
        for (String row : rows) {
            int at = row.lastIndexOf('@');
            if (at <= 0 || at == row.length() - 1) continue;
            out.merge(row.substring(0, at), row.substring(at + 1), (a, b) -> Versions.compare(a, b) >= 0 ? a : b);
        }
        return out;
    }

    private static Dependency parseDependency(String d) {
        return new Dependency(
                str(d, "kind"),
                str(d, "group"),
                str(d, "artifact"),
                str(d, "version"),
                Jsonl.str(d, STRICT),
                Jsonl.str(d, REQUIRED),
                Jsonl.str(d, PREFER),
                Jsonl.str(d, CATEGORY),
                Jsonl.bool(d, INTRANSITIVE, false),
                Jsonl.strArray(d, EXCLUDES),
                Jsonl.str(d, CLASSIFIER),
                Jsonl.str(d, TYPE),
                Jsonl.str(d, PROJECT_PATH),
                Jsonl.bool(d, FIXTURES, false),
                Jsonl.bool(d, "tests", false),
                Jsonl.strArray(d, FILES),
                Jsonl.str(d, TEXT));
    }

    private static String str(String json, String key) {
        String v = Jsonl.str(json, key);
        return v == null ? "" : v;
    }

    /** {@code "17"} or {@code "1.8"} as a major; {@code 0} for none. */
    static int major(@Nullable String compatibility) {
        if (compatibility == null || compatibility.isBlank()) return 0;
        String v = compatibility.startsWith("1.") ? compatibility.substring(2) : compatibility;
        int dot = v.indexOf('.');
        try {
            return Integer.parseInt(dot > 0 ? v.substring(0, dot) : v);
        } catch (NumberFormatException e) {
            return 0;
        }
    }
}
