// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.release;

/**
 * The git tag a release carries: {@code [release] tag}, a template whose {@code {version}} is the
 * released version. Without one, {@code v<version>}; a workspace a group root lists carries its
 * artifact name in front, {@code <artifact>-v<version>}, since its siblings release versions of
 * their own in the same repository.
 */
public final class ReleaseTag {

    /** The template when {@code [release]} names none. */
    public static final String DEFAULT_TEMPLATE = "v{version}";

    private ReleaseTag() {}
}
