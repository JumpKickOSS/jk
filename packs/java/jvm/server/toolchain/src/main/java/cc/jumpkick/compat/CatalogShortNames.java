// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.config.StampedMemo;
import cc.jumpkick.config.StampedMemo.FileStamp;
import cc.jumpkick.library.LibraryCatalog;
import java.nio.file.Path;
import java.util.Collections;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * The layered library catalog reversed: {@code group:artifact} → the one short name that means it.
 * Read once per import; a GA that zero or several catalog names share has no short name (an
 * import never invents one), and a catalog that fails to load leaves every GA unnamed.
 */
public final class CatalogShortNames {

    private final Map<String, String> byModule;

    private CatalogShortNames(Map<String, String> byModule) {
        this.byModule = byModule;
    }

    /** The names read, by the downloaded catalog's stamp (null: there is none): a reactor asks once per dependency. */
    private static final StampedMemo<Path, List<@Nullable FileStamp>, CatalogShortNames> MEMO = StampedMemo.bounded(4);

    public static CatalogShortNames layered() {
        Path file = LibraryCatalog.downloadedFile();
        return MEMO.get(file, Collections.singletonList(FileStamp.of(file)), CatalogShortNames::read);
    }

    private static CatalogShortNames read() {
        Map<String, String> unique = new HashMap<>();
        Set<String> shared = new HashSet<>();
        try {
            LibraryCatalog catalog = LibraryCatalog.layered();
            for (String name : catalog.names()) {
                catalog.lookup(name).ifPresent(module -> {
                    String key = module.moduleKey();
                    if (shared.contains(key)) return;
                    if (unique.putIfAbsent(key, name) != null) {
                        unique.remove(key);
                        shared.add(key);
                    }
                });
            }
        } catch (RuntimeException e) {
            unique.clear();
        }
        return new CatalogShortNames(Map.copyOf(unique));
    }

    /** The short name for {@code groupArtifact}; empty when the catalog has none or more than one. */
    public Optional<String> of(String groupArtifact) {
        return Optional.ofNullable(byModule.get(groupArtifact));
    }
}
