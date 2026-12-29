// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.MavenPackaging;
import cc.jumpkick.model.PackageId;
import java.nio.file.Path;

/**
 * The file a lock row's package is in a Maven repository, named for its version.
 *
 * @param classifier empty for the main artifact
 */
record RowFile(String classifier, String ext, String name) {

    static RowFile of(Lockfile.Artifact row) {
        String classifier = "";
        String ext = "jar";
        try {
            PackageId id = PackageId.parse(row.name());
            classifier = id.classifier() == null ? "" : id.classifier();
            ext = row.isAar() ? "aar" : MavenPackaging.extensionOf(id.type());
        } catch (RuntimeException e) {
            // a row name jk's model does not parse: a plain jar
        }
        String named = row.classifierOfFile();
        String files = named == null ? classifier : named;
        String name = row.moduleArtifact() + "-" + row.version() + (files.isEmpty() ? "" : "-" + files) + "." + ext;
        return new RowFile(classifier, ext, name);
    }

    /** The directory of {@code row}'s version in the Maven repository at {@code repository}. */
    static Path dirIn(Path repository, Lockfile.Artifact row) {
        return repository
                .resolve(row.moduleGroup().replace('.', '/'))
                .resolve(row.moduleArtifact())
                .resolve(row.version());
    }
}
