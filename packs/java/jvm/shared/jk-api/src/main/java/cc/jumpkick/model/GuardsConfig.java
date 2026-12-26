// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

/**
 * The {@code [guards]} table of {@code jk.toml}: what a project says of the guard lanes.
 * The rules themselves live in {@code jk-guards.toml}, never in the manifest — the manifest is the
 * file agents edit most.
 *
 * @param onBuild whether the module and workspace lanes run on every {@code jk build} / {@code jk
 *     test} (default) or only on {@code --guard}
 * @param declared whether the table was present at all — its presence alone enables the guard
 *     lanes, so a project that never wrote it pays nothing
 */
public record GuardsConfig(boolean onBuild, boolean declared) {

    public static final GuardsConfig ABSENT = new GuardsConfig(true, false);
}
