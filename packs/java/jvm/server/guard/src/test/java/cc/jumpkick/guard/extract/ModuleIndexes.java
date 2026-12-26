// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.extract;

import cc.jumpkick.guard.facts.FactsFormat;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.BuildLayout;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * A test's workspace facts from its modules' own directories: the classes under {@code
 * target/classes}, else the index the test wrote at {@code target/incremental/main-guard.idx}; the
 * trees under {@code target/generated-sources} and {@code target/ksp} are the generated sources.
 */
public final class ModuleIndexes {

    private ModuleIndexes() {}

    /** The facts as the directories stand now. */
    public static WorkspaceFacts in(List<Path> modules) throws IOException {
        Map<Path, WorkspaceFacts.Compiled> out = new LinkedHashMap<>();
        for (Path m : modules) {
            Path target = BuildLayout.moduleTargetDir(m);
            Path index = FactsIndexing.indexPath(target, "main");
            Path classes = target.resolve("classes");
            FactsIndexing.Ensured main;
            if (Files.isDirectory(classes)) main = FactsIndexing.ensure(classes, index);
            else if (Files.isRegularFile(index))
                main = new FactsIndexing.Ensured(
                        index,
                        FactsFormat.readHeader(index).orElseThrow().bodyDigest(),
                        1,
                        FactsIndexing.Ensured.Tier.FRESH);
            else continue;
            List<Path> generated = new ArrayList<>();
            for (String tree : List.of("generated-sources", "ksp"))
                if (Files.isDirectory(target.resolve(tree)))
                    generated.addAll(PathUtil.childDirectories(target.resolve(tree)));
            out.put(m, new WorkspaceFacts.Compiled(main, generated));
        }
        return new WorkspaceFacts(out);
    }
}
