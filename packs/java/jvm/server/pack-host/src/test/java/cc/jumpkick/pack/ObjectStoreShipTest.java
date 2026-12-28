// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.repo.s3.ObjectStore;
import cc.jumpkick.repo.s3.testing.FakeObjectStore;
import java.io.BufferedReader;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.PipedInputStream;
import java.io.PipedOutputStream;
import java.io.PrintStream;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CopyOnWriteArrayList;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The publish op to an object store as a worker runs it, against a jkd that answers {@code job/env},
 * {@code fetch/get} and {@code fetch/put} on the other end of its pipes.
 */
class ObjectStoreShipTest {

    private static final String PROJECT = """
            name = "widget"
            version = "1.0"

            [java]
            group = "com.example"

            [java.repositories.corp]
            url = "s3://releases/maven"
            endpoint = "%s"
            region = "%s"
            access-key = "${JK_REPO_CORP_ACCESS_KEY}"
            secret-key = "${JK_REPO_CORP_SECRET_KEY}"
            session-token = "${JK_REPO_CORP_SESSION_TOKEN}"
            """;

    @TempDir
    Path dir;

    /** Every line the worker sent. */
    private final List<String> wire = new CopyOnWriteArrayList<>();

    private Map<String, String> shell(FakeObjectStore fake) {
        return Map.of(
                "JK_REPO_CORP_HOST", fake.endpoint(),
                "JK_REPO_CORP_ACCESS_KEY", FakeObjectStore.KEY,
                "JK_REPO_CORP_SECRET_KEY", FakeObjectStore.SECRET,
                "JK_REPO_CORP_SESSION_TOKEN", FakeObjectStore.SESSION);
    }

    private PackWorkerMain.Outcome publish(FakeObjectStore fake, String jar, Map<String, String> env) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), PROJECT.formatted(fake.endpoint(), FakeObjectStore.REGION));
        Path at = Files.createTempDirectory(dir, "in-");
        Path jarFile = Files.writeString(at.resolve("w.jar"), jar);
        Path pomFile = Files.writeString(at.resolve("w.pom"), "<project/>");
        Map<String, Object> spec = J.obj(
                "op", "publish",
                "coordinate", J.obj("group", "com.example", "name", "widget", "version", "1.0"),
                "url", "s3://releases/maven",
                "realm", "corp",
                "member", ".");
        Map<String, Object> params = J.obj(
                "exec",
                "e1",
                "cwd",
                dir.toString(),
                "jobEnv",
                new LinkedHashMap<String, Object>(env),
                "spec",
                spec,
                "inputs",
                J.list(
                        J.obj("role", "jar", "path", jarFile.toString()),
                        J.obj("role", "pom", "path", pomFile.toString())));
        return served(
                env,
                rpc -> Rpc.scoped(
                        params, () -> ShipOps.run(new PackWorkerMain.Exec(rpc, "e1", params), "publish", spec)));
    }

    private interface Body<T> {
        T run(Rpc rpc) throws Exception;
    }

    /** {@code body} with a connection whose other end is a jkd holding {@code env} for the job. */
    private <T> T served(Map<String, String> env, Body<T> body) throws Exception {
        try (PipedOutputStream toWorker = new PipedOutputStream();
                PipedInputStream in = new PipedInputStream(toWorker, 1 << 16);
                PipedOutputStream out = new PipedOutputStream();
                PipedInputStream fromWorker = new PipedInputStream(out, 1 << 16)) {
            Rpc rpc = new Rpc(in, out, new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8));
            Thread serving = Thread.ofPlatform().daemon().start(() -> {
                try {
                    rpc.serve();
                } catch (IOException ended) {
                    // The test is over.
                }
            });
            ObjectStore.Sender network = FakeObjectStore.direct(dir);
            Thread answering = Thread.ofPlatform().daemon().start(() -> {
                try (BufferedReader r = new BufferedReader(new InputStreamReader(fromWorker, StandardCharsets.UTF_8))) {
                    for (String line; (line = r.readLine()) != null; ) {
                        wire.add(line);
                        Map<String, Object> q = parsed(line);
                        if (q.get("id") == null) continue;
                        Map<String, Object> answer = jkd(network, J.str(q, "method", ""), J.map(q, "params"), env);
                        answer.put("jsonrpc", "2.0");
                        answer.put("id", q.get("id"));
                        toWorker.write((MiniJson.write(answer) + "\n").getBytes(StandardCharsets.UTF_8));
                        toWorker.flush();
                    }
                } catch (Exception ended) {
                    // The test is over.
                }
            });
            try {
                return body.run(rpc);
            } finally {
                toWorker.close();
                serving.join(5_000);
                // The worker's last lines are read before a test looks at the wire.
                out.close();
                answering.join(5_000);
            }
        }
    }

    @SuppressWarnings("unchecked")
    private static Map<String, Object> parsed(String line) {
        return (Map<String, Object>) MiniJson.parse(line);
    }

    private static Map<String, Object> jkd(
            ObjectStore.Sender network, String method, Map<String, Object> p, Map<String, String> env)
            throws Exception {
        if (method.equals("job/env")) {
            Map<String, Object> vars = new LinkedHashMap<>();
            for (String n : J.strs(p, "names")) if (env.containsKey(n)) vars.put(n, env.get(n));
            return J.obj("result", J.obj("vars", vars));
        }
        Map<String, String> signed = new LinkedHashMap<>();
        J.map(p, "signed").forEach((k, v) -> signed.put(k, String.valueOf(v)));
        String path = J.str(p, "path");
        ObjectStore.Reply r = network.send(
                URI.create(J.str(p, "url", "")), signed, path == null ? null : Path.of(path), J.str(p, "contentType"));
        if (method.equals("fetch/put")) return J.obj("result", J.obj("status", r.status(), "code", r.code()));
        if (r.body() != null) {
            return J.obj("result", J.obj("path", r.body().toString(), "etag", r.etag(), "headers", r.headers()));
        }
        if (r.status() == 404) return J.obj("result", J.obj("notFound", true));
        return J.obj(
                "error",
                J.obj(
                        "code",
                        -32000,
                        "message",
                        "HTTP " + r.status(),
                        "data",
                        J.obj("status", r.status(), "code", r.code())));
    }

    /** What a person, a log or a record could be shown: every line but the requests jkd sends on. */
    private List<String> said() {
        return wire.stream().filter(l -> !l.contains("\"method\":\"fetch/")).toList();
    }

    @Test
    void aPublishSignsWithTheKeysOfTheShellAndSaysNoneOfThem() throws Exception {
        try (FakeObjectStore fake = new FakeObjectStore(false)) {
            assertThat(publish(fake, "jar", shell(fake)).status()).isEqualTo("succeeded");
            assertThat(fake.text("maven/com/example/widget/1.0/widget-1.0.jar")).isEqualTo("jar");
            assertThat(fake.text("maven/com/example/widget/maven-metadata.xml")).contains("<version>1.0</version>");
            assertThat(String.join("\n", said())).contains("published com.example:widget:1.0 to s3://releases/maven");
            assertThat(publish(fake, "other", shell(fake)).status()).isEqualTo("failed");
            assertThat(said().getLast()).contains("com.example:widget:1.0: ", "already published with other bytes");
            fake.refuses = r -> "SignatureDoesNotMatch";
            assertThat(publish(fake, "jar", shell(fake)).status()).isEqualTo("failed");
            assertThat(said().getLast())
                    .contains("check access-key, secret-key and region in [repositories.corp] of ~/.jk/config.toml");

            // The secret key signs and is never sent; what is sent goes to jkd alone, as `signed`.
            assertThat(wire).noneMatch(l -> l.contains(FakeObjectStore.SECRET));
            assertThat(said())
                    .noneMatch(l -> l.contains(FakeObjectStore.SESSION)
                            || l.contains(FakeObjectStore.KEY)
                            || l.contains("Signature="));
            assertThat(wire).filteredOn(l -> l.contains("\"method\":\"fetch/")).allSatisfy(l -> {
                Map<String, Object> p = J.map(parsed(l), "params");
                p.remove("signed");
                assertThat(p.toString()).doesNotContain(FakeObjectStore.SESSION, FakeObjectStore.KEY, "Signature=");
            });
        }
    }

    @Test
    void aProjectsReferencesNeedTheUsersBinding() throws Exception {
        try (FakeObjectStore fake = new FakeObjectStore(false)) {
            Map<String, String> unbound = new LinkedHashMap<>(shell(fake));
            unbound.remove("JK_REPO_CORP_HOST");
            assertThat(publish(fake, "jar", unbound).status()).isEqualTo("failed");
            assertThat(said().getLast()).contains("no keys to publish with");
            assertThat(fake.seen).isEmpty();
        }
    }

    @Test
    void aCancelledPublishSendsNothingMore() throws Exception {
        try (FakeObjectStore fake = new FakeObjectStore(false)) {
            served(Map.of(), rpc -> {
                var sender = new ObjectStoreShip.JkdSender(rpc, () -> true);
                assertThatThrownBy(() -> sender.send(URI.create(fake.endpoint()), Map.of(), null, null))
                        .isInstanceOf(InterruptedException.class);
                return null;
            });
            assertThat(wire).isEmpty();
        }
    }
}
