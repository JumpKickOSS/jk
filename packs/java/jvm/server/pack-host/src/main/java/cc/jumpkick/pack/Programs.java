// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.WorkspaceClasspath;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeSet;
import java.util.function.Function;
import java.util.function.Predicate;
import org.jspecify.annotations.Nullable;

/**
 * Which members a verb that ships each program by itself takes ({@code jk image}: {@link Images},
 * {@code jk native}: {@link Natives}). The verb is the request: a program needs no table of the
 * artifact's own to be taken, and a library is left out.
 */
final class Programs {

    private Programs() {}

    /**
     * What a verb looks for. {@code table} is the artifact's table, the core's or under {@code [java]}, and {@code
     * main} the main class it names; {@code off} says a member's table turns the artifact off;
     * {@code nothing} opens the refusal and {@code remedy} ends it.
     */
    record Sought(
            String table,
            Function<JkBuild, @Nullable String> main,
            Predicate<JkBuild> off,
            String code,
            String nothing,
            String remedy) {}

    /** The members taken, or why there is none. */
    record Choice(Set<String> members, @Nullable Map<String, Object> refusal) {}

    /**
     * The members of plan request {@code p} that are programs ({@link #ships}). A library beside
     * them (or planned only for a sibling that reads it) ships inside them, so it is left out and
     * nothing is said of it. Where none is a program, a single member is chosen for its own
     * refusal, and several are refused in one line naming them. {@code mainGiven}: the request
     * names a main class, which makes a program of each member asked for.
     */
    static Choice choose(Map<String, Object> p, Members members, Sought sought, boolean mainGiven) {
        Set<String> asked = new TreeSet<>();
        for (Map<String, Object> in : J.maps(p, "members")) {
            members.require(
                    J.str(in, "member", "."),
                    Path.of(J.str(in, "dir", ".")).toAbsolutePath().normalize());
            asked.add(J.str(in, "member", "."));
        }
        Set<String> programs = new TreeSet<>();
        for (String id : asked) if (ships(members, id, sought)) programs.add(id);
        if (!programs.isEmpty()) return new Choice(programs, null);
        if (asked.size() <= 1 || mainGiven) return new Choice(asked, null);
        // Where another pack's member lies between this pack's, jkd plans them in several calls: a
        // program planned by another call answers for the libraries of this one.
        if (!J.strs(p, "later").isEmpty()) return new Choice(Set.of(), null);
        boolean first = asked.stream()
                .flatMap(id -> members.closure(id, WorkspaceClasspath.COMPILE_SCOPES).stream())
                .allMatch(s -> asked.contains(s.id()));
        if (!first && members.all().keySet().stream().anyMatch(id -> ships(members, id, sought)))
            return new Choice(Set.of(), null);
        List<Members.Member> all = asked.stream()
                .map(id -> Objects.requireNonNull(members.get(id)))
                .toList();
        List<String> off = all.stream()
                .filter(m -> sought.off().test(m.build()))
                .map(Members.Member::name)
                .toList();
        List<String> names = all.stream()
                .map(Members.Member::name)
                .filter(n -> !off.contains(n))
                .toList();
        StringBuilder why = new StringBuilder(sought.nothing()).append(": ");
        if (!off.isEmpty())
            why.append("[java.")
                    .append(sought.table())
                    .append("] enabled = false leaves out ")
                    .append(String.join(", ", off));
        if (!names.isEmpty())
            why.append(off.isEmpty() ? "" : ", and ")
                    .append("none of ")
                    .append(String.join(", ", names))
                    .append(" has a main class; ")
                    .append(sought.remedy());
        return new Choice(Set.of(), J.obj("severity", "error", "code", sought.code(), "message", why.toString()));
    }

    /**
     * Whether member {@code id} is a program the verb takes: it has an entry point or an
     * application's packager, or its own table asks for the artifact (one without a main class is
     * refused, never passed over). A workspace root's table is the members' shared settings, which
     * asks for nothing by itself.
     */
    private static boolean ships(Members members, String id, Sought sought) {
        Members.Member m = members.get(id);
        if (m == null) return false;
        JkBuild b = m.build();
        if (sought.off().test(b)) return false;
        if (b.application() != null || blank(sought.main().apply(b)) != null) return true;
        if (!id.equals(".") && members.writes(id, sought.table())) return true;
        return PluginShapes.appTree(b, m.dir()) != null || PluginShapes.scansMain(b, m.dir());
    }

    /** {@code s} without the space around it, or null when nothing is left. */
    static @Nullable String blank(@Nullable String s) {
        return s == null || s.isBlank() ? null : s.strip();
    }
}
