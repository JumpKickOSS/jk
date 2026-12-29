// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.plugin.protocol.JUnitUniqueIds;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import org.jspecify.annotations.Nullable;

/** What {@link CaseRun} reads off the unique ids a test JVM reports, once per case of a suite. */
final class CaseIds {

    private CaseIds() {}

    /**
     * The {@code [type:value]} segments of a JUnit unique id, in order: what the pattern {@code
     * \[([^:\]]+):([^\]]*)\]} finds, read without a regex (two per case of a million-case suite,
     * on the thread that reads the test JVM's output: guava's pump spent a third of its time
     * matching it). Every other element is a type, the one after it its value.
     */
    static List<String> segments(String uniqueId) {
        List<String> out = new ArrayList<>(8);
        int n = uniqueId.length();
        int from = 0;
        while (from < n) {
            int open = uniqueId.indexOf('[', from);
            if (open < 0) break;
            int j = open + 1;
            while (j < n && uniqueId.charAt(j) != ':' && uniqueId.charAt(j) != ']') j++;
            if (j == open + 1 || j >= n || uniqueId.charAt(j) != ':') {
                from = open + 1;
                continue;
            }
            int close = uniqueId.indexOf(']', j + 1);
            if (close < 0) {
                from = open + 1;
                continue;
            }
            out.add(uniqueId.substring(open + 1, j));
            out.add(uniqueId.substring(j + 1, close));
            from = close + 1;
        }
        return out;
    }

    /**
     * How a selection runs an invocation of a Jupiter template or factory again: its outermost class
     * and the method, whose every invocation runs (a selection reaches a method, never one of its
     * invocations). For another engine, the method the runner says it {@code selects} the case by,
     * the whole class when that is empty, and nothing for a test in no class. Null for any other node, which the journal selects by its
     * container.
     */
    static @Nullable Map<String, Object> selector(String uniqueId, @Nullable String selects) {
        List<String> found = segments(uniqueId);
        if (selects != null) {
            for (int i = 0; i < found.size(); i += 2) {
                if (found.get(i).equals("engine")) continue;
                // A feature file, say, which no selection of classes reaches: only the whole run does.
                String container = JUnitUniqueIds.percentDecode(found.get(i + 1));
                if (container.indexOf(':') >= 0 || container.indexOf('/') >= 0) return Map.of();
                return J.obj("container", container, "case", selects.isEmpty() ? null : selects);
            }
            return null;
        }
        String top = null;
        String method = null;
        for (int i = 0; i < found.size(); i += 2) {
            switch (found.get(i)) {
                case "class", "class-template" -> top = top == null ? found.get(i + 1) : top;
                case "test-template", "test-factory" -> method = found.get(i + 1);
                default -> {}
            }
        }
        if (top == null || method == null) return null;
        int params = method.indexOf('(');
        String name = params < 0 ? method : method.substring(0, params);
        // What a selection reads as its own (a list's comma, a method's #) names no method: the class whole.
        boolean spelled = name.chars().noneMatch(c -> c == ',' || c == '#' || c == '%' || c == '*');
        return J.obj("container", top, "case", spelled ? name : null);
    }

    /**
     * The titles of the running containers whose id holds no name a person wrote: a Spock feature is
     * {@code [feature:$spock_feature_0_1]}, a feature of Cucumber's JUnit 4 runner the bytes of a
     * Java object in base64, and their tests are reported under the name the author wrote.
     */
    static final class Titles {
        private static final List<String> GENERATED = List.of("]/[feature:$", "]/[test:rO0AB");

        private final Map<String, String> open = new ConcurrentHashMap<>();

        void started(String uniqueId, @Nullable String display) {
            int at = uniqueId.lastIndexOf('/');
            if (display == null || at <= 0) return;
            for (String g : GENERATED) if (uniqueId.startsWith(g, at - 1)) open.put(uniqueId, display);
        }

        void ended(String uniqueId) {
            if (!open.isEmpty()) open.remove(uniqueId);
        }

        /** {@code uniqueId} with such a segment above its last holding the title. */
        String titled(String uniqueId) {
            if (open.isEmpty()) return uniqueId;
            for (String g : GENERATED) {
                int at = uniqueId.indexOf(g);
                int end = at < 0 ? -1 : uniqueId.indexOf(']', at + 1);
                String title = end < 0 ? null : open.get(uniqueId.substring(0, end + 1));
                if (title == null) continue;
                String value = title.replace("%", "%25").replace("[", "%5B").replace("]", "%5D");
                return uniqueId.substring(0, uniqueId.indexOf(':', at) + 1) + value + uniqueId.substring(end);
            }
            return uniqueId;
        }
    }

    /**
     * The unique ids of the open nodes a reported case sits directly under, each removed as it
     * ends: a container ends after every node under it, so nothing asks about it as a parent
     * again, and the set holds the containers open now, not every parent of a million-case suite
     * (guava: 488 MB live mid-run; on a 1.2 GiB lease the host ran out of heap and the step started
     * over).
     */
    static final class Parents {
        private final Set<String> open = ConcurrentHashMap.newKeySet();

        /** A case was reported under {@code parent}. */
        void caseUnder(String parent) {
            open.add(parent);
        }

        /**
         * Node {@code uid} of {@code type} ended ({@code kind} finished or skipped, its {@code
         * status}): whether it is only the container of the cases reported under it ({@link
         * #containerOfCases}); a container is forgotten as a parent.
         */
        boolean ended(String type, String kind, String status, String uid) {
            boolean ofCases = containerOfCases(type, kind, status, uid, open);
            if (!type.equals("TEST")) open.remove(uid);
            return ofCases;
        }

        int size() {
            return open.size();
        }
    }

    /**
     * Whether a finished node that is a test and a container ({@code CONTAINER_AND_TEST}) is only
     * the container of the cases reported under it ({@code parents}): passed, with children.
     */
    static boolean containerOfCases(String type, String kind, String status, String uid, Set<String> parents) {
        return type.contains("TEST")
                && !type.equals("TEST")
                && kind.equals("finished")
                && status.equals("SUCCESSFUL")
                && parents.contains(uid);
    }
}
