// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.model.RepositorySpec;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;

/**
 * Where a store keeps a blob ({@link #blob}), and which directories under {@code <store>/repos/} are repository stores anyone may read. A store is
 * keyed by the origin that fills it; the tree says so in {@link ManifestPaths#REPO_ORIGIN}. Three
 * public origins keep reserved directories that predate the marker, and the first-party shelf has no
 * origin at all. Every other unmarked directory was keyed by a project's <em>name</em> for a
 * repository — nothing can say which origin filled it, so no lookup reads it.
 *
 * <p>Lives beside the lock vocabulary because the guard evaluators and the rule-pack loader need
 * the same answer as the resolver, and neither links the store implementation.
 */
public final class RepoStoreDirs {

    private RepoStoreDirs() {}

    /** True for {@code central}, {@code google} and {@code jumpkick}: public origins with reserved directories. */
    public static boolean isReservedName(String name) {
        return RepositorySpec.CENTRAL.equals(name)
                || RepositorySpec.GOOGLE.equals(name)
                || RepositorySpec.JUMPKICK_NAME.equals(name);
    }

    /**
     * Whether a child of {@code repos/}, listed with {@code attrs}, is a store tree: a directory, or a
     * link to one. A tree may live outside the store, in a pool several stores share; deleting the
     * store removes the link and leaves the pool alone.
     */
    public static boolean isTree(Path child, BasicFileAttributes attrs) {
        return attrs.isDirectory() || (attrs.isSymbolicLink() && Files.isDirectory(child));
    }

    /** True when {@code dir} is a store some lookup may read: the shelf, a reserved origin, or a marked tree. */
    public static boolean isKnown(Path dir) {
        String name = String.valueOf(dir.getFileName());
        return RepositorySpec.JK_LOCAL.equals(name)
                || isReservedName(name)
                || Files.isRegularFile(dir.resolve(ManifestPaths.REPO_ORIGIN));
    }

    /**
     * Where {@code store} keeps the blob {@code sha256Hex} names ({@code sha256/ab/cd/<rest>}), there or
     * not. Only hex digits name a blob: anything else (a separator, a {@code ..}) would resolve outside
     * the store, so it is refused. Either case names the same blob: they are stored in lower case.
     */
    public static Path blob(Path store, String sha256Hex) {
        if (sha256Hex.length() < 4 || !Hashing.isHex(sha256Hex)) {
            throw new IllegalArgumentException("sha256 hex must be at least 4 hex digits, got: " + sha256Hex);
        }
        String hex = sha256Hex.toLowerCase(Locale.ROOT);
        return store.resolve("sha256")
                .resolve(hex.substring(0, 2))
                .resolve(hex.substring(2, 4))
                .resolve(hex.substring(4));
    }

    /** Every readable store directory under {@code <storeRoot>/repos/}, sorted; empty for a cold store. */
    public static List<Path> known(Path storeRoot) {
        List<Path> out = new ArrayList<>();
        try {
            PathUtil.forEachChild(storeRoot.resolve("repos"), (child, attrs) -> {
                if (isTree(child, attrs) && isKnown(child)) out.add(child);
                return true;
            });
        } catch (IOException e) {
            return List.of();
        }
        out.sort(null);
        return List.copyOf(out);
    }
}
