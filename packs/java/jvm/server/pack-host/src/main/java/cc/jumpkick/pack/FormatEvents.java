// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.jsonl.MiniJson;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;

/**
 * The formatter's file events ({@code CodeFormatter}'s stream) as the format and guard steps read
 * them: a {@code changed} file under {@code --check} is a finding, a failed file an error, and a
 * {@code slow} event a warning only, since the file's own verdict follows it (jk format printed it
 * as a progress line). The guard failed gson on "still formatting after 577 ms", a file that then
 * came back clean on a loaded machine.
 */
final class FormatEvents {

    private FormatEvents() {}

    /** The counts of one run and the diagnostics (severity, code, message, location) it reports. */
    record Tally(int changed, int clean, int errors, List<Map<String, Object>> diagnostics) {}

    static Tally read(String stream, boolean check) {
        int changed = 0;
        int clean = 0;
        int errors = 0;
        List<Map<String, Object>> diags = new ArrayList<>();
        for (String line : stream.split("\\R")) {
            if (line.isBlank()) continue;
            Map<String, Object> m;
            try {
                m = Rpc.asMap(MiniJson.parse(line));
            } catch (RuntimeException notJson) {
                continue;
            }
            if (!"file".equals(m.get("t"))) continue;
            String status = J.str(m, "status", "");
            Map<String, Object> at = J.obj("file", J.str(m, "path", ""));
            switch (status) {
                // "skipped": a file the formatter leaves alone (generated source, an unnamed class).
                case "clean", "skipped" -> clean++;
                case "changed" -> {
                    changed++;
                    if (check) {
                        errors++;
                        diags.add(J.obj(
                                "severity", "error",
                                "code", "java:format",
                                "message", "not formatted (jk format rewrites it)",
                                "location", at));
                    }
                }
                case "slow" ->
                    diags.add(J.obj(
                            "severity",
                            "warning",
                            "code",
                            "java:format-slow",
                            "message",
                            J.str(m, "msg", "slow to format"),
                            "location",
                            at));
                default -> {
                    errors++;
                    diags.add(J.obj(
                            "severity",
                            "error",
                            "code",
                            "java:format",
                            "message",
                            "not formatted: " + J.str(m, "msg", status),
                            "location",
                            at));
                }
            }
        }
        return new Tally(changed, clean, errors, diags);
    }
}
