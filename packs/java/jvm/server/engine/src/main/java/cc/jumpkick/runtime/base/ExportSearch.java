// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.compat.ExportProcessors.Found;
import cc.jumpkick.compile.ClasspathProcessors;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.compile.KspProcessors;
import cc.jumpkick.lock.LockView;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.Collection;
import java.util.HashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;

/**
 * Whether the class paths of an exported module bring annotation processors, as jk's compiles find
 * them: from the jars its lock pins, and from the members it uses. A jar this machine does not hold
 * may bring one, and a build told to look finds none where there is none.
 */
final class ExportSearch {

    /** Writes the registration of the processors it is on the class path of. */
    private static final String AUTO_SERVICE = "com.google.auto.service";

    private static final List<String> RESOURCES = List.of("src/main/resources", "resources");

    private final GenerateOps.Locks locks;
    private final Map<String, Path> dirs = new HashMap<>();
    private final Map<String, JkBuild> members = new HashMap<>();

    /** Over a workspace whose {@code modules}, by directory, name each other by coordinate. */
    ExportSearch(GenerateOps.Locks locks, Map<Path, JkBuild> modules) {
        this.locks = locks;
        modules.forEach((dir, jk) -> {
            String module = jk.project().group() + ":" + jk.project().name();
            dirs.put(module, dir);
            members.put(module, jk);
        });
    }

    /** What the class paths of {@code view} bring, the module at {@code dir} as {@link ExportView} writes it. */
    Found of(Path dir, JkBuild declared, JkBuild view) {
        boolean own = registered(dir);
        boolean main = brings(dir, declared, view, ClasspathResolver.COMPILE_MAIN);
        // The tests' class path begins with the module's classes.
        boolean tests = own || autoService(view) || main || brings(dir, declared, view, ClasspathResolver.COMPILE_TEST);
        return new Found(main, tests, own, ksp(dir, view), KspResolver.versionFor(view));
    }

    private boolean brings(Path dir, JkBuild declared, JkBuild view, Set<Scope> scopes) {
        for (String member : used(view, scopes)) {
            Path at = dirs.get(member);
            JkBuild jk = members.get(member);
            if (at != null && jk != null && (registered(at) || autoService(jk))) return true;
        }
        Lockfile lock = locks.of(dir);
        if (lock == null) {
            return scopes.stream()
                    .flatMap(s -> view.dependencies().of(s).stream())
                    .anyMatch(d -> !dirs.containsKey(d.module()));
        }
        for (Lockfile.Artifact row : ClasspathResolver.moduleRows(lock, scopes, declared, dir)) {
            if (row.checksum() == null) continue;
            Path jar = locks.jar(row);
            if (jar == null || ClasspathProcessors.registersProcessor(jar)) return true;
        }
        return false;
    }

    /** The members {@code view} reaches from {@code scopes}, by coordinate. */
    private Set<String> used(JkBuild view, Set<Scope> scopes) {
        Set<String> out = new LinkedHashSet<>();
        ArrayDeque<JkBuild> next = new ArrayDeque<>(List.of(view));
        while (!next.isEmpty()) {
            JkBuild jk = next.remove();
            Collection<Scope> passed = jk == view ? scopes : ClasspathResolver.COMPILE_MAIN;
            for (Scope s : passed) {
                for (Dependency d : jk.dependencies().of(s)) {
                    JkBuild member = members.get(d.module());
                    if (member != null && out.add(d.module())) next.add(member);
                }
            }
        }
        return out;
    }

    /** Whether the module at {@code dir} has the registration among its files. */
    private static boolean registered(Path dir) {
        return RESOURCES.stream()
                .anyMatch(r -> Files.isRegularFile(dir.resolve(r).resolve(ClasspathProcessors.SERVICE)));
    }

    private static boolean autoService(JkBuild jk) {
        return jk.dependencies().byScope().values().stream()
                .flatMap(List::stream)
                .anyMatch(d -> d.group().equals(AUTO_SERVICE));
    }

    /** The declared processors that KSP runs, by {@code group:artifact}. */
    private Set<String> ksp(Path dir, JkBuild view) {
        Set<String> out = new LinkedHashSet<>();
        Lockfile lock = locks.of(dir);
        LockView rows = lock == null ? null : lock.on(LockView.PROCESSOR);
        for (Scope s : LockView.PROCESSOR) {
            for (Dependency d : view.dependencies().of(s)) {
                Path member = dirs.get(d.module());
                if (member != null) {
                    if (RESOURCES.stream().anyMatch(r -> KspProcessors.isKspProcessor(member.resolve(r)))) {
                        out.add(d.module());
                    }
                    continue;
                }
                Lockfile.Artifact row = rows == null ? null : rows.row(d.packageKey());
                Path jar = row == null ? null : locks.jar(row);
                if (jar != null && KspProcessors.isKspProcessor(jar)) out.add(d.module());
            }
        }
        return out;
    }
}
