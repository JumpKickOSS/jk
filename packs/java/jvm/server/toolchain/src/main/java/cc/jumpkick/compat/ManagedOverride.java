// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import java.util.List;
import java.util.stream.Collectors;

/**
 * A version that the imported build manages otherwise than the parent or BOM the import writes as a
 * platform, written as a row of its own.
 *
 * @param scope {@link Scope#PLATFORM} for a BOM of the parent that the project moves up, else {@link Scope#MANAGED}
 * @param instead what the written platforms say; empty for a BOM and for a library they say nothing of
 */
public record ManagedOverride(Scope scope, String module, String version, String instead) {

    /** Whether {@code d}, declared in {@code scope}, is the row this wrote. */
    public boolean wrote(Scope scope, Dependency d) {
        return scope == this.scope
                && d.module().equals(module)
                && d.version() instanceof VersionSelector.Exact e
                && e.version().equals(version);
    }

    /** The rows a line names before it counts the rest. */
    private static final int NAMED = 8;

    /** The report's line for {@code all}, the rows an import keeps. */
    public static String line(List<ManagedOverride> all) {
        List<ManagedOverride> rows = all.stream().distinct().toList();
        return "versions the build sets over those of its parent or BOM, kept as "
                + rows.stream()
                        .limit(NAMED)
                        .map(o -> o.scope() == Scope.PLATFORM
                                ? "BOM " + o.module() + " " + o.version()
                                : o.module() + " " + o.version()
                                        + (o.instead().isEmpty() ? "" : " (over " + o.instead() + ")"))
                        .collect(Collectors.joining(", "))
                + (rows.size() > NAMED ? " and " + (rows.size() - NAMED) + " more" : "")
                + " in [java.platform-dependencies] and [java.managed-dependencies]";
    }
}
