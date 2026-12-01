// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.kotlin.KotlinResolver;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.base.CompileToolchain;
import java.io.IOException;
import java.util.ArrayList;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * The {@code [[plugin]]} rows of the jars a member's Kotlin compile loads beside the compiler (its
 * compiler plugins: Spring's all-open, kotlinx.serialization), pinned by the sha256 of their bytes
 * as jk lock pinned them: code the compiler runs is in the lock, and a compile fetches each jar
 * with the digest its row names ({@link Langs#kotlinPlugins}). A row the previous lock holds for
 * the same coordinate and version is kept as it is, without downloading the jar again.
 */
final class CompilerPins {

    private CompilerPins() {}

    /** The digest (hex) {@code lock}'s {@code [[plugin]]} row pins for {@code c}, or null when none does. */
    static @Nullable String pinned(Lockfile lock, Coordinate c) {
        for (Lockfile.PluginEntry row : lock.plugins()) {
            if (row.coordinate().equals(c.module()) && row.version().equals(c.version()) && row.checksum() != null) {
                return row.sha256Hex();
            }
        }
        return null;
    }

    /**
     * {@code lock} with a {@code [[plugin]]} row for every Kotlin compiler plugin {@code m} compiles
     * with (none when it compiles no Kotlin): the {@code previous} lock's row for the same jar, else
     * the jar fetched through {@code repos} and pinned by its bytes.
     */
    static Lockfile pin(Lockfile lock, @Nullable Lockfile previous, Members.Member m, RepoGroup repos)
            throws IOException, InterruptedException {
        if (!Langs.mix(m, false).kotlin() && !Langs.mix(m, true).kotlin()) return lock;
        String v = CompileToolchain.kotlinVersionFor(lock, m.build());
        String version = KotlinResolver.floored(v == null || v.isBlank() ? KotlinResolver.DEFAULT_VERSION : v);
        List<Lockfile.PluginEntry> rows = new ArrayList<>(lock.plugins());
        boolean added = false;
        for (Langs.KotlinPluginUse use : Langs.kotlinPluginUses(m, lock, version)) {
            Coordinate c = use.coordinate();
            if (pinned(lock, c) != null) continue;
            Lockfile.PluginEntry row = previous == null ? null : row(previous, c);
            if (row == null) {
                var hit = repos.tryFetchArtifact(c)
                        .orElseThrow(() -> new IOException(
                                "the Kotlin compiler plugin " + c.toGav() + " is in no repository the member declares"));
                row = Lockfile.PluginEntry.fetched(
                        c.module(),
                        c.version(),
                        "sha256:" + hit.fetched().sha256(),
                        hit.repo().name() + "+" + hit.repo().baseUrl());
            }
            rows.add(row);
            added = true;
        }
        return added ? lock.withPlugins(rows) : lock;
    }

    private static Lockfile.@Nullable PluginEntry row(Lockfile lock, Coordinate c) {
        for (Lockfile.PluginEntry row : lock.plugins()) {
            if (row.coordinate().equals(c.module()) && row.version().equals(c.version()) && row.checksum() != null) {
                return row;
            }
        }
        return null;
    }
}
