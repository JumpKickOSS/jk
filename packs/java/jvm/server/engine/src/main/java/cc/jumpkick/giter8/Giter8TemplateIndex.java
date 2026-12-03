// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.giter8;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.JkTemplatesConfig;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.scaffold.NewProjectStep;
import cc.jumpkick.templates.OfficialTemplatesFreshen;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Optional;
import java.util.TreeSet;
import java.util.concurrent.TimeUnit;
import org.jspecify.annotations.Nullable;

/**
 * Unified template picker and resolver. Scans template trees that carry {@code .jk-template.toml},
 * laid out as {@link TemplateLayout} says. Disk wins on id collision, then plugin jars, then the templates
 * jk ships ({@link ShippedTemplates}).
 */
public final class Giter8TemplateIndex {

    private static final List<String> LANGS = List.copyOf(NewProjectStep.LANGS);

    private Giter8TemplateIndex() {}

    /**
     * Short-TTL memo of the assembled index: MCP {@code templates} and every {@code jk new}
     * resolution re-scanned all disk roots and plugin jars per call — a cold-cache scaffold ran
     * up to three full scans. Five seconds bounds staleness for concurrent edits;
     * {@link #invalidate()} drops it eagerly after a catalog freshen.
     */
    private static volatile @Nullable PickerMemo PICKER_MEMO;

    private static final long PICKER_TTL_NANOS = TimeUnit.SECONDS.toNanos(5);

    private record PickerMemo(List<Path> roots, long atNanos, List<TemplateSpec> specs) {}

    /** Drop the index memo — a freshen just changed what the cache roots hold. */
    public static void invalidate() {
        PICKER_MEMO = null;
    }

    /**
     * Disk always wins on id collision — {@code putIfAbsent} in root order ($JK_TEMPLATES,
     * {@link JkDirs#templates()}, dogfood), plugin-bundled rows next, jk's shipped rows last. One
     * uniform local-wins rule: a user's copy of {@code java/spring-boot/hello} overrides the
     * plugin's bundled one, and a catalogue clone's {@code java/app} the shipped one.
     * The returned list is sorted by id ({@link TemplateSpec#idOf}) so every surface — CLI picker,
     * HTTP, MCP, web — lists templates in the same order on every filesystem.
     */
    public static List<TemplateSpec> picker(List<Path> roots) {
        List<Path> key = roots == null ? List.of() : List.copyOf(roots);
        PickerMemo memo = PICKER_MEMO;
        long now = Clock.SYSTEM.nanos();
        if (memo != null && memo.roots().equals(key) && now - memo.atNanos() < PICKER_TTL_NANOS) {
            return memo.specs();
        }
        Map<String, TemplateSpec> byId = new LinkedHashMap<>();
        for (Path root : key) {
            if (root == null) continue;
            scanRoot(root.toAbsolutePath().normalize(), byId, TemplateSpec.SOURCE_CATALOG);
        }
        for (TemplateSpec p : PluginTemplates.list()) {
            byId.putIfAbsent(p.id(), p);
        }
        for (TemplateSpec s : ShippedTemplates.list()) {
            byId.putIfAbsent(s.id(), s);
        }
        List<TemplateSpec> specs = byId.values().stream()
                .sorted(Comparator.comparing(TemplateSpec::id))
                .toList();
        PICKER_MEMO = new PickerMemo(key, now, specs);
        return specs;
    }

    /**
     * Resolve {@code ref} to a spec in {@code picker(roots)}.
     *
     * <ul>
     *   <li>{@code lang/framework/name} — exact
     *   <li>{@code lang/name} — the template of that language with no framework, else its one
     *       framework template of that name
     *   <li>{@code framework/name} — requested lang first, then java → kotlin → groovy → scala
     *   <li>bare {@code name} — the template with no framework first, then any framework; requested lang only
     *       when set, else the first of java → kotlin → groovy → scala that has it
     * </ul>
     *
     * @throws IllegalArgumentException when {@code ref} names a framework rather than a template
     */
    public static Optional<TemplateSpec> resolve(@Nullable String ref, @Nullable String lang, List<Path> roots) {
        if (ref == null || ref.isBlank()) return Optional.empty();
        String r = ref.strip();
        if (r.contains("\\") || r.startsWith(".") || r.startsWith("/")) return Optional.empty();
        List<TemplateSpec> all = picker(roots);
        Map<String, TemplateSpec> byId = new LinkedHashMap<>();
        for (TemplateSpec s : all) byId.put(s.id(), s);

        String[] parts = r.split("/");
        if (parts.length == 3) {
            return Optional.ofNullable(byId.get(TemplateSpec.idOf(parts[0], parts[1], parts[2])));
        }
        if (parts.length == 2) {
            String first = parts[0].toLowerCase(Locale.ROOT);
            String name = parts[1].toLowerCase(Locale.ROOT);
            if (!JkTemplateToml.isKebab(first) || !JkTemplateToml.isKebab(name)) return Optional.empty();
            // A framework is never named after a language, so a language here is lang/name.
            if (JkTemplateToml.isLang(first)) return byName(all, byId, first, name);
            return walkLangs(byId, lang, first, name);
        }
        if (parts.length != 1) return Optional.empty();
        String name = parts[0].toLowerCase(Locale.ROOT);
        if (!JkTemplateToml.isKebab(name)) return Optional.empty();
        return byName(all, byId, lang, name);
    }

    /**
     * A bare template name, in {@code lang} when set: the one with no framework first, else the one
     * framework template of that name.
     */
    private static Optional<TemplateSpec> byName(
            List<TemplateSpec> all, Map<String, TemplateSpec> byId, @Nullable String lang, String name) {
        Optional<TemplateSpec> none = lang == null || lang.isBlank()
                ? walkLangs(byId, null, TemplateSpec.FRAMEWORK_NONE, name)
                : Optional.ofNullable(byId.get(TemplateSpec.idOf(lang, TemplateSpec.FRAMEWORK_NONE, name)));
        if (none.isPresent()) return none;
        List<String> under = templatesUnderFramework(all, name);
        if (!under.isEmpty()) {
            throw new IllegalArgumentException(name
                    + " is a framework; pick a template: "
                    + String.join(", ", under)
                    + " (e.g. "
                    + name
                    + "/"
                    + under.getFirst()
                    + ")");
        }
        // Bare name under frameworks: the requested lang, else the first of java → kotlin → groovy → scala
        // that has it; several frameworks within that one language is ambiguous.
        List<String> order = new ArrayList<>();
        if (lang != null && !lang.isBlank()) order.add(lang.strip().toLowerCase(Locale.ROOT));
        else order.addAll(LANGS);
        List<TemplateSpec> named = new ArrayList<>();
        for (String l : order) {
            for (TemplateSpec s : all) {
                if (s.name().equals(name) && s.language().equals(l)) named.add(s);
            }
            if (!named.isEmpty()) break;
        }
        if (named.size() == 1) return Optional.of(named.getFirst());
        if (named.size() > 1) {
            TreeSet<String> ids = new TreeSet<>();
            for (TemplateSpec s : named) ids.add(s.id());
            throw new IllegalArgumentException(name + " is ambiguous; pick one of: " + String.join(", ", ids));
        }
        return Optional.empty();
    }

    static Optional<TemplateSpec> walkLangs(
            Map<String, TemplateSpec> byId, @Nullable String requested, String framework, String name) {
        List<String> order = new ArrayList<>();
        if (requested != null && !requested.isBlank()) {
            order.add(requested.strip().toLowerCase(Locale.ROOT));
        }
        for (String l : LANGS) {
            if (!order.contains(l)) order.add(l);
        }
        for (String l : order) {
            TemplateSpec hit = byId.get(TemplateSpec.idOf(l, framework, name));
            if (hit != null) return Optional.of(hit);
        }
        return Optional.empty();
    }

    static List<String> templatesUnderFramework(List<TemplateSpec> all, String framework) {
        TreeSet<String> names = new TreeSet<>();
        for (TemplateSpec s : all) {
            if (s.framework().equals(framework)) names.add(s.name());
        }
        return List.copyOf(names);
    }

    public static List<Path> defaultSearchRoots(List<Path> extras) {
        List<Path> roots = new ArrayList<>();
        String env = BuildEnv.get("JK_TEMPLATES");
        if (env != null && !env.isBlank()) roots.add(Path.of(env));
        roots.add(JkDirs.templates());
        if (extras != null) {
            for (Path p : extras) {
                if (p != null) roots.add(p);
            }
        }
        return roots;
    }

    static void scanRoot(Path root, Map<String, TemplateSpec> byId, String source) {
        if (!Files.isDirectory(root)) return;
        if (scanCatalogLayout(root, byId, source)) return;
        try {
            String retired = retiredClone();
            for (Path child : PathUtil.childDirectories(root)) {
                String fileName = child.getFileName().toString();
                if (fileName.startsWith(".")) continue;
                if (fileName.equals(retired)) continue;
                // Every child gets scanned (depth-capped): the templates cache holds one clone
                // per configured source, and non-GitHub source URLs produce cache keys a
                // name-allowlist would skip — [templates.sources] catalogs must be visible.
                scanNested(child, byId, source, 0);
            }
        } catch (IOException ignored) {
            // best-effort
        }
    }

    /**
     * The store directory of the catalogue the Java-only jk cloned by default, which an earlier
     * release may have left there: passed over, since its templates now ship with the pack and a
     * stale copy would win over them, unless {@code [templates] official} names it again. Null when
     * it is configured.
     */
    private static @Nullable String retiredClone() {
        if (JkTemplatesConfig.RETIRED_OFFICIAL.equals(
                JkTemplatesConfig.resolve().officialUrl())) return null;
        return OfficialTemplatesFreshen.retiredCloneKey();
    }

    private static void scanNested(Path dir, Map<String, TemplateSpec> byId, String source, int depth) {
        if (depth > 4 || !Files.isDirectory(dir)) return;
        if (scanCatalogLayout(dir, byId, source)) return;
        try {
            for (Path child : PathUtil.childDirectories(dir)) {
                String name = child.getFileName().toString();
                if (name.startsWith(".")) continue;
                scanNested(child, byId, source, depth + 1);
            }
        } catch (IOException ignored) {
            // best-effort
        }
    }

    /** @return true when {@code dir} itself is a catalog root ({@link TemplateLayout}) */
    static boolean scanCatalogLayout(Path dir, Map<String, TemplateSpec> byId, String source) {
        boolean[] any = {false};
        try {
            TemplateLayout.scan(dir, (lang, framework, tmpl) -> {
                TemplateSpec spec = specFromDisk(lang, framework, tmpl, source);
                if (spec != null) {
                    byId.putIfAbsent(spec.id(), spec);
                    any[0] = true;
                }
            });
        } catch (IOException ignored) {
            // best-effort
        }
        return any[0];
    }

    static @Nullable TemplateSpec specFromDisk(String lang, String framework, Path tmpl, String source) {
        if (!Files.isDirectory(tmpl)) return null;
        String name = JkTemplateToml.nameFromDir(tmpl.getFileName().toString());
        if (name == null) return null;
        Optional<JkTemplateToml.Meta> meta = JkTemplateToml.loadOrRefuse(tmpl);
        if (meta.isEmpty()) return null;
        if (JkTemplateToml.matching(meta.get(), lang, framework, name).isEmpty()) return null;
        JkTemplateToml.Meta m = meta.get();
        String src = source;
        if (TemplateSpec.SOURCE_CATALOG.equals(source) && isLocalRoot(tmpl)) src = TemplateSpec.SOURCE_LOCAL;
        return new TemplateSpec(
                TemplateSpec.idOf(lang, framework, name),
                name,
                lang,
                framework,
                m.description(),
                m.layouts(),
                src,
                null,
                tmpl.toAbsolutePath().normalize());
    }

    private static boolean isLocalRoot(Path tmpl) {
        String env = BuildEnv.get("JK_TEMPLATES");
        if (env != null && !env.isBlank()) {
            Path envRoot = Path.of(env).toAbsolutePath().normalize();
            if (tmpl.startsWith(envRoot)) return true;
        }
        Path storeTemplates = JkDirs.templates().toAbsolutePath().normalize();
        Path abs = tmpl.toAbsolutePath().normalize();
        if (!abs.startsWith(storeTemplates)) return false;
        Path rel = storeTemplates.relativize(abs);
        return rel.getNameCount() > 0 && LANGS.contains(rel.getName(0).toString());
    }

    public static boolean isTemplateRoot(Path p) {
        if (p == null || !Files.isDirectory(p)) return false;
        return Files.isRegularFile(p.resolve(JkTemplateToml.FILE_NAME));
    }

    public static List<Path> searchRoots(Path... hints) {
        List<Path> extras = new ArrayList<>();
        if (hints != null) {
            for (Path h : hints) {
                if (h != null) collectDogfood(h, extras);
            }
        }
        String userDir = System.getProperty("user.dir");
        if (userDir != null && !userDir.isBlank()) collectDogfood(Path.of(userDir), extras);
        try {
            var loc = Giter8TemplateIndex.class.getProtectionDomain().getCodeSource();
            if (loc != null && loc.getLocation() != null) {
                Path code = Path.of(loc.getLocation().toURI());
                if (Files.isRegularFile(code)) code = code.getParent();
                if (code != null) collectDogfood(code, extras);
            }
        } catch (Exception e) {
            // best-effort
            Log.debug("searchRoots: best-effort", e);
        }
        return defaultSearchRoots(extras);
    }

    private static void collectDogfood(Path start, List<Path> extras) {
        Path walk = start.toAbsolutePath().normalize();
        if (Files.isRegularFile(walk)) walk = walk.getParent();
        for (int i = 0; i < 10 && walk != null; i++) {
            Path dogfood = walk.resolve("templates");
            if (Files.isDirectory(dogfood) && !extras.contains(dogfood)) {
                extras.add(dogfood);
            }
            walk = walk.getParent();
        }
    }
}
