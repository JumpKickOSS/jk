// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.LeftOut;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import java.util.function.Consumer;

/**
 * Dependencies no POM gives a version, which Maven refuses to build and a manifest cannot write:
 * left out, each with an error row. Applied last, for a member of the build, a dependency declared
 * twice and a platform give one after its POM is read.
 */
final class Versionless {

    private Versionless() {}

    static JkBuild leaveOut(JkBuild build, Consumer<String> error) {
        List<String> left = new ArrayList<>();
        JkBuild without = LeftOut.dependencies(build, Versionless::is, left);
        for (String module : left) {
            error.accept(module + ": no version in the POM, its parents or its BOMs; left out. Add it to jk.toml"
                    + " with its version");
        }
        return without;
    }

    /** {@code byScope} less them, for who judges a version. */
    static Map<Scope, List<Dependency>> others(Map<Scope, List<Dependency>> byScope) {
        Map<Scope, List<Dependency>> out = new EnumMap<>(Scope.class);
        byScope.forEach((scope, deps) ->
                out.put(scope, deps.stream().filter(d -> !is(d)).toList()));
        return out;
    }

    static boolean is(Dependency d) {
        return !d.isWorkspace()
                && DependencyMapping.UNRESOLVED.equals(d.version().raw());
    }
}
