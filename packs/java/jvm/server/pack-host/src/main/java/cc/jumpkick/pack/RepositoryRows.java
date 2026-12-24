// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.plugin.RepositoryRoute;
import java.net.URI;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.stream.Collectors;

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
                    "url", GuardPins.withoutUserInfo(r.url()),
                    "claims", RepositoryRoute.claimsText(r.claims()),
                    "allowInsecure", r.allowInsecure(),
                    "allowUnverified", r.allowUnverified(),
                    "releases", r.releases(),
                    "snapshots", r.snapshots(),
                    "blocked", r.blocked(),
                    "optional", r.optional(),
                    // Without the manifests: their paths are this machine's, and the rows are in a step's key.
                    "withheld", r.withheld().keySet().stream().map(Enum::name).toList()));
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
                    J.strs(r, "withheld").stream()
                            .collect(Collectors.toMap(RepositorySpec.Permission::valueOf, k -> ""))));
        }
        return out;
    }
}
