// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.kotlin.KotlinResolver;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.LanguageCompiler;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

class ImportedKotlinTest {

    private static final String FLOOR_API = KotlinResolver.oldestLanguage(LanguageCompiler.KOTLIN.floor());
    private static final String FLOOR_STDLIB = KotlinResolver.oldestStdlib(LanguageCompiler.KOTLIN.floor());

    /**
     * hoplite: Kotlin 1.9.25 raised to the floor compiler; its kotlin-stdlib and kotlin-reflect pins
     * to the oldest stdlib that compiler targets, not to its own (kotest 5.5.5 needs an API 2.4 dropped).
     */
    @Test
    void theKotlinLibrariesPinnedAtTheOldCompilerMoveWithIt() {
        Map<Scope, List<Dependency>> deps = new EnumMap<>(Scope.class);
        deps.put(
                Scope.MAIN,
                List.of(
                        Dependency.of(
                                "kotlin-stdlib", "org.jetbrains.kotlin:kotlin-stdlib", VersionSelector.parse("1.9.25")),
                        Dependency.of(
                                "kotlin-reflect",
                                "org.jetbrains.kotlin:kotlin-reflect",
                                VersionSelector.parse("1.9.25")),
                        Dependency.of(
                                "kotlinx-coroutines-core",
                                "org.jetbrains.kotlinx:kotlinx-coroutines-core",
                                VersionSelector.parse("1.6.4"))));
        deps.put(
                Scope.TEST,
                List.of(Dependency.of(
                        "kotlin-test", "org.jetbrains.kotlin:kotlin-test", VersionSelector.parse("1.9.20"))));
        ImportReport.Builder report = ImportReport.builder();
        VersionSelector declared = VersionSelector.parse("1.9.25");
        VersionSelector wrote = ImportedCompiler.accepted(LanguageCompiler.KOTLIN, declared, ImportReport.builder());

        ImportedKotlin.raisePins(deps, declared, wrote, report);

        assertThat(deps.get(Scope.MAIN))
                .extracting(d -> d.module() + "=" + d.version().raw())
                .containsExactly(
                        "org.jetbrains.kotlin:kotlin-stdlib=" + FLOOR_STDLIB,
                        "org.jetbrains.kotlin:kotlin-reflect=" + FLOOR_STDLIB,
                        "org.jetbrains.kotlinx:kotlinx-coroutines-core=1.6.4");
        assertThat(deps.get(Scope.TEST))
                .as("a pin at another version than the compiler's is the build's own choice")
                .extracting(d -> d.version().raw())
                .containsExactly("1.9.20");
        assertThat(report.build().issues())
                .extracting(ImportReport.Issue::message)
                .containsExactly("kotlin-reflect, kotlin-stdlib 1.9.25 raised to " + FLOOR_STDLIB
                        + ", the oldest the Kotlin " + LanguageCompiler.KOTLIN.floor()
                        + " compiler targets (-api-version "
                        + FLOOR_API + ")");
    }

    /**
     * hoplite-aws-kotlin: the AWS SDK needs kotlin-stdlib 2.0.10 or later, so Gradle resolves the
     * 1.9.25 pin higher; the import raises the pin to what the graph resolved, not to a fixed
     * version, and below the floor's oldest stdlib it still takes that.
     */
    @Test
    void aPinMovesToWhatTheGraphResolvesWhenThatIsNewer() {
        Map<Scope, List<Dependency>> deps = new EnumMap<>(Scope.class);
        deps.put(
                Scope.MAIN,
                List.of(
                        Dependency.of(
                                "kotlin-stdlib", "org.jetbrains.kotlin:kotlin-stdlib", VersionSelector.parse("1.9.25")),
                        Dependency.of(
                                "kotlin-reflect",
                                "org.jetbrains.kotlin:kotlin-reflect",
                                VersionSelector.parse("1.9.25"))));
        ImportReport.Builder report = ImportReport.builder();
        VersionSelector declared = VersionSelector.parse("1.9.25");

        ImportedKotlin.raisePins(
                deps,
                declared,
                ImportedCompiler.accepted(LanguageCompiler.KOTLIN, declared, ImportReport.builder()),
                report,
                Map.of(
                        "org.jetbrains.kotlin:kotlin-stdlib", "2.2.0",
                        "org.jetbrains.kotlin:kotlin-reflect", "1.9.25"));

        assertThat(deps.get(Scope.MAIN))
                .extracting(d -> d.module() + "=" + d.version().raw())
                .containsExactly(
                        "org.jetbrains.kotlin:kotlin-stdlib=2.2.0",
                        "org.jetbrains.kotlin:kotlin-reflect=" + FLOOR_STDLIB);
        assertThat(report.build().issues())
                .extracting(ImportReport.Issue::message)
                .containsExactly(
                        "kotlin-reflect 1.9.25 raised to " + FLOOR_STDLIB
                                + ", the oldest the Kotlin "
                                + LanguageCompiler.KOTLIN.floor() + " compiler targets (-api-version "
                                + FLOOR_API + ")",
                        "kotlin-stdlib 1.9.25 raised to 2.2.0, what the build's dependency graph resolves it to (the"
                                + " Kotlin " + LanguageCompiler.KOTLIN.floor() + " compiler targets "
                                + FLOOR_API + " or later)");
    }

    @Test
    void theApiVersionIsTheStdlibsWhenItIsOlderThanTheCompiler() {
        assertThat(KotlinResolver.apiVersionFor("2.4.10", "2.0.21")).isEqualTo("2.0");
        assertThat(KotlinResolver.apiVersionFor("2.4.10", "2.2.0")).isEqualTo("2.2");
        assertThat(KotlinResolver.apiVersionFor("2.4.10", "2.4.10")).isNull();
        assertThat(KotlinResolver.apiVersionFor("2.4.10", "2.5.0")).isNull();
    }

    @Test
    void eachCompilerHasItsOldestLanguage() {
        assertThat(KotlinResolver.oldestLanguage("2.4.21")).isEqualTo("2.0");
        assertThat(KotlinResolver.oldestLanguage("2.5.0")).isEqualTo("2.2");
        assertThat(KotlinResolver.belowOldest("2.4.21", "2.0.0")).isFalse();
        assertThat(KotlinResolver.belowOldest("2.4.21", "1.9.25")).isTrue();
        assertThat(KotlinResolver.belowOldest("2.5.0", "2.1.21")).isTrue();
        assertThat(KotlinResolver.belowOldest("2.5.0", "2.2.0")).isFalse();
    }

    /** A build of Kotlin 2.1 whose dependencies need 2.5's library: 2.5 compiles for nothing before 2.2. */
    @Test
    void aPinTheRaisedCompilerNoLongerTakesMovesToTheOldestItDoes() {
        Map<Scope, List<Dependency>> deps = new EnumMap<>(Scope.class);
        deps.put(
                Scope.TEST,
                List.of(Dependency.of(
                        "kotlin-test", "org.jetbrains.kotlin:kotlin-test", VersionSelector.parse("2.1.21"))));
        ImportReport.Builder report = ImportReport.builder();
        ImportedKotlin.raisePins(deps, VersionSelector.parse("2.1.21"), VersionSelector.parse("2.5.0"), report);
        assertThat(deps.get(Scope.TEST)).extracting(d -> d.version().raw()).containsExactly("2.2.21");
        assertThat(report.build().issues())
                .extracting(ImportReport.Issue::message)
                .containsExactly("kotlin-test 2.1.21 raised to 2.2.21, the oldest the Kotlin 2.5.0 compiler targets"
                        + " (-api-version 2.2)");
    }

    @Test
    void aKotlinAtTheFloorMovesNothing() {
        Map<Scope, List<Dependency>> deps = new EnumMap<>(Scope.class);
        List<Dependency> compile = List.of(Dependency.of(
                "kotlin-stdlib",
                "org.jetbrains.kotlin:kotlin-stdlib",
                VersionSelector.parse(LanguageCompiler.KOTLIN.floor())));
        deps.put(Scope.MAIN, compile);
        VersionSelector v = VersionSelector.parse(LanguageCompiler.KOTLIN.floor());
        ImportReport.Builder report = ImportReport.builder();
        ImportedKotlin.raisePins(deps, v, ImportedCompiler.accepted(LanguageCompiler.KOTLIN, v, report), report);
        assertThat(deps.get(Scope.MAIN)).isEqualTo(compile);
        assertThat(report.build().issues()).isEmpty();
    }
}
