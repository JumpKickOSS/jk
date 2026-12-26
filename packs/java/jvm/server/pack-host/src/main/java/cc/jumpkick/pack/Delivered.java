// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.util.List;
import java.util.Map;

/**
 * The actions a verb exists for, marked in its plan ({@code Action.delivers}): the image of {@code
 * jk image}, the executable of {@code jk native}, the bundle of {@code jk assemble}, the javadoc
 * jar of {@code jk docs}, the install and the publish of theirs. jkd refuses such a verb's job when
 * no member it was asked for has one.
 */
final class Delivered {

    private Delivered() {}

    /** By verb, the actions that are its own, as their ids end. */
    private static final Map<String, List<String>> OWN = Map.of(
            "image", List.of(":java:image"),
            "native", List.of(":java:native"),
            "assemble", List.of(":java:assemble", ":java:minified"),
            "docs", List.of(":java:javadoc"),
            "install", List.of(":java:install"),
            "publish", List.of(":java:publish"));

    /** Marks the actions of {@code verb}'s plan that are its own. */
    static void mark(String verb, List<Object> actions) {
        List<String> own = OWN.getOrDefault(verb, List.of());
        for (Map<String, Object> a : J.maps(J.obj("actions", actions), "actions")) {
            String id = J.str(a, "id", "");
            if (own.stream().anyMatch(id::endsWith)) a.put("delivers", true);
        }
    }
}
