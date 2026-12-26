// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.LibDirLayout;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.LibDir;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;

/**
 * An execution's runtime jars (its inputs of the role {@code dependency}) under the names a lib
 * directory ships them ({@link LibDirLayout#libs}). A package's jar is known by its coordinate,
 * which its input is named with ({@link #name}), so two groups' {@code core-1.0.jar} both ship; a
 * sibling's keeps its own file name.
 */
final class LibJars {

    private LibJars() {}

    private static final String MAVEN = "maven:";

    /** The name of a runtime package's input: its coordinate, {@code group:artifact[:classifier]@version}. */
    static String name(String packageId, String version) {
        return (packageId.startsWith(MAVEN) ? packageId.substring(MAVEN.length()) : packageId) + "@" + version;
    }

    static List<LibDirLayout.Lib> of(PackWorkerMain.Exec x, boolean versions) throws IOException {
        Set<Path> jars = new LinkedHashSet<>(x.inputs("dependency"));
        Map<Path, Lockfile.Artifact> rows = new LinkedHashMap<>();
        for (Map<String, Object> in : J.maps(x.params, "inputs")) {
            String name = J.str(in, "name");
            if (name == null || !"dependency".equals(J.str(in, "role"))) continue;
            int at = name.lastIndexOf('@');
            String[] id = name.substring(0, at).split(":");
            if (id.length < 2) continue;
            String key = id[0] + ":" + id[1] + ":jar:" + (id.length > 2 ? id[2] : "");
            rows.put(
                    PathUtil.ofUtf8(J.str(in, "path", "")),
                    new Lockfile.Artifact(key, name.substring(at + 1), "", null, null, List.of(), List.of(), null));
        }
        return LibDirLayout.libs(new ArrayList<>(jars), rows, new LibDir(LibDir.DEFAULT_DIR, versions, List.of()));
    }
}
