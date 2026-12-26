// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.time.Clock;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.plugin.publish.CentralPortal;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The Central Portal upload of {@code jk publish -R central}, as jk's {@code Publisher} does it:
 * jk's {@link CentralPortal} uploads the bundle, polls until the Portal has validated it, then
 * releases it and polls until it is published ({@code [java.publish] hold = true} stops at
 * validated, for a human to release). Every call goes through jkd as a {@code fetch/put} POST
 * with {@code auth = "bearer"}: jkd sends the login it holds for the realm ({@code central}) as
 * the Portal's user token, so the worker never sees it. {@code JK_CENTRAL_PORTAL_URL} moves the
 * Portal (a test's fake one).
 */
final class CentralUpload {

    private CentralUpload() {}

    static PackWorkerMain.Outcome run(
            PackWorkerMain.Exec x,
            @Nullable String url,
            @Nullable String realm,
            boolean hold,
            Coordinate coord,
            Path bundle)
            throws IOException, InterruptedException {
        if (url == null) return failed(x, "no Central Portal URL to upload to");
        Path scratch = bundle.getParent();
        CentralPortal portal = new CentralPortal(URI.create(url), poster(x.rpc, realm, scratch));
        String name = coord.artifact() + "-" + coord.version();
        Duration timeout = CentralPortal.DEFAULT_TIMEOUT;
        String id;
        try {
            id = portal.upload(bundle, name);
        } catch (IOException e) {
            return failed(x, coord.toGav() + ": " + e.getMessage());
        }
        x.event("label", J.obj("text", "uploaded " + bundle.getFileName() + " to " + url + ": deployment " + id));
        CentralPortal.Status status =
                portal.awaitTerminal(id, CentralPortal.Until.VALIDATED, timeout, Clock.SYSTEM, Thread::sleep);
        if ("VALIDATED".equals(status.state()) && !hold) {
            portal.publish(id);
            status = portal.awaitTerminal(id, CentralPortal.Until.PUBLISHED, timeout, Clock.SYSTEM, Thread::sleep);
        }
        if (status.failed()) {
            StringBuilder sb = new StringBuilder("Central Portal rejected deployment " + id + " of " + coord.toGav());
            if (status.errors().isEmpty()) sb.append(": the Portal listed no errors");
            for (String e : status.errors()) sb.append("\n  - ").append(e);
            return failed(x, sb.toString());
        }
        x.event(
                "label",
                J.obj(
                        "text",
                        "deployment " + id + " " + status.state()
                                + (hold && "VALIDATED".equals(status.state())
                                        ? " (held: release it on the Portal)"
                                        : "")));
        return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
    }

    /** The Portal's calls as jkd's fetch/put POSTs; a call without a body sends an empty file. */
    static CentralPortal.Poster poster(Rpc rpc, @Nullable String realm, Path scratch) {
        return (uri, body, contentType) -> {
            Path file = body;
            if (file == null) file = Files.createTempFile(scratch, "portal-", ".empty");
            try {
                Map<String, Object> r = rpc.call(
                        "fetch/put",
                        J.obj(
                                "url",
                                uri.toString(),
                                "realm",
                                realm,
                                "token",
                                Rpc.requestToken(),
                                "root",
                                Rpc.requestRoot(),
                                "path",
                                file.toAbsolutePath().toString(),
                                "contentType",
                                contentType,
                                "method",
                                "POST",
                                "auth",
                                "bearer"));
                return new CentralPortal.Answer((int) J.num(r, "status", 0), J.str(r, "body", ""));
            } catch (Rpc.Failure f) {
                throw new IOException(f.getMessage());
            } finally {
                if (body == null) Files.deleteIfExists(file);
            }
        };
    }

    private static PackWorkerMain.Outcome failed(PackWorkerMain.Exec x, String message) {
        x.event("diagnostic", J.obj("diagnostic", J.obj("severity", "error", "message", message)));
        return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
    }
}
