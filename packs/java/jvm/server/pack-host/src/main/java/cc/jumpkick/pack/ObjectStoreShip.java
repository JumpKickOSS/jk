// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.RequestShell;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.ObjectStoreConfig;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.repo.s3.ObjectStore;
import cc.jumpkick.repo.s3.S3Transport;
import cc.jumpkick.repo.transport.RepoTransports;
import cc.jumpkick.runtime.RepoGroupBuilder;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.function.BooleanSupplier;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;

/**
 * The {@link ObjectStore} a publish to an {@code s3:} or {@code gs:} URL writes to. This process signs,
 * with the settings a resolve signs with, and jkd sends ({@link JkdSender}). The settings are read
 * here, while the publish runs: its plan, which is kept and shown, names the repository alone.
 */
final class ObjectStoreShip {

    private ObjectStoreShip() {}

    /**
     * The store at {@code url}, for member {@code id} that {@code x} publishes: with the settings of the
     * repository {@code realm} as the member or its workspace root declares it, else of the user's own
     * for that bucket.
     */
    static ObjectStore open(PackWorkerMain.Exec x, URI url, @Nullable String realm, String id) throws Exception {
        Path dir = x.cwd();
        RepositorySpec declared = null;
        List<RepositorySpec> own =
                JkBuildParser.parseShared(dir.resolve(ManifestNames.MANIFEST)).repositories();
        for (RepositorySpec r : Shipping.publishTo(own, id, dir)) {
            if (r.name().equals(realm)) declared = r;
        }
        RepositorySpec repository = declared;
        Function<String, @Nullable String> shell = JkdFetch.shell(JkdFetch.over(x.rpc));
        // In the caller's shell, where the user binds a repository's name to its host.
        ObjectStoreConfig settings =
                RequestShell.where(x.jobEnv(), () -> RepoGroupBuilder.publishSettings(url, repository, shell));
        S3Transport signer = (S3Transport) RepoTransports.forUrl(url, new Http(), settings, shell);
        return new ObjectStore(signer, new JkdSender(x.rpc, x::cancelled), entry(realm));
    }

    /** Where the store's settings are written, for a message: the user's own table first, where keys belong. */
    private static String entry(@Nullable String realm) {
        return realm == null
                ? "a [repositories.<name>] table of ~/.jk/config.toml for this bucket"
                : "[repositories." + realm + "] of ~/.jk/config.toml or [java.repositories." + realm + "]";
    }

    /** jkd's fetch/get and fetch/put of a request signed here. A cancelled publish sends nothing more. */
    record JkdSender(Rpc rpc, BooleanSupplier cancelled) implements ObjectStore.Sender {
        @Override
        public ObjectStore.Reply send(
                URI url, Map<String, String> signed, @Nullable Path body, @Nullable String contentType)
                throws IOException, InterruptedException {
            if (cancelled.getAsBoolean()) throw new InterruptedException("the publish was cancelled");
            Map<String, Object> params = J.obj(
                    "url", url.toString(), "token", Rpc.requestToken(), "root", Rpc.requestRoot(), "signed", signed);
            try {
                if (body != null) {
                    params.put("path", body.toAbsolutePath().toString());
                    params.put("contentType", contentType);
                    Map<String, Object> r = rpc.call("fetch/put", params);
                    return new ObjectStore.Reply((int) J.num(r, "status", 0), J.str(r, "code"));
                }
                Map<String, Object> r = rpc.call("fetch/get", params);
                if (J.bool(r, "notFound")) return new ObjectStore.Reply(404, null);
                Map<String, String> headers = new LinkedHashMap<>();
                J.map(r, "headers").forEach((k, v) -> headers.put(k, String.valueOf(v)));
                return new ObjectStore.Reply(200, null, J.str(r, "etag"), headers, Path.of(J.str(r, "path", "")));
            } catch (Rpc.Failure f) {
                // The store's answer is judged by its status; no answer is the transport's failure.
                if (f.data instanceof Map<?, ?> data && data.get("status") instanceof Number status) {
                    return new ObjectStore.Reply(
                            status.intValue(), data.get("code") instanceof String code ? code : null);
                }
                throw new IOException(String.valueOf(f.getMessage()));
            }
        }
    }
}
