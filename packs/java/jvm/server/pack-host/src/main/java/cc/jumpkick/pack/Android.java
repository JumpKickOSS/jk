// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.gradle.GradleAndroid;

/**
 * Android is not built by this release (the owner's decision of 2026-12-01 for 0.70.0; planned
 * after it, docs/roadmap.md decision 7). A member with an {@code [java.android]} table is refused before
 * anything is resolved, fetched or written, with what to do meanwhile; an import of a Gradle build
 * Gradle would build as Android is refused by {@link GradleAndroid}, which decides what that is.
 */
final class Android {

    private Android() {}

    /** Why: the sentence every refusal carries (jk-examples' Android scenarios match it). */
    static final String NOT_BUILT = GradleAndroid.NOT_BUILT;

    /** What to do meanwhile, after the reason. */
    static final String MEANWHILE = GradleAndroid.MEANWHILE;
}
