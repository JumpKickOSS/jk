// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import java.util.ArrayList;
import java.util.List;
import java.util.Objects;

/**
 * Exclusive Maven {@code groupId} → repository bindings. When any repository claims a group, only
 * the claiming ones are asked for its versions, POMs and files: the others never see the coordinate
 * (dependency-confusion defense). A claim made at a lower {@link Claim#rank} outranks the others: a
 * group claimed at several ranks is asked only of the repositories that claim it at the lowest.
 *
 * <p>Pattern syntax (data-only, no regex):
 *
 * <ul>
 * <li>{@code com.acme} — exact group match
 * <li>{@code com.acme.*} — every group under {@code com.acme} ({@code com.acme.foo}, …), not it
 * <li>{@code *} — all groups (unusual; still exclusive to that repository for everything)
 * </ul>
 */
public final class GroupClaims {

    /** The rank of a claim jk's built-in repositories make: any claim a person writes outranks it. */
    public static final int BUILT_IN = 1_000;

    /**
     * One claim: the groups {@code pattern} matches, at {@code rank} (0 the strongest: the
     * workspace root's, a lone project's, the user's own configuration's).
     */
    public record Claim(String pattern, int rank) {
        public Claim {
            Objects.requireNonNull(pattern, "pattern");
        }

        public static List<Claim> of(List<String> patterns, int rank) {
            return patterns.stream().map(p -> new Claim(p, rank)).toList();
        }

        /** The claim as one word, {@code <rank>:<pattern>}, which {@link #parse} reads back. */
        public String text() {
            return rank + ":" + pattern;
        }

        public static Claim parse(String text) {
            int colon = text.indexOf(':');
            if (colon <= 0) throw new IllegalArgumentException("not a group claim: " + text);
            return new Claim(text.substring(colon + 1), Integer.parseInt(text.substring(0, colon)));
        }
    }

    private GroupClaims() {}

    /**
     * Indices into {@code claimsPerRepo} of the repositories {@code groupId} is asked of: those that
     * claim it at the strongest rank anyone claims it at. Empty when no repository claims the
     * group (the caller uses the full list).
     */
    public static List<Integer> claimants(List<List<Claim>> claimsPerRepo, String groupId) {
        Objects.requireNonNull(claimsPerRepo, "claimsPerRepo");
        Objects.requireNonNull(groupId, "groupId");
        List<Integer> out = new ArrayList<>();
        int strongest = Integer.MAX_VALUE;
        for (int i = 0; i < claimsPerRepo.size(); i++) {
            int rank = Integer.MAX_VALUE;
            for (Claim c : claimsPerRepo.get(i)) {
                if (matches(c.pattern(), groupId)) rank = Math.min(rank, c.rank());
            }
            if (rank == Integer.MAX_VALUE || rank > strongest) continue;
            if (rank < strongest) out.clear();
            strongest = rank;
            out.add(i);
        }
        return out;
    }

    /**
     * The groups {@code resource}, a path of Maven's layout, may be of: {@code g/a/v/file} for an
     * artifact's file, {@code g/a/maven-metadata.xml}, {@code g/a/v/maven-metadata.xml} or a plugin
     * group's {@code g/maven-metadata.xml} for a version list, whose path does not say which it is.
     */
    public static List<String> groupsOf(String resource) {
        String path = resource.startsWith("/") ? resource.substring(1) : resource;
        String[] parts = path.split("/");
        List<String> out = new ArrayList<>();
        boolean list = parts[parts.length - 1].startsWith("maven-metadata");
        for (int less = list ? 1 : 3; less <= 3; less++) {
            if (parts.length > less) out.add(String.join(".", List.of(parts).subList(0, parts.length - less)));
        }
        return out;
    }

    /**
     * {@code true} if {@code pattern} claims {@code groupId}. {@code x.*} claims subgroups ONLY —
     * never the bare group {@code x}; claim both with the pair {@code ["x", "x.*"]} (as the
     * built-in lists do). The old bare-inclusive wildcard made it impossible to bind subgroups
     * without also capturing the bare group, and Google's Android Maven exclusively captured
     * {@code com.google.android:annotations} (Central-only) that way, silently dropping
     * grpc-netty-shaded's closure from locks.
     */
    public static boolean matches(String pattern, String groupId) {
        if (pattern == null || pattern.isBlank() || groupId == null || groupId.isBlank()) return false;
        String p = pattern.trim();
        if (p.equals("*")) return true;
        if (p.endsWith(".*")) {
            String prefix = p.substring(0, p.length() - 2);
            if (prefix.isEmpty()) return true;
            return groupId.startsWith(prefix + ".");
        }
        return groupId.equals(p);
    }
}
