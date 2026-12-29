// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.MemberFolders;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.layout.FixtureRoots;
import cc.jumpkick.layout.ResourceFilter;
import cc.jumpkick.model.BuildBlock;
import java.nio.file.Files;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * The resources a compile copies below its classes, as jk lays them out: the layout's resource
 * root, {@code [java.resources] dirs}, and {@code [java.resources] filtered} roots expanded with jk's own
 * {@link ResourceFilter} (the values {@code ResourceFilter.values} names: {@code project.version}
 * and the rest, then {@code [java.resources.properties]}); for the main classes also a plugin's
 * {@code jk-plugin.toml} at the module root, which jk copies to the root of the classes. The test
 * classes take {@code test-dirs} and {@code test-filtered}.
 *
 * @param roots module-relative roots, in copy order
 * @param filtered which of {@code roots} are expanded
 * @param rootFiles module-root files copied to the root of the classes
 * @param fromClasses compiled files copied below the classes under other names ({@code [java.resources]
 *     from-classes}; the main classes only)
 * @param written the text of files the plan spells itself, by their path below the classes ({@link
 *     BuildInfoFiles}; the main classes only)
 */
record Resources(
        List<String> roots,
        List<String> filtered,
        List<String> rootFiles,
        Map<String, String> values,
        List<String> delimiters,
        List<BuildBlock.ClassResource> fromClasses,
        Map<String, String> written) {

    static Resources main(Members.Member m, Planner.Layout l, Map<String, String> written) {
        BuildBlock.Resources r = m.build().build().resources();
        // A plugin's manifest at the module root; jk's jar carries it at its root.
        List<String> rootFiles = Files.isRegularFile(m.dir().resolve(ManifestNames.PLUGIN_MANIFEST))
                ? List.of(ManifestNames.PLUGIN_MANIFEST)
                : List.of();
        // A carried plugin's resource roots (Grails's grails-app/conf, i18n, views) after the module's own.
        List<String> plugged = PluginRoots.of(m, true);
        List<String> dirs = r.dirs();
        if (!plugged.isEmpty()) {
            dirs = new ArrayList<>(dirs);
            dirs.addAll(plugged);
        }
        return of(m, l.mainResources(), dirs, r.filtered(), rootFiles, r.fromClasses(), written);
    }

    static Resources test(Members.Member m, Planner.Layout l) {
        BuildBlock.Resources r = m.build().build().resources();
        return of(m, l.testResources(), r.testDirs(), r.testFiltered(), List.of(), List.of(), Map.of());
    }

    /** The test fixtures' resources, copied as they are. */
    static Resources fixtures(FixtureRoots roots) {
        return new Resources(
                List.of(roots.resources()), List.of(), List.of(), Map.of(), List.of(), List.of(), Map.of());
    }

    private static Resources of(
            Members.Member m,
            String layoutRoot,
            List<String> dirs,
            List<String> filtered,
            List<String> rootFiles,
            List<BuildBlock.ClassResource> fromClasses,
            Map<String, String> written) {
        List<String> roots = new ArrayList<>();
        // The layout's own folder may be another member's: a member at test holds test/resources.
        if (!filtered.contains(layoutRoot)
                && !MemberFolders.holds(m.dir(), m.dir().resolve(layoutRoot))) roots.add(layoutRoot);
        for (String d : dirs) if (!filtered.contains(d) && !roots.contains(d)) roots.add(clean(d));
        List<String> f = new ArrayList<>();
        for (String d : filtered) {
            roots.add(clean(d));
            f.add(clean(d));
        }
        Map<String, String> values = f.isEmpty() ? Map.of() : new LinkedHashMap<>(ResourceFilter.values(m.build()));
        return new Resources(
                roots,
                f,
                rootFiles,
                values,
                f.isEmpty() ? List.of() : m.build().build().resources().delimiters(),
                fromClasses,
                written);
    }

    private static String clean(String rel) {
        String r = rel.replace('\\', '/');
        while (r.endsWith("/")) r = r.substring(0, r.length() - 1);
        return r;
    }

    void addInputs(List<Object> ins) {
        for (String root : roots) ins.add(J.obj("role", "resource", "glob", root + "/**"));
        for (String f : rootFiles) ins.add(J.obj("role", "resource", "glob", f));
    }

    /** The worker spec's resource fields, added to {@code spec}. */
    Map<String, Object> into(Map<String, Object> spec) {
        spec.put("resourceRoots", new ArrayList<Object>(roots));
        if (!filtered.isEmpty()) {
            spec.put("filteredRoots", new ArrayList<Object>(filtered));
            spec.put("filterValues", new LinkedHashMap<String, Object>(values));
            spec.put("filterDelimiters", new ArrayList<Object>(delimiters));
        }
        if (!rootFiles.isEmpty()) spec.put("rootFiles", new ArrayList<Object>(rootFiles));
        if (!fromClasses.isEmpty()) spec.put("classResources", classResources());
        if (!written.isEmpty()) spec.put("writtenFiles", new LinkedHashMap<String, Object>(written));
        return spec;
    }

    /** What the compile's key reads of the layout: the expansion values change the output, the roots where it lands. */
    String keyText() {
        return MiniJson.write(J.obj(
                "roots",
                new ArrayList<Object>(roots),
                "filtered",
                new ArrayList<Object>(filtered),
                "rootFiles",
                new ArrayList<Object>(rootFiles),
                "values",
                new LinkedHashMap<String, Object>(values),
                "delimiters",
                new ArrayList<Object>(delimiters),
                "fromClasses",
                fromClasses.isEmpty() ? null : classResources(),
                "written",
                written.isEmpty() ? null : new LinkedHashMap<String, Object>(written)));
    }

    private List<Object> classResources() {
        List<Object> out = new ArrayList<>();
        for (BuildBlock.ClassResource c : fromClasses) out.add(J.obj("from", c.from(), "to", c.to()));
        return out;
    }
}
