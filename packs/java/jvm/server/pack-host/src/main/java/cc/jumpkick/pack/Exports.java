// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.runtime.base.GenerateOps;
import cc.jumpkick.wire.protocol.GeneratedFiles;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * project/export through jk's own generators ({@link GenerateOps}: {@code PomExporter}, {@code
 * GradleExporter}, {@code BomExporter}), as {@code jk export maven|gradle|bom} ran them: over the
 * member's manifest (and a root's members) read through jkd's format, with each member's locked
 * versions from the lock jkd sent (the member's resolution when this host holds it, else the lock
 * section's text). jkd writes the files this answers.
 */
final class Exports {

    /** The formats, as jk's client named them ({@code pom} was {@code maven}'s alias). */
    static final List<String> FORMATS = List.of("maven", "gradle", "bom");

    private final Members members;
    private final Resolutions resolutions;

    Exports(Members members, Resolutions resolutions) {
        this.members = members;
        this.resolutions = resolutions;
    }

    Map<String, Object> export(Map<String, Object> p) throws Exception {
        String format = J.str(p, "format", "").trim().toLowerCase(Locale.ROOT);
        String kind =
                switch (format) {
                    case "maven", "pom" -> "export-maven";
                    case "gradle" -> "export-gradle";
                    case "bom" -> "export-bom";
                    default -> null;
                };
        if (kind == null) {
            if (format.equals("idea")) {
                throw new Rpc.Failure(Rpc.INVALID_PARAMS, "IntelliJ IDEA's files are jk ide --idea's, not an export");
            }
            return J.obj("pack", "java", "formats", new ArrayList<Object>(FORMATS));
        }
        Path dir = dir(p);
        Map<Path, Lockfile> locks = locks(p);
        Map<String, String> params = new LinkedHashMap<>();
        for (Map.Entry<String, Object> e : J.map(p, "options").entrySet()) {
            if (e.getValue() instanceof String s) params.put(e.getKey(), s);
        }
        GeneratedFiles g = GenerateOps.generate(
                dir, kind, params, d -> locks.get(d.toAbsolutePath().normalize()));
        if (g.error() != null && !g.error().isBlank()) throw new Rpc.Failure(Rpc.INVALID_PARAMS, g.error());
        List<Object> files = new ArrayList<>();
        for (int i = 0; i < g.paths().size(); i++) {
            files.add(J.obj("file", g.paths().get(i), "text", g.contents().get(i)));
        }
        List<Object> diags = new ArrayList<>();
        for (String note : g.notes()) {
            int bar = note.indexOf('|');
            String severity = bar > 0 ? note.substring(0, bar) : "info";
            String message = bar > 0 ? note.substring(bar + 1) : note;
            diags.add(J.obj(
                    "severity",
                    severity.equals("error") ? "error" : severity.equals("warning") ? "warning" : "info",
                    "message",
                    message,
                    "code",
                    "java:export"));
        }
        return J.obj(
                "pack",
                "java",
                "format",
                format.equals("pom") ? "maven" : format,
                "files",
                files,
                "diagnostics",
                diags);
    }

    /** The directory whose manifest is exported. */
    static Path dir(Map<String, Object> p) {
        String dirText = J.str(p, "dir");
        if (dirText == null || dirText.isBlank())
            throw new Rpc.Failure(Rpc.INVALID_PARAMS, "project/export: dir is required");
        return Path.of(dirText).toAbsolutePath().normalize();
    }

    /** Each member's lock by its directory: the resolution this host holds, else the text jkd sent. */
    private Map<Path, Lockfile> locks(Map<String, Object> p) {
        Map<String, Object> texts = J.map(J.map(p, "lock"), "members");
        Map<Path, Lockfile> out = new HashMap<>();
        for (String id : J.strs(p, "members")) {
            Members.Member m = members.get(id);
            if (m == null) continue;
            Lockfile lock = held(id);
            if (lock == null && texts.get(id) instanceof String text && !text.isBlank())
                lock = LockfileReader.parse(text);
            if (lock != null) out.put(m.dir().toAbsolutePath().normalize(), lock);
        }
        return out;
    }

    private @Nullable Lockfile held(String id) {
        Resolutions.Resolved r = resolutions.get(id);
        return r == null ? null : r.lock();
    }
}
