// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolve.testing;

import cc.jumpkick.config.testing.BoundedGlobal;
import cc.jumpkick.repo.EffectivePomBuilder;
import cc.jumpkick.repo.GradleModuleMetadata;
import cc.jumpkick.repo.MavenMetadataCache;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.KmpRedirects;
import java.util.Optional;
import org.jspecify.annotations.Nullable;

/**
 * Every process-wide resolve memo. Restore-only: fixture repositories reuse one coordinate with
 * different bytes, so the memos are dropped rather than put back.
 */
public final class ResolveProcessCacheGlobal implements BoundedGlobal {

    @Override
    public String name() {
        return "resolve-process-memos";
    }

    @Override
    public Optional<Object> capture() {
        return Optional.empty();
    }

    @Override
    public void restore(@Nullable Object captured) {
        EffectivePomBuilder.clearProcessCache();
        GradleModuleMetadata.clearParseCache();
        RepoGroup.clearProcessFetchCache();
        RepoGroup.clearProcessVersionsCache();
        MavenMetadataCache.dropBodyMemo();
        KmpRedirects.clearProcessCache();
    }
}
