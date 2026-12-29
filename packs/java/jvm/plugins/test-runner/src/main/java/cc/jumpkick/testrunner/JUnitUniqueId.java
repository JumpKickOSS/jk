// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import cc.jumpkick.plugin.protocol.JUnitUniqueIds;
import java.util.Map;

/**
 * Parsed JUnit Platform {@code UniqueId} segments. Jupiter (and other engines) build the opaque
 * {@code [engine:…][class:…][method:…]} string; we only split it for the wire — we do not invent
 * identity. Vintage's {@code [runner:…]/[test:…]} form is read by the shared walk. {@code UniqueId.parse} is the decoder of record; a malformed id falls back to the
 * shared string walk in {@link JUnitUniqueIds}, the same one the engine applies on its side of the
 * fork.
 */
final class JUnitUniqueId {

    final String uniqueId;
    final String testEngine;
    final String testClass;
    final String testMethod;

    private JUnitUniqueId(String uniqueId, String testEngine, String testClass, String testMethod) {
        this.uniqueId = uniqueId == null ? "" : uniqueId;
        this.testEngine = testEngine == null ? "" : testEngine;
        this.testClass = testClass == null ? "" : testClass;
        this.testMethod = testMethod == null ? "" : testMethod;
    }

    /** How every id of the Vintage engine starts. */
    static final String VINTAGE = "[engine:junit-vintage]";

    static JUnitUniqueId parse(String uniqueId) {
        if (uniqueId == null || uniqueId.isBlank()) {
            return new JUnitUniqueId("", "", "", "");
        }
        if (uniqueId.startsWith(VINTAGE)) {
            // Vintage names no class or method segment the platform parse would split: the shared
            // walk reads its [runner:…]/[test:…] grammar either way, so the parse is skipped.
            return new JUnitUniqueId(
                    uniqueId, "junit-vintage", JUnitUniqueIds.classOf(uniqueId), JUnitUniqueIds.methodOf(uniqueId));
        }
        try {
            return fromPlatform(org.junit.platform.engine.UniqueId.parse(uniqueId), uniqueId);
        } catch (RuntimeException ignored) {
            // Malformed id — fall back to the shared bracket walk (still percent-decodes values).
        }
        return new JUnitUniqueId(
                uniqueId,
                JUnitUniqueIds.engineOf(uniqueId),
                JUnitUniqueIds.classOf(uniqueId),
                JUnitUniqueIds.methodOf(uniqueId));
    }

    /**
     * JUnit Platform percent-encodes {@code [ ] / %} in the unique-id string
     * ({@code int[]} → {@code int%5B%5D}). {@link org.junit.platform.engine.UniqueId#parse}
     * is the decoder of record.
     */
    private static JUnitUniqueId fromPlatform(org.junit.platform.engine.UniqueId uid, String raw) {
        String engine = "";
        String cls = "";
        String method = "";
        String template = "";
        // Invocation-ish segments compose in order — nested @TestFactory containers each carry an
        // index, and dropping the container index makes sibling dynamic tests with the same leaf
        // index (#1/#2 vs #3/#2) label identically.
        StringBuilder invocation = new StringBuilder();
        for (org.junit.platform.engine.UniqueId.Segment s : uid.getSegments()) {
            switch (s.getType()) {
                case "engine" -> engine = s.getValue();
                case "class" -> cls = s.getValue();
                case "nested-class" -> cls = cls.isEmpty() ? s.getValue() : cls + "$" + s.getValue();
                case "method" -> method = s.getValue();
                case "test-template" -> template = s.getValue();
                case "test-factory" -> {
                    if (template.isEmpty()) template = s.getValue();
                }
                case "test-template-invocation", "test-factory-invocation", "dynamic-container", "dynamic-test" -> {
                    if (invocation.length() > 0) invocation.append('/');
                    invocation.append(s.getValue());
                }
                default -> {}
            }
        }
        if (method.isEmpty()) {
            method = template;
            if (!method.isEmpty() && invocation.length() > 0) method = method + "[" + invocation + "]";
        }
        // Vintage names the class in [runner:…] and the method in a [test:method(class)] display
        // name; the shared walk owns that grammar, so both sides of the fork read it one way.
        if (cls.isEmpty()) cls = JUnitUniqueIds.classOf(raw);
        if (method.isEmpty()) method = JUnitUniqueIds.methodOf(raw);
        return new JUnitUniqueId(raw, engine, cls, method);
    }

    /** How the base64 of a serialized Java object starts. */
    private static final String SERIALIZED = "/[test:rO0AB";

    /** TestNG's call of a method with one row, by its number. */
    private static final String ROW = "/[invoc:";

    /**
     * Whether the id ends in no name at all: Vintage writes a JUnit 4 description's id that is an
     * object as its bytes (Cucumber's runner numbers its scenarios so), TestNG's engine a row's number,
     * and only the title says it.
     */
    boolean nameless() {
        int last = uniqueId.lastIndexOf('/');
        return last > 0 && (uniqueId.startsWith(SERIALIZED, last) || uniqueId.startsWith(ROW, last));
    }

    /** Put identity fields on a payload map (no display name — callers own presentation). */
    void putIdentity(Map<String, Object> payload) {
        if (!uniqueId.isEmpty()) payload.put("uniqueId", uniqueId);
        if (!testEngine.isEmpty()) payload.put("testEngine", testEngine);
        if (!testClass.isEmpty()) payload.put("testClass", testClass);
        if (!testMethod.isEmpty()) payload.put("testMethod", testMethod);
    }
}
