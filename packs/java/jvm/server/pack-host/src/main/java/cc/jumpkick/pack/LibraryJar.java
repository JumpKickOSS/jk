// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.model.Scope;
import cc.jumpkick.runtime.ActivePlugin;
import cc.jumpkick.runtime.ActivePlugins;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * The jar a member is on another's class path. It is the member's own jar, unless a framework's
 * packager writes a program there (Spring Boot nests the classes under {@code BOOT-INF/}, Quarkus's
 * run jar has none): then it is a plain jar of the member's classes and resources beside the
 * program, made only when a member uses it. What leaves the build under the member's coordinate is
 * the program, and {@link #shipped} says so.
 */
final class LibraryJar {

    private LibraryJar() {}

    /** The end of the id of the plain jar's action, for a member whose own jar is a program. */
    private static final String OWN = "java:library-jar";

    /** The packager that writes a program where {@code m}'s jar would be; null when none does. */
    private static @Nullable ActivePlugin packager(Members.Member m) {
        Plugins.bundled();
        return ActivePlugins.packager(m.build(), m.dir()).orElse(null);
    }

    /** The action whose {@code jar} output {@code m} is on a class path. */
    static String action(Members.Member m) {
        return Planner.prefix(m) + (packager(m) == null ? Planner.KIND_JAR : OWN);
    }

    /** The plain jar of a member with a packager, {@code plain} its jar action without one. */
    static Map<String, Object> beside(Members.Member m, Map<String, Object> plain) {
        plain.put("id", Planner.prefix(m) + OWN);
        plain.put("label", "library jar");
        // Its own directory, so that it has the file name of the jar it stands for.
        plain.put(
                "outputs",
                J.list(J.obj(
                        "name", "jar", "path", "library/" + m.name() + "-" + m.version() + ".jar", "kind", "file")));
        plain.put("onDemand", true);
        return plain;
    }

    /**
     * What to say of {@code m} when {@code verb} sends it out and its artifact is a program: a warning
     * when the POM of a member that is a library names it, for whatever uses that one does not get
     * {@code m}'s classes; else a notice. Null when the artifact is a library, or goes nowhere.
     */
    static @Nullable Map<String, Object> shipped(Members.Member m, Members members, String verb) {
        if (!Set.of("install", "publish").contains(verb)
                || m.build().pomMetadata().skip()) return null;
        ActivePlugin packager = packager(m);
        if (packager == null) return null;
        Set<String> users = new TreeSet<>();
        for (Members.Member u : members.all().values()) {
            if (u.build().pomMetadata().skip() || packager(u) != null) continue;
            for (Scope scope : List.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME)) {
                if (u.siblings().getOrDefault(scope, List.of()).stream().anyMatch(s -> s.id().equals(m.id())))
                    users.add(u.name());
            }
        }
        String what = m.name() + ": jk " + verb + " sends out the program " + "["
                + packager.manifest().table() + "] packages, not a library";
        return users.isEmpty()
                ? J.obj(
                        "severity",
                        "notice",
                        "code",
                        "java:no-library",
                        "message",
                        what + ": a project that depends on it does not see its classes")
                : J.obj(
                        "severity",
                        "warning",
                        "code",
                        "java:no-library",
                        "message",
                        what + ": what depends on " + String.join(", ", users) + " needs its classes and does not"
                                + " see them. Move them to a member with no ["
                                + packager.manifest().table()
                                + "] table");
    }
}
