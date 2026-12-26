// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.http.Http;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Deterministic coverage of the resolved-closure cache (the warm-build fast path), which
 * {@link KotlinBtaResolver} and {@link GroovyToolResolver} now share. The Maven resolution itself
 * is network-bound and exercised end-to-end by the higher-level Kotlin and Groovy build tests.
 * The per-language halves — the supported-version floors — stay in the two resolver tests.
 */
class ToolClosureTest {

    @Test
    void round_trips_a_recorded_closure(@TempDir Path dir) throws IOException {
        Cas cas = new Cas(dir.resolve("cache"));
        List<String> shas = seedBlobs(cas, "alpha", "beta", "gamma");
        Path cacheFile = dir.resolve("closure.shas");

        ToolClosure.writeCachedClosure(cacheFile, shas);
        List<Path> jars = requireNonNull(ToolClosure.readCachedClosure(cacheFile, cas));
        assertThat(jars).hasSize(3);
        // Each recorded hash maps back to its CAS path, in order.
        for (int i = 0; i < shas.size(); i++) {
            assertThat(jars.get(i)).isEqualTo(cas.pathFor(shas.get(i)));
            assertThat(jars.get(i)).isRegularFile();
        }
    }

    /** A record cut at a line's end reads as a shorter classpath, so a rewrite never shows one. */
    @Test
    void a_record_is_replaced_whole(@TempDir Path dir) throws IOException {
        Path record = dir.resolve("closure.shas");
        ToolClosure.writeCachedClosure(record, List.of("a", "b"));
        Path reader = Files.createLink(dir.resolve("reader"), record);

        ToolClosure.writeCachedClosure(record, List.of("c"));

        assertThat(Files.readAllLines(reader)).containsExactly("a", "b");
        assertThat(Files.readAllLines(record)).containsExactly("c");
    }

    @Test
    void absent_cache_file_is_a_miss(@TempDir Path dir) throws IOException {
        Cas cas = new Cas(dir.resolve("cache"));
        assertThat(ToolClosure.readCachedClosure(dir.resolve("nope.shas"), cas)).isNull();
    }

    @Test
    void evicted_blob_invalidates_the_whole_closure(@TempDir Path dir) throws IOException {
        Cas cas = new Cas(dir.resolve("cache"));
        List<String> shas = seedBlobs(cas, "one", "two");
        Path cacheFile = dir.resolve("closure.shas");
        ToolClosure.writeCachedClosure(cacheFile, shas);

        // Evict one blob from the CAS — a partial closure is unusable, so the
        // whole thing must miss and force a fresh resolve.
        Files.delete(cas.pathFor(shas.get(0)));

        assertThat(ToolClosure.readCachedClosure(cacheFile, cas)).isNull();
    }

    @Test
    void blank_lines_are_ignored(@TempDir Path dir) throws IOException {
        Cas cas = new Cas(dir.resolve("cache"));
        List<String> shas = seedBlobs(cas, "x");
        Path cacheFile = dir.resolve("closure.shas");
        Files.writeString(cacheFile, "\n" + shas.get(0) + "\n\n", StandardCharsets.UTF_8);

        assertThat(ToolClosure.readCachedClosure(cacheFile, cas)).hasSize(1);
    }

    /**
     * The closure another project's repositories served is on disk; under a claim of its group it is
     * nobody's answer, and the claimant, which serves nothing here, is asked: for every compiler.
     */
    @Test
    void a_closure_kept_without_a_claim_is_not_the_claimants(@TempDir Path dir) throws Exception {
        Cas cas = new Cas(dir.resolve("cache"));
        List<String> shas = seedBlobs(cas, "public compiler");
        MavenRepo corp = new MavenRepo("corp", dir.resolve("m2").toUri(), new Http(), cas);
        RepoGroup open = RepoGroup.of(corp);
        for (String group :
                List.of("org.jetbrains.kotlin", "org.apache.groovy", "org.scala-lang", "com.google.devtools.ksp")) {
            RepoGroup claimed = new RepoGroup(List.of(corp), List.of(List.of(group)));
            for (Compiler c : List.of(
                    new Compiler("org.jetbrains.kotlin", "kotlin-bta", KotlinBtaResolver::resolveClasspath),
                    new Compiler("org.apache.groovy", "groovy", GroovyToolResolver::resolveClasspath),
                    new Compiler("org.scala-lang", "scala", ScalaToolResolver::resolveClasspath),
                    new Compiler("com.google.devtools.ksp", "ksp", KspResolver::resolveClasspath))) {
                if (!c.group().equals(group)) continue;
                Path entry = Files.createDirectories(
                        cas.root().resolve("tools").resolve(c.tool()).resolve("99.0.0"));
                ToolClosure.writeCachedClosure(entry.resolve("closure.shas"), shas);
                Files.createDirectories(entry.resolve("lib"));
                Files.writeString(entry.resolve("lib/compiler.jar"), "public compiler");
                c.of().resolve(open, cas, "99.0.0");
                assertThatThrownBy(() -> c.of().resolve(claimed, cas, "99.0.0"))
                        .as(c.tool())
                        .hasMessageContaining(group);
            }
        }
    }

    private interface Resolver {
        Object resolve(RepoGroup repos, Cas cas, String version) throws Exception;
    }

    private record Compiler(String group, String tool, Resolver of) {}

    private static List<String> seedBlobs(Cas cas, String... bodies) throws IOException {
        List<String> shas = new ArrayList<>();
        for (String body : bodies) {
            Path p = cas.put(body.getBytes(StandardCharsets.UTF_8));
            shas.add(cas.hashFromPath(p).orElseThrow());
        }
        return shas;
    }
}
