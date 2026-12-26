// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.schema;

import static cc.jumpkick.guard.schema.KeySpec.choice;
import static cc.jumpkick.guard.schema.KeySpec.optional;
import static cc.jumpkick.guard.schema.KeySpec.required;
import static cc.jumpkick.guard.schema.KeyType.BOOL;
import static cc.jumpkick.guard.schema.KeyType.INT;
import static cc.jumpkick.guard.schema.KeyType.NUMBER;
import static cc.jumpkick.guard.schema.KeyType.NUMBER_OR_TABLE;
import static cc.jumpkick.guard.schema.KeyType.STRING;
import static cc.jumpkick.guard.schema.KeyType.STRING_LIST;
import static cc.jumpkick.guard.schema.KeyType.STRING_OR_LIST;
import static cc.jumpkick.guard.schema.KeyType.TABLE;
import static cc.jumpkick.guard.schema.KeyType.TABLE_LIST;

import cc.jumpkick.guard.schema.Kind.InsteadRule;
import cc.jumpkick.guard.schema.Kind.KeyGroup;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.RepositorySpec;
import java.util.Collections;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;

/**
 * The key tables, one-of groups and examples per kind. Data, not code: the loader validates against
 * it, {@code explain --schema} prints it, the manual renders it, and a test loads every example
 * through the real loader so the reference cannot rot.
 */
final class KindSchemas {

    private KindSchemas() {}

    /** Keys every kind accepts. {@code kind} and {@code why} are required on all of them. */
    static final List<KeySpec> COMMON = List.of(
            choice("kind", true, "the closed rule kind", kindIds()),
            required("why", STRING, "one sentence: the defect this rule prevents"),
            optional("scope", STRING_OR_LIST, "module globs the rule applies to; default every module"),
            choice("source-set", false, "which compiled sources a bytecode rule reads", "main", "test", "guard", "all"),
            optional("allow", TABLE_LIST, "{ in, reason } pairs where the rule does not apply; a stale entry is red"),
            optional("baseline", BOOL, "tolerate today's violations in jk-guards-baseline.toml; tighten-only"),
            optional(
                    "fixture",
                    STRING,
                    "guard-fixtures/<id>, whose Bad files must break the rule and Ok files must not: run where the tree has no site"),
            optional("locked", BOOL, "a pack's word: a consumer cannot allow against this rule"),
            optional(
                    "requires-jk",
                    STRING,
                    "the oldest JumpKick release that reads this rule as written; an older one holds it back with a notice"));

    static final List<String> BLANK_MODES = List.of("comments", "comments+strings", "none", "code", "prose");

    /** One kind's key table, one-of groups, instead rule and example. */
    private record Schema(List<KeySpec> keys, List<KeyGroup> groups, InsteadRule instead, String example) {}

    private static final Map<Kind, Schema> SCHEMAS;

    static {
        Map<Kind, Schema> m = new EnumMap<>(Kind.class);
        define(
                m,
                Kind.FORBID,
                InsteadRule.REQUIRED,
                List.of(
                        required(
                                "signatures",
                                STRING_LIST,
                                "pkg.Class, pkg.Class#method(desc), #FIELD, #<init>(**), pkg.**, or a @bundled set"),
                        optional(
                                "owner",
                                STRING_OR_LIST,
                                "the class or package where the call is legal; probed every run"),
                        optional("args", STRING_LIST, "fire only when this literal immediately precedes the invoke"),
                        optional(
                                "except-annotated",
                                STRING_OR_LIST,
                                "origin members carrying this annotation are exempt")),
                List.of(),
                """
                [guards.no-system-out]
                kind       = "forbid"
                signatures = ["@jdk-system-out"]
                instead    = "the injected org.slf4j.Logger"
                why        = "stdout is not a log sink in a service"
                """);
        define(
                m,
                Kind.ANNOTATE,
                InsteadRule.OPTIONAL,
                List.of(
                        optional("require", STRING, "annotation that must be present"),
                        optional("forbid", STRING, "annotation that must not be present"),
                        choice(
                                "on",
                                true,
                                "the element the rule reads",
                                "package",
                                "class",
                                "method",
                                "field",
                                "parameter",
                                "test-class"),
                        optional(
                                "matching",
                                TABLE,
                                "a classes-style predicate narrowing the elements, e.g. { source-language = \"java\" }"),
                        optional("with-value", STRING, "an attribute value the annotation must carry")),
                List.of(new KeyGroup(List.of("require", "forbid"), true)),
                """
                [guards.no-field-injection]
                kind    = "annotate"
                forbid  = "org.springframework.beans.factory.annotation.Autowired"
                on      = "field"
                instead = "constructor injection"
                why     = "a field-injected bean cannot be constructed in a test without the container"
                """);
        define(
                m,
                Kind.CLASSES,
                InsteadRule.OPTIONAL,
                List.of(
                        required("that", TABLE, "predicates selecting classes; each negatable with a leading !"),
                        required("should", TABLE, "predicates every selected class must satisfy")),
                List.of(),
                """
                [guards.entities-live-in-model]
                kind   = "classes"
                that   = { annotated-with = "jakarta.persistence.Entity" }
                should = { reside-in = "..domain.model..", be = ["!abstract"] }
                why    = "an entity outside the model package is a repository leak"
                """);
        define(
                m,
                Kind.STATICS,
                InsteadRule.OPTIONAL,
                List.of(
                        optional(
                                "reachable-from",
                                STRING_OR_LIST,
                                "modules whose dependency closure the rule judges; default every module in scope"),
                        optional(
                                "managed",
                                STRING_LIST,
                                "initializers whose value is managed, pkg.Class#method; such a field passes"),
                        optional(
                                "holders",
                                STRING_LIST,
                                "types beyond the JDK's collections that hold mutable state, pkg.Class or a glob"),
                        optional(
                                "ignore-types",
                                STRING_LIST,
                                "field types that never hold state (seams, loggers), pkg.Class or a glob"),
                        optional(
                                "reasons",
                                STRING_LIST,
                                "prefixes an allow entry's reason must start with; allow entries name pkg.Class#FIELD")),
                List.of(),
                """
                [guards.no-static-caches]
                kind    = "statics"
                managed = ["com.acme.cache.Caches#bounded"]
                reasons = ["live registry:", "content-keyed:"]
                instead = "Caches.bounded(n), or an allow entry naming the field and why its lifetime is safe"
                why     = "a static map in a long-lived service grows and goes stale for the life of the process"
                """);
        define(
                m,
                Kind.LAYERS,
                InsteadRule.ABSENT,
                List.of(
                        required("layers", TABLE, "name = package glob, module glob, or a list of module globs"),
                        required("access", TABLE, "name = [layers it may depend on]"),
                        choice("edges", false, "which dependency edges are read", "manifest", "classes", "both"),
                        optional("exports", TABLE, "module = [packages visible across modules]"),
                        optional("exact", BOOL, "a declared but unused module dependency is a violation"),
                        optional(
                                "closed",
                                BOOL,
                                "an edge from a layered module or class to one in no layer is a violation")),
                List.of(),
                """
                [guards.layers]
                kind   = "layers"
                layers = { web = "..web..", service = "..service..", repo = "..repository.." }
                access = { web = ["service"], service = ["repo"] }
                edges  = "classes"
                why    = "controllers that touch repositories skip validation"
                """);
        define(
                m,
                Kind.CYCLES,
                InsteadRule.ABSENT,
                List.of(
                        optional("matching", STRING, "slice pattern, e.g. com.acme.features.(*).."),
                        choice("over", false, "cycles over modules instead of packages", "modules"),
                        optional("across-modules", BOOL, "follow package edges across module boundaries")),
                List.of(new KeyGroup(List.of("matching", "over"), true)),
                """
                [guards.no-feature-cycles]
                kind     = "cycles"
                matching = "com.acme.features.(*).."
                why      = "a cyclic component has no edge anyone can name to cut"
                """);
        define(
                m,
                Kind.COUPLING,
                InsteadRule.OPTIONAL,
                List.of(
                        choice(
                                "measure",
                                true,
                                "mutual: class pairs that reference each other's members; efferent: classes one class references; static-fan-in: classes referencing a static-only holder",
                                "mutual",
                                "efferent",
                                "static-fan-in"),
                        optional(
                                "packages",
                                STRING_LIST,
                                "package patterns whose top-level classes are measured; default every package"),
                        optional(
                                "cap",
                                INT,
                                "efferent and static-fan-in: the most classes one class may reach or be reached by (default 15)")),
                List.of(),
                """
                [guards.no-mutual-classes]
                kind     = "coupling"
                measure  = "mutual"
                packages = ["com.acme.billing.."]
                baseline = true
                why      = "two classes that call each other are one class split by line count"
                """);
        define(m, Kind.SPLIT_PACKAGE, InsteadRule.ABSENT, List.of(), List.of(), """
                [guards.one-module-per-package]
                kind = "split-package"
                why  = "package-private reach across a jar boundary stops working under JPMS"
                """);
        define(
                m,
                Kind.API,
                InsteadRule.ABSENT,
                List.of(
                        required("against", STRING, "a jar path, a g:a:v the lock pins, previous-release, or baseline"),
                        choice("breaking", false, "what a breaking change does", "forbid", "baseline"),
                        optional("packages", STRING_LIST, "API package globs; default the module's exported packages"),
                        optional("codes", STRING_LIST, "japicmp change codes to ignore")),
                List.of(),
                """
                [guards.api-compat]
                kind     = "api"
                against  = "previous-release"
                packages = ["com.acme.sdk.."]
                breaking = "baseline"
                why      = "a removed public method is a customer's build going red"
                """);
        define(m, Kind.TEST, InsteadRule.OPTIONAL, List.of(), List.of(), """
                # not a TOML kind: a guard test is a @Guard method in a @GuardSuite class under src/guard/java.
                # jk does not run them: use another kind here, or write the rule as a test under src/test.
                # jk guard explain --schema guard-test prints the skeleton; the id shares the rule namespace.
                """);
        define(
                m,
                Kind.DEPEND,
                InsteadRule.OPTIONAL,
                List.of(
                        optional("ban", STRING_LIST, "coordinates (g:a, * in artifact) that may not appear"),
                        optional("coordinate", STRING, "one coordinate whose scope placement is constrained"),
                        optional("only-in", STRING_LIST, "scopes the coordinate may appear in"),
                        optional("never-in", STRING_LIST, "scopes the coordinate may not appear in"),
                        optional("require", TABLE, "g:a = version floor"),
                        optional("licenses", TABLE, "forbid = [SPDX globs]"),
                        optional("scopes", STRING_LIST, "scopes the rule reads; default all"),
                        optional(
                                "convergence",
                                BOOL,
                                "one version per artifact in each set of rows one classpath reads: the workspace's plain rows, then each partitioned member's view of the lock; a member's own row under its BOM beside the workspace's is not divergence"),
                        optional("no-dynamic", BOOL, "no floating selectors"),
                        optional(
                                "no-snapshot",
                                BOOL,
                                "no -SNAPSHOT versions; a local install's is refused only under CI, release, publish")),
                List.of(new KeyGroup(
                        List.of("ban", "coordinate", "require", "licenses", "convergence", "no-dynamic", "no-snapshot"),
                        false)),
                """
                [guards.no-junit4]
                kind    = "depend"
                ban     = ["junit:junit", "commons-logging:commons-logging"]
                instead = "org.junit.jupiter:junit-jupiter · org.slf4j:jcl-over-slf4j"
                why     = "one test framework; one logging facade"
                """);
        define(
                m,
                Kind.TOOLCHAIN,
                InsteadRule.ABSENT,
                List.of(
                        optional("java", STRING, "JDK release range, e.g. >=21"),
                        optional("kotlin", STRING, "Kotlin version range"),
                        optional("plugins", TABLE, "pinned = true: no floating plugin selector"),
                        optional("repositories", TABLE, "only = [repository names allowed]")),
                List.of(new KeyGroup(List.of("java", "kotlin", "plugins", "repositories"), false)),
                """
                [guards.toolchain]
                kind         = "toolchain"
                java         = ">=21"
                repositories = { only = ["%s", "corp-nexus"] }
                why          = "one JDK floor; no artifact from an unvetted repository"
                """.formatted(RepositorySpec.CENTRAL));
        define(
                m,
                Kind.TIERS,
                InsteadRule.OPTIONAL,
                List.of(
                        optional("uses", STRING_LIST, "type globs whose use routes a test class"),
                        optional("tagged", STRING_LIST, "tags whose presence routes a test class"),
                        optional("suite", STRING, "the suite such classes must live in"),
                        optional("tag", STRING, "the tag such classes must carry")),
                List.of(new KeyGroup(List.of("uses", "tagged"), true), new KeyGroup(List.of("suite", "tag"), true)),
                """
                [guards.containers-are-integration]
                kind  = "tiers"
                uses  = ["org.testcontainers.**"]
                suite = "integration"
                why   = "a Docker daemon is not a unit-test dependency"
                """);
        define(
                m,
                Kind.TEXT,
                InsteadRule.REQUIRED,
                List.of(
                        optional("pattern", STRING, "a Java regex"),
                        optional("patterns", STRING_LIST, "several regexes, any of which is a hit"),
                        optional(
                                "hit",
                                STRING,
                                "a snippet the pattern must match through the chosen view — the bite proof"),
                        optional("miss", STRING, "a snippet the pattern must not match"),
                        optional("files", STRING_LIST, "file globs; default the module source trees"),
                        new KeySpec(
                                "blank",
                                STRING,
                                false,
                                BLANK_MODES,
                                "the view: comments blanked (default), comments+strings, none, code (comments only), or prose (comments, and Markdown or HTML outside its code)"),
                        optional("count", TABLE, "{ exactly | min | max, per = file | tree | match }"),
                        optional("owner", STRING_OR_LIST, "files where a match is legal"),
                        optional("languages", STRING_LIST, "restrict to these source languages")),
                List.of(new KeyGroup(List.of("pattern", "patterns"), true)),
                """
                [guards.no-todo-without-owner]
                kind    = "text"
                pattern = "\\\\bTODO\\\\b(?!\\\\()"
                blank   = "code"
                hit     = "// TODO fix later"
                miss    = "// TODO(ada) fix later"
                instead = "TODO(<owner>) …"
                why     = "an unowned TODO is a comment nobody will read again"
                """);
        define(
                m,
                Kind.METRIC,
                InsteadRule.ABSENT,
                List.of(
                        required(
                                "measure",
                                STRING,
                                "lines, fqcn, matches:<rule>, comment-lines, methods, params, public-members, cyclomatic, coverage.line, coverage.branch, jar-size, native-size, lint.findings, lint.<tool>"),
                        optional("cap", NUMBER_OR_TABLE, "maximum, scalar or per-language table"),
                        optional("min", NUMBER_OR_TABLE, "minimum, scalar or per-language table"),
                        optional(
                                "band",
                                NUMBER,
                                "with baseline: how far a unit may move either side of its entry and still hold it (default 0)"),
                        choice("per", false, "the unit measured", "file", "class", "method", "module", "comment"),
                        optional("files", STRING_LIST, "file globs for text measures")),
                List.of(new KeyGroup(List.of("cap", "min"), true)),
                """
                [guards.file-size]
                kind     = "metric"
                measure  = "lines"
                cap      = { java = 800, kt = 600 }
                baseline = true
                why      = "a file that no longer fits a context window no longer fits a reviewer"
                """);
        define(
                m,
                Kind.VOCABULARY,
                InsteadRule.REQUIRED,
                List.of(
                        required("owner", STRING, "the class whose static final Strings are the vocabulary"),
                        optional("shape", STRING, "exact (default), hyphenated, or regex:<pattern>"),
                        optional("homonyms", STRING_LIST, "literals of the shape that are legitimately something else"),
                        optional("min-length", INT, "ignore shorter literals"),
                        optional("inverse", BOOL, "also report literals of the shape with no owner")),
                List.of(),
                """
                [guards.task-names]
                kind    = "vocabulary"
                owner   = "cc.jumpkick.task.TaskNames"
                shape   = "hyphenated"
                inverse = true
                instead = "TaskNames.<CONSTANT>"
                why     = "a step name typed twice is a rename that half-lands"
                """);
        define(
                m,
                Kind.PARITY,
                InsteadRule.ABSENT,
                List.of(
                        required(
                                "left",
                                TABLE,
                                "one extractor: { workspace-modules = \"" + ManifestPaths.MANIFEST + "\" }"),
                        required("right", TABLE, "the other extractor"),
                        choice("direction", false, "which differences are violations", "both", "left-in-right")),
                List.of(),
                """
                [guards.both-builds-see-modules]
                kind  = "parity"
                left  = { workspace-modules = "%s" }
                right = { gradle-includes = "settings.gradle.kts" }
                why   = "a module one build cannot see is built half the time"
                """.formatted(ManifestPaths.MANIFEST));
        define(
                m,
                Kind.GENERATED,
                InsteadRule.ABSENT,
                List.of(
                        required("source", TABLE, "the extractor that is the truth"),
                        required("template", TABLE, "table(columns), list, arrow-chain, toml-array, code-block"),
                        required("into", STRING, "the file carrying the generated block"),
                        optional("markers", STRING, "the marker name; default the rule id")),
                List.of(),
                """
                [guards.guard-registry-doc]
                kind     = "generated"
                source   = { guard-ids = true }
                template = { table = ["id", "kind", "why"] }
                into     = "docs/contributors/code-as-art.md"
                markers  = "guards"
                why      = "the registry drifted twice by hand; the third reconciliation is not by hand"
                """);
        define(
                m,
                Kind.OUTPUT,
                InsteadRule.ABSENT,
                List.of(
                        optional("pom", TABLE, "no-unspecified = true, groups = [published groups]"),
                        optional("jar", TABLE, "forbid-entries, require-entries"),
                        optional("manifest", TABLE, "jar manifest attributes that must be present")),
                List.of(new KeyGroup(List.of("pom", "jar", "manifest"), false)),
                """
                [guards.published-poms]
                kind = "output"
                pom  = { no-unspecified = true, groups = ["cc.jumpkick"] }
                why  = "a POM with an unspecified coordinate is an artifact nobody can depend on"
                """);
        define(
                m,
                Kind.COMMIT,
                InsteadRule.REQUIRED,
                List.of(
                        optional("pattern", STRING, "a regex the message must not match"),
                        optional("patterns", STRING_LIST, "several such regexes"),
                        optional("forbid-trailers", STRING_LIST, "trailer globs, e.g. Co-Authored-By: *bot*"),
                        optional("require", STRING_LIST, "regexes the message must match")),
                List.of(new KeyGroup(List.of("pattern", "patterns", "forbid-trailers", "require"), false)),
                """
                [guards.no-agent-trailers]
                kind            = "commit"
                forbid-trailers = ["Co-Authored-By: *bot*", "Generated-By: *"]
                instead         = "author commits as a human contributor"
                why             = "attribution trailers are noise in blame"
                """);
        SCHEMAS = Collections.unmodifiableMap(m);
    }

    private static Schema schema(Kind kind) {
        return Objects.requireNonNull(SCHEMAS.get(kind), kind.id());
    }

    private static void define(
            Map<Kind, Schema> into,
            Kind kind,
            InsteadRule instead,
            List<KeySpec> keys,
            List<KeyGroup> groups,
            String example) {
        into.put(kind, new Schema(List.copyOf(keys), List.copyOf(groups), instead, example.stripIndent()));
    }

    /** The keys every kind shares. */
    public static List<KeySpec> common() {
        return COMMON;
    }

    static List<KeySpec> keysOf(Kind kind) {
        return schema(kind).keys();
    }

    static List<KeyGroup> groupsOf(Kind kind) {
        return schema(kind).groups();
    }

    static InsteadRule insteadOf(Kind kind) {
        return schema(kind).instead();
    }

    static String exampleOf(Kind kind) {
        return schema(kind).example();
    }

    private static String[] kindIds() {
        Kind[] all = Kind.values();
        String[] ids = new String[all.length];
        for (int i = 0; i < all.length; i++) ids[i] = all[i].id();
        return ids;
    }
}
