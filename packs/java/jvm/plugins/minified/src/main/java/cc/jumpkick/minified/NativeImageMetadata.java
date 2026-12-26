// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.minified;

import static cc.jumpkick.minified.DynamicSurface.Kind.JNI_MEMBER;
import static cc.jumpkick.minified.DynamicSurface.Kind.JNI_TYPE;
import static cc.jumpkick.minified.DynamicSurface.Kind.PROXY_INTERFACE;
import static cc.jumpkick.minified.DynamicSurface.Kind.REFLECTIVE_MEMBER;
import static cc.jumpkick.minified.DynamicSurface.Kind.REFLECTIVE_TYPE;
import static cc.jumpkick.minified.DynamicSurface.Kind.SERIALIZATION_TYPE;

import cc.jumpkick.jsonl.MiniJson;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.function.UnaryOperator;
import org.jspecify.annotations.Nullable;

/**
 * Library-published GraalVM metadata, read into a {@link DynamicSurface}.
 *
 * <p>Libraries ship {@code META-INF/native-image/<group>/<artifact>/} describing their own reflective
 * surface. {@code native-image} finds it on the classpath by itself; R8 ignores it, so the same facts
 * reach it as keep rules.
 *
 * <p>Both schema generations are read: the split files ({@code reflect-config.json}, {@code
 * jni-config.json}, {@code proxy-config.json}, {@code serialization-config.json}) and the unified
 * {@code reachability-metadata.json}. Neither's resources: R8 passes what is no class through.
 */
final class NativeImageMetadata {

    /** File names under {@code META-INF/native-image/**} this reads. */
    static final Set<String> CONFIG_FILES = Set.of(
            "reflect-config.json",
            "jni-config.json",
            "proxy-config.json",
            "serialization-config.json",
            "reachability-metadata.json");

    private NativeImageMetadata() {}

    /** True when {@code entryName} is a metadata file this reads. */
    static boolean isMetadataFile(String entryName) {
        if (!entryName.startsWith("META-INF/native-image/") || entryName.endsWith("/")) return false;
        int slash = entryName.lastIndexOf('/');
        return CONFIG_FILES.contains(entryName.substring(slash + 1));
    }

    /**
     * Parse one metadata file. {@code entryName} selects the schema; {@code origin} is recorded on
     * every entry so a rule can be traced back to the library that asked for it.
     *
     * <p>A malformed file yields an empty surface rather than failing the build: a third party's
     * broken metadata should not stop a user packaging their application.
     */
    static DynamicSurface parse(String entryName, String body, String origin) {
        Object root;
        try {
            root = MiniJson.parseRelaxed(body);
        } catch (RuntimeException e) {
            return DynamicSurface.empty();
        }
        String file = entryName.substring(entryName.lastIndexOf('/') + 1);
        List<DynamicSurface.Entry> out = new ArrayList<>();
        switch (file) {
            case "reflect-config.json" -> reflection(root, origin, REFLECTIVE_TYPE, REFLECTIVE_MEMBER, out);
            case "jni-config.json" -> reflection(root, origin, JNI_TYPE, JNI_MEMBER, out);
            case "serialization-config.json" -> serialization(root, origin, out);
            case "proxy-config.json" -> proxies(root, origin, out);
            case "reachability-metadata.json" -> {
                reflection(MiniJson.list(root, "reflection"), origin, REFLECTIVE_TYPE, REFLECTIVE_MEMBER, out);
                reflection(MiniJson.list(root, "jni"), origin, JNI_TYPE, JNI_MEMBER, out);
                reflection(MiniJson.list(root, "serialization"), origin, SERIALIZATION_TYPE, null, out);
            }
            default -> {}
        }
        return DynamicSurface.empty().merge(new DynamicSurface(out));
    }

    /**
     * {@code [{"name": …, "fields": [{"name": …}], "methods": [{"name": …}]}]}. A type asking only
     * for named members becomes a member entry of {@code memberKind}; anything broader keeps the
     * whole type. A null {@code memberKind} never demotes: serialization registration is per-type in
     * GraalVM's schema, so named members still register the type itself.
     */
    private static void reflection(
            @Nullable Object root,
            String origin,
            DynamicSurface.Kind typeKind,
            DynamicSurface.@Nullable Kind memberKind,
            List<DynamicSurface.Entry> out) {
        if (!(root instanceof List<?> items)) return;
        for (Object item : items) {
            String name = MiniJson.str(item, "name");
            if (name == null) name = MiniJson.str(item, "type");
            if (name == null || name.isBlank()) {
                // Unified-schema proxies are reflection entries with a map-shaped type:
                // {"type": {"proxy": ["a.B", "c.D"]}}.
                addProxy(MiniJson.list(MiniJson.get(item, "type"), "proxy"), origin, out);
                continue;
            }

            Set<String> members = new TreeSet<>();
            for (Object field : MiniJson.list(item, "fields")) addName(field, DynamicSurface::fieldMember, members);
            for (Object method : MiniJson.list(item, "methods")) addName(method, DynamicSurface::methodMember, members);

            boolean wholeType = memberKind == null
                    || members.isEmpty()
                    || isTrue(item, "allDeclaredFields")
                    || isTrue(item, "allDeclaredMethods")
                    || isTrue(item, "allDeclaredConstructors")
                    || isTrue(item, "allPublicMethods")
                    || isTrue(item, "allPublicFields")
                    || isTrue(item, "unsafeAllocated");

            if (memberKind == null) {
                // Serialization mode: the declared deserialization constructor rides along as a
                // tagged member.
                Set<String> extras = new TreeSet<>();
                String ctor = MiniJson.str(item, "customTargetConstructorClass");
                if (ctor != null && !ctor.isBlank()) extras.add(DynamicSurface.customConstructorMember(ctor));
                out.add(new DynamicSurface.Entry(typeKind, name, extras, origin));
                continue;
            }
            out.add(
                    wholeType
                            ? DynamicSurface.Entry.type(typeKind, name, origin)
                            : new DynamicSurface.Entry(memberKind, name, members, origin));
        }
    }

    /**
     * Two serialization-config generations: the legacy flat array of {@code {"name": …}}, and the
     * newer agent wrapper {@code {"types": […], "lambdaCapturingTypes": […], "proxies": […]}}.
     * Wrapper proxies are arrays of interface names, read as proxy entries.
     */
    private static void serialization(@Nullable Object root, String origin, List<DynamicSurface.Entry> out) {
        if (root instanceof Map<?, ?>) {
            reflection(MiniJson.list(root, "types"), origin, SERIALIZATION_TYPE, null, out);
            reflection(MiniJson.list(root, "lambdaCapturingTypes"), origin, SERIALIZATION_TYPE, null, out);
            proxies(MiniJson.list(root, "proxies"), origin, out);
            return;
        }
        reflection(root, origin, SERIALIZATION_TYPE, null, out);
    }

    /**
     * {@code [{"interfaces": ["a.B", "c.D"]}]} — each proxy declaration is one entry carrying its
     * whole ordered interface list. The serialization-config wrapper writes each proxy
     * as a bare interface-name array instead; both shapes are read.
     */
    private static void proxies(@Nullable Object root, String origin, List<DynamicSurface.Entry> out) {
        if (!(root instanceof List<?> items)) return;
        for (Object item : items) {
            addProxy(item instanceof List<?> bare ? bare : MiniJson.list(item, "interfaces"), origin, out);
        }
    }

    /** One PROXY_INTERFACE entry named by the ordered, comma-joined interface list. */
    private static void addProxy(List<?> interfaces, String origin, List<DynamicSurface.Entry> out) {
        List<String> names = new ArrayList<>();
        for (Object iface : interfaces) {
            if (iface instanceof String s && !s.isBlank()) names.add(s);
        }
        if (!names.isEmpty()) {
            out.add(DynamicSurface.Entry.type(PROXY_INTERFACE, String.join(",", names), origin));
        }
    }

    private static void addName(@Nullable Object member, UnaryOperator<String> tag, Set<String> sink) {
        String name = MiniJson.str(member, "name");
        if (name != null && !name.isBlank()) sink.add(tag.apply(name));
    }

    private static boolean isTrue(@Nullable Object holder, String key) {
        return holder instanceof Map<?, ?> map && Boolean.TRUE.equals(map.get(key));
    }
}
