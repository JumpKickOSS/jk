// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.plugin.Plugin;
import cc.jumpkick.plugin.PluginManifest;
import cc.jumpkick.plugin.ProtocolWriter;
import cc.jumpkick.plugin.RepositoryRoute;
import cc.jumpkick.plugin.protocol.PluginSpec;
import cc.jumpkick.plugin.protocol.StepLogins;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Base64;
import java.util.List;

/**
 * A plugin whose step resolves through its routed repositories as Quarkus's resolver does, for
 * {@link RepositoryLoginsTest}: loaded from a jar the test lays down (in the host, or forked), never
 * from the test's own classpath. It reads its spec as jk's plugins do, asks {@code <url>/probe.txt}
 * of each repository with the route's login, and writes {@code <id> <status>} per repository to
 * {@code <spec>.out}, then whether a route's secret is on its command line or in its environment
 * to {@code <spec>.proc}. A secret of its own handed under {@code db-password} goes to {@code
 * <spec>.own}.
 */
public final class LoginFixturePlugin implements Plugin {

    /** Its protocol prefix: a jar on its classpath may carry another plugin. */
    static final String PREFIX = "JKLOGINFIXTURE:";

    @Override
    public PluginManifest manifest() {
        return new PluginManifest("login-fixture", PREFIX);
    }

    @Override
    public int run(List<String> args, ProtocolWriter out) throws Exception {
        Path spec = Path.of(args.getFirst());
        List<RepositoryRoute> routes = PluginSpec.read(spec).repositories();
        HttpClient http = HttpClient.newHttpClient();
        List<String> lines = new ArrayList<>();
        boolean onCommandLine = false;
        boolean inEnvironment = false;
        String commandLine = ProcessHandle.current().info().commandLine().orElse("");
        for (RepositoryRoute r : routes) {
            HttpRequest.Builder b = HttpRequest.newBuilder(URI.create(r.url() + "/probe.txt"));
            if (r.bearer()) {
                b.header("Authorization", "Bearer " + r.secret());
            } else if (!r.anonymous()) {
                String pair = r.username() + ":" + r.secret();
                b.header(
                        "Authorization",
                        "Basic " + Base64.getEncoder().encodeToString(pair.getBytes(StandardCharsets.UTF_8)));
            }
            int status =
                    http.send(b.build(), HttpResponse.BodyHandlers.discarding()).statusCode();
            lines.add(r.id() + " " + status);
            if (r.secret() != null) {
                onCommandLine |= commandLine.contains(r.secret());
                for (String v : System.getenv().values()) inEnvironment |= v.contains(r.secret());
            }
        }
        String own = StepLogins.secret("db-password");
        if (own != null) {
            onCommandLine |= commandLine.contains(own);
            for (String v : System.getenv().values()) inEnvironment |= v.contains(own);
            Files.writeString(Path.of(spec + ".own"), own, StandardCharsets.UTF_8);
        }
        Files.write(Path.of(spec + ".out"), lines, StandardCharsets.UTF_8);
        Files.writeString(
                Path.of(spec + ".proc"),
                "command-line " + onCommandLine + "\nenvironment " + inEnvironment + "\n",
                StandardCharsets.UTF_8);
        return 0;
    }
}
