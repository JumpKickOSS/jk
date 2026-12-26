// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.config.StampedMemo.FileStamp;
import cc.jumpkick.library.LibraryCatalog;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Map;
import java.util.Objects;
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

    /** The last names read, and the downloaded catalog's stamp they were read at: a reactor asks once per dependency. */
    private record Read(@Nullable FileStamp at, CatalogShortNames names) {}

    private static volatile @Nullable Read last;

    public static CatalogShortNames layered() {
        FileStamp now = FileStamp.of(LibraryCatalog.downloadedFile());
        Read known = last;
        if (known != null && Objects.equals(known.at(), now)) return known.names();
        CatalogShortNames names = read();
        last = new Read(now, names);
        return names;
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
