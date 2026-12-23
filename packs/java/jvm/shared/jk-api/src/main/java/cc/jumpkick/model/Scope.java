// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

/** Dependency scope (Maven names). {@code system} is intentionally absent — rejected on import. */
public enum Scope {
    EXPORT("export", "export-dependencies"),
    MAIN("main", "dependencies"),
    PROVIDED("provided", "provided-dependencies"),
    RUNTIME("runtime", "runtime-dependencies"),
    TEST("test", "test-dependencies"),
    PROCESSOR("processor", "processor-dependencies"),
    /**
     * Annotation processors and javac plugins compile-test alone runs, beside every {@link
     * #PROCESSOR} entry; compile-main never sees them. Solved in the processor graph.
     */
    TEST_PROCESSOR("test-processor", "test-processor-dependencies"),
    PLATFORM("platform", "platform-dependencies"),
    /**
     * Versions the manifest manages for modules it does not declare — Maven's inline {@code
     * <dependencyManagement>} entries, Gradle's {@code constraints}. An entry pins a transitive
     * edge onto its module the way a one-module BOM does; it is never a classpath entry of its
     * own, and it beats every {@link #PLATFORM} BOM on that module.
     */
    MANAGED("managed", "managed-dependencies"),
    /**
     * Jars a plugin worker's fork needs and nothing of the module's own compiles or runs with: the
     * SDK floor of a pinned third-party plugin, written by {@code jk lock} itself. The only scope
     * with no manifest table: a hand-written {@code [java.plugin-dependencies]} is a parse error.
     */
    PLUGIN("plugin", "plugin-dependencies"),
    /** {@code jk run}/{@code jk dev} runtime only; never in artifacts or POMs. */
    DEV("dev", "dev-dependencies"),
    /** {@link #DEV} plus test compile/runtime; never in artifacts or POMs. */
    TEST_DEV("test-dev", "test-dev-dependencies");

    private final String canonical;
    private final String tomlSection;

    Scope(String canonical, String tomlSection) {
        this.canonical = canonical;
        this.tomlSection = tomlSection;
    }

    /** Lowercase canonical name of this scope (e.g. {@code "main"}, {@code "test"}). */
    public String canonical() {
        return canonical;
    }

    /**
     * The key of this scope's dependency table inside a {@code jk.toml}'s {@code [java]}.
     * MAIN maps to {@code "dependencies"}; every other scope maps to
     * {@code "<canonical>-dependencies"} (e.g. {@code "test-dependencies"}).
     */
    public String tomlSection() {
        return tomlSection;
    }

    /** {@link #tomlSection()} as a path from the manifest's root, {@code java.test-dependencies}: how a message names it. */
    public String tomlTable() {
        return "java." + tomlSection;
    }

    /**
     * Resolve a scope from its {@link #canonical()} name — the form persisted in {@code jk-lock.toml}.
     * {@code valueOf(name.toUpperCase())} breaks on hyphenated canonicals ({@code "test-dev"} is
     * {@code TEST_DEV}); this is the single reverse mapping.
     */
    public static Scope fromCanonical(String canonical) {
        for (Scope s : values()) {
            if (s.canonical.equals(canonical)) return s;
        }
        throw new IllegalArgumentException("unknown scope: " + canonical);
    }
}
