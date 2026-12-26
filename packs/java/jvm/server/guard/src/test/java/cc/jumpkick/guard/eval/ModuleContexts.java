// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import cc.jumpkick.guard.extract.ModuleIndexes;
import cc.jumpkick.guard.extract.WorkspaceFacts;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.guard.schema.Lane;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;

/** A test's {@link Freezer.Contexts}: the one module of a small project, from its own directory. */
final class ModuleContexts {

    private ModuleContexts() {}

    static List<EvalContext> of(Path root, Lane lane, Rule rule) throws IOException {
        Path module = Files.isDirectory(root.resolve("m")) ? root.resolve("m") : root;
        List<Path> modules = List.of(module);
        WorkspaceFacts facts = ModuleIndexes.in(modules);
        return List.of(new EvalContext(
                        lane,
                        root,
                        module.equals(root) ? "" : "m",
                        module,
                        modules,
                        () -> facts.merged(modules),
                        () -> null,
                        List::of)
                .withWorkspace(facts));
    }
}
