// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.SafeUri;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.RepositorySpec.Permission;
import cc.jumpkick.model.RepositorySpec.Refusal;
import cc.jumpkick.plugin.RepositoryRoute;
import java.net.URI;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;

/**
 * A member's repositories ({@link Resolutions#asks}) as a worker's spec carries them, for a step that
 * resolves a tool of its own where no manifest is read (the formatter's jars). A login is no part of
 * a plan: jkd adds it to each request, by the repository's name.
 */
final class RepositoryRows {

    private RepositoryRows() {}

    static List<Object> of(List<RepositorySpec> repositories) {
        List<Object> out = new ArrayList<>();
        for (RepositorySpec r : repositories) {
            out.add(J.obj(
                    "name", r.name(),
                    "url", SafeUri.withoutUserInfo(r.url().toString()),
                    "claims", RepositoryRoute.claimsText(r.claims()),
                    "allowInsecure", r.allowInsecure(),
                    "allowUnverified", r.allowUnverified(),
                    "releases", r.releases(),
                    "snapshots", r.snapshots(),
                    "blocked", r.blocked(),
                    "optional", r.optional(),
                    // Without the manifests: their paths are this machine's, and the rows are in a step's key.
                    "withheld", withheld(r, false),
                    "silent", withheld(r, true)));
        }
        return out;
    }

    static List<RepositorySpec> read(List<Map<String, Object>> rows) {
        List<RepositorySpec> out = new ArrayList<>();
        for (Map<String, Object> r : rows) {
            out.add(new RepositorySpec(
                    J.str(r, "name", ""),
                    URI.create(J.str(r, "url", "")),
                    null,
                    null,
                    RepositoryRoute.parseClaims(J.str(r, "claims")),
                    J.bool(r, "allowInsecure"),
                    J.bool(r, "allowUnverified"),
                    J.bool(r, "releases"),
                    J.bool(r, "snapshots"),
                    J.bool(r, "blocked"),
                    J.bool(r, "optional"),
                    null,
                    withheld(r)));
        }
        return out;
    }

    private static List<String> withheld(RepositorySpec r, boolean silent) {
        return r.withheld().entrySet().stream()
                .filter(e -> e.getValue().silent() == silent)
                .map(e -> e.getKey().name())
                .toList();
    }

    private static Map<Permission, Refusal> withheld(Map<String, Object> row) {
        Map<Permission, Refusal> out = new EnumMap<>(Permission.class);
        for (String k : J.strs(row, "withheld")) out.put(Permission.valueOf(k), Refusal.explicit(""));
        for (String k : J.strs(row, "silent")) out.put(Permission.valueOf(k), new Refusal("", true));
        return out;
    }
}
