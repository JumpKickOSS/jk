// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

/**
 * {@code groupId:artifactId} of the {@code pom.xml} in a directory — a Maven-only project's
 * coordinate for the journal and the project card. The group falls back to {@code <parent>}'s.
 */
public final class PomCoord {

    /** Maven's project file name. */
    public static final String POM = "pom.xml";

    private PomCoord() {}
}
