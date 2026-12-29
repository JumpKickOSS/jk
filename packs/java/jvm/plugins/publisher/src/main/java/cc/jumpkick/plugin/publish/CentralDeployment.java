// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.publish;

import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.SafeUri;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.http.HttpStatusException;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * One bundle taken through the Central Portal: uploaded, waited on until validated, released and
 * waited on until published. The deployment's id is on record beside the bundle from the upload
 * until the Portal has ruled, so a run cut short (a timeout, a lost connection) is taken up by the
 * next one of the same content instead of uploading a second deployment.
 */
public final class CentralDeployment {

    /** What the Portal ruled, and of which deployment. */
    public record Ruling(String id, CentralPortal.Status status) {}

    private final CentralPortal portal;
    private final Clock clock;
    private final CentralPortal.Sleeper sleeper;
    private final Consumer<String> progress;

    public CentralDeployment(
            CentralPortal portal, Clock clock, CentralPortal.Sleeper sleeper, Consumer<String> progress) {
        this.portal = portal;
        this.clock = clock;
        this.sleeper = sleeper;
        this.progress = progress;
    }

    /**
     * What a release is, whatever its signatures' timestamps: the digest of its coordinates and of
     * each file it ships.
     */
    public static String contentOf(String gav, List<MavenPublisher.Artifact> files) throws IOException {
        StringBuilder all = new StringBuilder(gav);
        for (MavenPublisher.Artifact a : files) {
            all.append('\n').append(a.filenameSuffix()).append(' ').append(Hashing.sha256Hex(a.file()));
        }
        return Hashing.sha256Hex(all.toString());
    }

    /**
     * Takes {@code bundle} to the Portal's ruling at {@code url}: published, failed, or validated
     * when {@code hold} leaves the release to a person. {@code content} ({@link #contentOf}) is what
     * an unfinished deployment on record must have been of to be taken up.
     */
    public Ruling settle(String url, Path bundle, String name, String content, boolean hold)
            throws IOException, InterruptedException {
        Path record = bundle.resolveSibling(bundle.getFileName() + ".deployment");
        String key = Hashing.sha256Hex(url + "\n" + content);
        String id = unfinished(record, key);
        if (id == null) {
            id = portal.upload(bundle, name);
            AtomicWrites.replaceDurably(record, key + "\n" + id + "\n");
            progress.accept(
                    "uploaded " + bundle.getFileName() + " to " + SafeUri.forMessage(url) + ": deployment " + id);
        } else {
            progress.accept(
                    "resuming deployment " + id + " of " + bundle.getFileName() + " at " + SafeUri.forMessage(url));
        }
        CentralPortal.Status status = await(id, CentralPortal.Until.VALIDATED);
        if ("VALIDATED".equals(status.state()) && !hold) {
            portal.publish(id);
            status = await(id, CentralPortal.Until.PUBLISHED);
        }
        Files.deleteIfExists(record);
        return new Ruling(id, status);
    }

    private CentralPortal.Status await(String id, CentralPortal.Until until) throws IOException, InterruptedException {
        return portal.awaitTerminal(id, until, CentralPortal.DEFAULT_TIMEOUT, clock, sleeper);
    }

    /**
     * The deployment on record under {@code key} (this content at this Portal), or null when there is none, or the
     * Portal no longer has it (dropped by a person). Any other failure to read it is the run's: a
     * second upload would be a second deployment.
     */
    private @Nullable String unfinished(Path record, String key) throws IOException, InterruptedException {
        if (!Files.isRegularFile(record)) return null;
        List<String> lines = Files.readAllLines(record, StandardCharsets.UTF_8);
        if (lines.size() != 2 || !lines.get(0).equals(key)) return null;
        String id = lines.get(1);
        try {
            portal.status(id);
            return id;
        } catch (HttpStatusException e) {
            if (e.status() == 404) return null;
            throw e;
        }
    }
}
