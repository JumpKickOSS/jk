// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.CycloneDxSbom;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.OutputDirs;
import cc.jumpkick.host.SlsaProvenance;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.plugin.publish.GpgSigner;
import cc.jumpkick.plugin.publish.MavenPublisher;
import cc.jumpkick.plugin.publish.Sbom;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.jspecify.annotations.Nullable;

/**
 * What {@code jk publish} ships beside the jar as evidence, as jk's {@code Publisher} does under
 * {@code [publish] sbom} and {@code provenance} (both on unless turned off): the runtime closure's
 * bill of materials as CycloneDX and SPDX ({@code -cyclonedx.json}, {@code -spdx.json}, jk's
 * {@link Sbom} over {@link CycloneDxSbom#closure}), rendered here from the member's model and lock
 * into two write actions; and a SLSA provenance statement over the jar ({@link SlsaProvenance}),
 * made in the publish op once the jar's digest is known, in a DSSE envelope signed by the publish
 * key ({@code .intoto.jsonl}) or bare ({@code .intoto.json}) without one.
 */
final class ShipEvidence {

    private ShipEvidence() {}

    /**
     * Plans the SBOM writes (their outputs become {@code ship} inputs) and answers the publish
     * spec's {@code provenance} part (null when the manifest turns provenance off).
     */
    static @Nullable Map<String, Object> plan(
            Shipping.Context c, boolean sbom, boolean provenance, List<Object> out, List<Object> ship, String stem) {
        Members.Member m = c.m();
        if (!sbom && !provenance) return null;
        CycloneDxSbom.Closure closure = CycloneDxSbom.closure(c.r().lock(), m.build(), m.dir());
        String prefix = Planner.prefix(m);
        if (sbom) {
            write(
                    out,
                    ship,
                    c,
                    prefix + "java:sbom-cdx",
                    "sbom-cdx",
                    stem + ".cdx.json",
                    new String(Sbom.cyclonedx(m.build(), closure), StandardCharsets.UTF_8));
            write(
                    out,
                    ship,
                    c,
                    prefix + "java:sbom-spdx",
                    "sbom-spdx",
                    stem + ".spdx.json",
                    new String(Sbom.spdx(m.build(), closure), StandardCharsets.UTF_8));
        }
        if (!provenance) return null;
        List<Object> deps = new ArrayList<>();
        for (CycloneDxSbom.Component comp : closure.components())
            deps.add(J.obj("purl", comp.purl(), "sha256", comp.sha256()));
        String jdk = m.build().project().jdk();
        return J.obj(
                "group",
                m.group(),
                "artifact",
                m.name(),
                "version",
                m.version(),
                "jdk",
                jdk == null ? "" : jdk,
                "dependencies",
                deps);
    }

    /** Plans the writing of {@code text} to {@code sbom/<file>}, and its output as an input of {@code role}. */
    static void write(
            List<Object> out, List<Object> ship, Shipping.Context c, String id, String role, String file, String text) {
        out.add(J.obj(
                "id", id,
                "member", c.m().id(),
                "kind", Shipping.KIND_PACKAGE,
                "label", role,
                "stage", "package",
                "inputs", J.list(),
                "outputs", J.list(J.obj("name", "file", "path", "sbom/" + file, "kind", "file")),
                "key", Planner.key(c.code(), "op", "write", "text", Hashing.sha256Hex(text)),
                "run", Quality.worker(J.obj("op", "write", "text", text))));
        ship.add(J.obj("role", role, "action", id, "output", "file"));
    }

    /** The publish op's half: the SBOM files and the provenance as artifacts beside the jar. */
    static void attach(
            PackWorkerMain.Exec x,
            Map<String, Object> spec,
            List<MavenPublisher.Artifact> artifacts,
            @Nullable GpgSigner gpg)
            throws IOException {
        for (Path p : x.inputs("sbom-cdx")) artifacts.add(new MavenPublisher.Artifact("-cyclonedx.json", p));
        for (Path p : x.inputs("sbom-spdx")) artifacts.add(new MavenPublisher.Artifact("-spdx.json", p));
        Map<String, Object> prov = J.map(spec, "provenance");
        if (prov.isEmpty()) return;
        Path jar = x.inputs("jar").getFirst();
        String jarSha = Hashing.sha256Hex(jar);
        List<SlsaProvenance.Dependency> deps = new ArrayList<>();
        for (Map<String, Object> d : J.maps(prov, "dependencies"))
            deps.add(new SlsaProvenance.Dependency(J.str(d, "purl", ""), J.str(d, "sha256", "")));
        String stem = J.str(prov, "artifact", "") + "-" + J.str(prov, "version", "");
        // A function of the jar, no clock and no random id, as jk's: a re-run renders the same.
        SlsaProvenance.BuildContext ctx = new SlsaProvenance.BuildContext(
                SlsaProvenance.BUILDER_ID,
                SlsaProvenance.BUILD_TYPE,
                UUID.nameUUIDFromBytes(("slsa\0" + jarSha).getBytes(StandardCharsets.UTF_8))
                        .toString(),
                null,
                null,
                Map.of("configRef", ManifestPaths.MANIFEST),
                Map.of(
                        "group", J.str(prov, "group", ""),
                        "artifact", J.str(prov, "artifact", ""),
                        "version", J.str(prov, "version", ""),
                        "jdk", J.str(prov, "jdk", "")),
                deps);
        byte[] statement = SlsaProvenance.generate(List.of(new SlsaProvenance.Subject(stem + ".jar", jarSha)), ctx);
        Path dir = Files.createDirectories(x.cwd().resolve(OutputDirs.TARGET).resolve("publish"));
        if (gpg != null) {
            Path envelope = Files.write(dir.resolve(stem + ".intoto.jsonl"), gpg.dsse(statement));
            artifacts.add(new MavenPublisher.Artifact(".intoto.jsonl", envelope, true, null));
        } else {
            Path bare = Files.write(dir.resolve(stem + ".intoto.json"), statement);
            artifacts.add(new MavenPublisher.Artifact(".intoto.json", bare));
        }
    }
}
