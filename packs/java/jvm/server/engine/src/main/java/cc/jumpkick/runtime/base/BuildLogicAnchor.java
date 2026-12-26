// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

/**
 * Where a project's {@code .jk/} stem scripts run in its build: before or after one of a module's
 * steps, or at the workspace root.
 *
 * <p>{@code jk.toml} stays data-only — the script's stem chooses the anchor, not the manifest.
 */
public enum BuildLogicAnchor {
    /**
     * Before main language compile (java/kotlin/groovy). Use for codegen that must land as
     * sources before {@code compile-*}.
     */
    BEFORE_COMPILE,
    /** After main sources are compiled (and mixed modules assembled). */
    AFTER_COMPILE,
    /** After static resources are copied into classes. */
    AFTER_RESOURCES,
    /** Immediately before packaging the jar / image. */
    BEFORE_PACKAGE,

    /**
     * The workspace root's own always-on anchor: after every member module has finished building.
     * One of two root-scoped anchors ({@link #GUARD} is the other); no member may use either.
     *
     * <p>The four above are cuts relative to a compile that a sourceless root does not have —
     * there is nothing for {@code before-compile} to be before. This one is defined by the
     * workspace instead of by a stage, which is what a workspace-wide step or check actually
     * wants: every member's sources and outputs are on disk when it runs.
     */
    AFTER_BUILD,

    /**
     * Share-the-commit checks bound to {@code --guard} / {@code --scripts-only}. Same root-only
     * shape as {@link #AFTER_BUILD} (once per graph, whole-tree cache key) but it does not run on
     * an inner {@code jk test} / {@code jk build}. Legal at a workspace root or a standalone
     * project; illegal in a workspace member.
     */
    GUARD;

    /** Whether this anchor belongs to the workspace root rather than to a module. */
    public boolean workspaceScoped() {
        return this == AFTER_BUILD || this == GUARD;
    }
}
