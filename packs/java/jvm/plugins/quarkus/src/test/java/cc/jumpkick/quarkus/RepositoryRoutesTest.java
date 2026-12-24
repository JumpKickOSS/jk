// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.quarkus;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.host.GroupClaims.Claim;
import cc.jumpkick.plugin.RepositoryRoute;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CopyOnWriteArrayList;
import org.eclipse.aether.DefaultRepositorySystemSession;
import org.eclipse.aether.artifact.DefaultArtifact;
import org.eclipse.aether.repository.AuthenticationContext;
import org.eclipse.aether.repository.RemoteRepository;
import org.eclipse.aether.resolution.ArtifactDescriptorRequest;
import org.eclipse.aether.transfer.TransferCancelledException;
import org.eclipse.aether.transfer.TransferEvent;
import org.eclipse.aether.transfer.TransferResource;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The augment's Maven resolver asks the remotes jk routed for the module and nothing else: the
 * plugin writes the engine's routes for the fork, the fork reads them back in order, and each
 * becomes an Aether remote at the routed URL with the credential the route carries — so Central's
 * mirror stands where Central was while the failover window is open, and a repository jk never
 * declared is never asked.
 */
class RepositoryRoutesTest {

    private static final URI MIRROR = URI.create("https://maven-central.storage-download.googleapis.com/maven2/");
    private static final URI NEXUS = URI.create("https://nexus.example.test/repository/all/");
    private static final URI INTERNAL = URI.create("https://repo.acme.test/maven/");

    @Test
    void the_routes_cross_the_fork_boundary_in_order_with_their_credentials(@TempDir Path tmp) throws Exception {
        Path file = tmp.resolve("routes.jsonl");
        RepositoryRoutes.write(
                List.of(
                        new RepositoryRoute("jumpkick", NEXUS, "deploy", "s3c\"ret"),
                        new RepositoryRoute("internal", INTERNAL, null, "t0k3n"),
                        RepositoryRoute.anonymous("central", MIRROR)),
                file);

        RepositoryRoutes routes = RepositoryRoutes.read(file);

        assertThat(routes.routes())
                .containsExactly(
                        new RepositoryRoutes.Route("jumpkick", NEXUS.toString(), "deploy", "s3c\"ret"),
                        new RepositoryRoutes.Route("internal", INTERNAL.toString(), null, "t0k3n"),
                        new RepositoryRoutes.Route("central", MIRROR.toString(), null, null));
    }

    /** The root claims com.acme for internal: neither Central nor a repository a POM names is asked for it. */
    @Test
    void a_claimed_group_is_asked_of_its_claimant_alone(@TempDir Path tmp) throws Exception {
        Path file = tmp.resolve("routes.jsonl");
        RepositoryRoutes.write(
                List.of(
                        RepositoryRoute.anonymous("internal", INTERNAL)
                                .claiming(Claim.of(List.of("com.acme", "com.acme.*"), 0)),
                        RepositoryRoute.anonymous("nexus", NEXUS).claiming(Claim.of(List.of("com.acme"), 2)),
                        RepositoryRoute.anonymous("central", MIRROR)),
                file);
        RepositoryRoutes routes = RepositoryRoutes.read(file);
        String claimed = "com/acme/util/1.0/util-1.0.jar";
        String below = "com/acme/deep/x/1.0/x-1.0.pom";

        assertThat(routes.mayAsk("https://repo.acme.test/maven", claimed)).isTrue();
        assertThat(routes.mayAsk(INTERNAL.toString(), below)).isTrue();
        for (String other : List.of(NEXUS.toString(), MIRROR.toString(), "https://pom.example.test/m2")) {
            assertThat(routes.mayAsk(other, claimed)).isFalse();
            assertThat(routes.mayAsk(other, below)).isFalse();
            assertThat(routes.mayAsk(other, "com/acme/util/maven-metadata.xml")).isFalse();
            assertThat(routes.mayAsk(other, "com/acme/util/1.0-SNAPSHOT/maven-metadata.xml"))
                    .isFalse();
            assertThat(routes.mayAsk(other, "com/acme/maven-metadata.xml")).isFalse();
            assertThat(routes.mayAsk(other, "org/acme/util/1.0/util-1.0.jar")).isTrue();
        }

        var session = new DefaultRepositorySystemSession();
        AetherTransfers.attach(session);
        ClaimedGroups.attach(routes, session);
        var sent = new TransferEvent.Builder(
                        session, new TransferResource("central", MIRROR.toString(), claimed, null, null))
                .setType(TransferEvent.EventType.INITIATED)
                .build();
        assertThatThrownBy(() -> session.getTransferListener().transferInitiated(sent))
                .isInstanceOf(TransferCancelledException.class)
                .hasMessageContaining(claimed);
    }

    /** A blocked repository claims com.acme: every route is refused it, as jk's own resolve refuses it. */
    @Test
    void a_blocked_claimants_group_is_asked_of_nobody(@TempDir Path tmp) throws Exception {
        Path file = tmp.resolve("routes.jsonl");
        List<Claim> blocked = Claim.of(List.of("com.acme"), 0);
        RepositoryRoutes.write(
                List.of(
                        RepositoryRoute.anonymous("nexus", NEXUS)
                                .claiming(Claim.of(List.of("com.acme"), 2))
                                .beside(blocked),
                        RepositoryRoute.anonymous("central", MIRROR).beside(blocked)),
                file);
        RepositoryRoutes routes = RepositoryRoutes.read(file);
        for (String url : List.of(NEXUS.toString(), MIRROR.toString(), "https://pom.example.test/m2")) {
            assertThat(routes.mayAsk(url, "com/acme/util/1.0/util-1.0.jar")).isFalse();
            assertThat(routes.mayAsk(url, "org/acme/util/1.0/util-1.0.jar")).isTrue();
        }
    }

    /** The bootstrap's own resolver over two served repositories: what the one that claims nothing was asked. */
    @Test
    void the_resolver_never_sends_the_request(@TempDir Path tmp) throws Exception {
        List<String> open = new CopyOnWriteArrayList<>();
        List<String> own = new CopyOnWriteArrayList<>();
        HttpServer pub = serve(
                open,
                Map.of(
                        "/org/x/lib/1.0/lib-1.0.pom", pom("org.x", "lib", "com.acme", "util"),
                        "/com/acme/util/1.0/util-1.0.pom", pom("com.acme", "util", null, null)));
        HttpServer priv = serve(own, Map.of("/com/acme/util/1.0/util-1.0.pom", pom("com.acme", "util", null, null)));
        try {
            RepositoryRoutes routes = RepositoryRoutes.of(List.of(
                    new RepositoryRoutes.Route("central", url(pub), null, null),
                    new RepositoryRoutes.Route(
                            "internal", url(priv), null, null, null, Claim.of(List.of("com.acme"), 0), List.of())));
            var mvn = QuarkusAugmentMain.resolver(tmp.resolve("m2"), List.of(), false, routes);
            var found = mvn.getSystem()
                    .readArtifactDescriptor(
                            mvn.getSession(),
                            new ArtifactDescriptorRequest(
                                    new DefaultArtifact("com.acme:util:1.0"), mvn.getRepositories(), null));
            assertThat(found.getRepository().getId()).isEqualTo("internal");
            mvn.getSystem()
                    .readArtifactDescriptor(
                            mvn.getSession(),
                            new ArtifactDescriptorRequest(
                                    new DefaultArtifact("org.x:lib:1.0"), mvn.getRepositories(), null));
        } finally {
            pub.stop(0);
            priv.stop(0);
        }
        assertThat(open).contains("/org/x/lib/1.0/lib-1.0.pom").noneMatch(p -> p.startsWith("/com/acme/"));
        assertThat(own).contains("/com/acme/util/1.0/util-1.0.pom");
    }

    private static String url(HttpServer s) {
        return "http://127.0.0.1:" + s.getAddress().getPort() + "/";
    }

    private static String pom(String group, String name, @Nullable String depGroup, @Nullable String dep) {
        return "<project><modelVersion>4.0.0</modelVersion><groupId>" + group + "</groupId><artifactId>" + name
                + "</artifactId><version>1.0</version>"
                + (dep == null
                        ? ""
                        : "<dependencies><dependency><groupId>" + depGroup + "</groupId><artifactId>" + dep
                                + "</artifactId><version>1.0</version></dependency></dependencies>")
                + "</project>";
    }

    private static HttpServer serve(List<String> asked, Map<String, String> files) throws IOException {
        HttpServer s = HttpServer.create(new InetSocketAddress(InetAddress.getLoopbackAddress(), 0), 0);
        s.createContext("/", x -> {
            asked.add(x.getRequestURI().getPath());
            String body = files.get(x.getRequestURI().getPath());
            byte[] b = body == null ? new byte[0] : body.getBytes(StandardCharsets.UTF_8);
            x.sendResponseHeaders(body == null ? 404 : 200, b.length == 0 ? -1 : b.length);
            if (b.length > 0) x.getResponseBody().write(b);
            x.close();
        });
        s.start();
        return s;
    }

    @Test
    void each_route_is_one_aether_remote_at_the_routed_url_and_central_is_its_mirror() {
        RepositoryRoutes routes = RepositoryRoutes.of(List.of(
                new RepositoryRoutes.Route("jumpkick", NEXUS.toString(), "deploy", "s3cret"),
                new RepositoryRoutes.Route("central", MIRROR.toString(), null, null)));

        List<RemoteRepository> remotes = routes.remoteRepositories();

        assertThat(remotes).extracting(RemoteRepository::getId).containsExactly("jumpkick", "central");
        assertThat(remotes).extracting(RemoteRepository::getUrl).containsExactly(NEXUS.toString(), MIRROR.toString());
        assertThat(remotes.get(1).getUrl()).doesNotContain("repo.maven.apache.org");
        assertThat(remotes.get(1).getAuthentication()).isNull();
        var session = new DefaultRepositorySystemSession();
        try (AuthenticationContext auth = AuthenticationContext.forRepository(session, remotes.get(0))) {
            assertThat(auth.get(AuthenticationContext.USERNAME)).isEqualTo("deploy");
            assertThat(auth.get(AuthenticationContext.PASSWORD)).isEqualTo("s3cret");
        }
    }

    @Test
    void a_bearer_token_rides_the_session_as_the_repositorys_authorization_header() {
        RepositoryRoutes routes = RepositoryRoutes.of(
                List.of(new RepositoryRoutes.Route("internal", INTERNAL.toString(), null, "t0k3n")));
        var session = new DefaultRepositorySystemSession();

        routes.attachBearerTokens(session);

        assertThat(session.getConfigProperties())
                .containsEntry(RepositoryRoutes.HTTP_HEADERS + ".internal", Map.of("Authorization", "Bearer t0k3n"));
        assertThat(routes.remoteRepositories().get(0).getAuthentication()).isNull();
    }

    /**
     * The super POM declares {@code central} at Central's own address and Aether keeps it beside
     * the list it was given; the session's mirror selector sends it to the route instead, with the
     * route's credential, while a repository under no route's id is left to the session.
     */
    @Test
    void a_pom_declared_repository_under_a_routes_id_is_mirrored_to_the_route() {
        RepositoryRoutes routes = RepositoryRoutes.of(List.of(
                new RepositoryRoutes.Route("central", MIRROR.toString(), null, null),
                new RepositoryRoutes.Route("nexus", NEXUS.toString(), "deploy", "s3cret")));
        var session = new DefaultRepositorySystemSession();
        RemoteRepository superPomCentral =
                new RemoteRepository.Builder("central", "default", "https://repo.maven.apache.org/maven2").build();
        RemoteRepository pomNexus =
                new RemoteRepository.Builder("nexus", "default", "https://old.example.test/").build();
        RemoteRepository other =
                new RemoteRepository.Builder("jboss", "default", "https://repository.jboss.org/").build();

        routes.attachMirrors(session);

        RemoteRepository central = session.getMirrorSelector().getMirror(superPomCentral);
        assertThat(central.getUrl()).isEqualTo(MIRROR.toString());
        assertThat(central.getId()).isEqualTo("central");
        assertThat(central.getMirroredRepositories()).containsExactly(superPomCentral);
        RemoteRepository nexus = session.getMirrorSelector().getMirror(pomNexus);
        try (AuthenticationContext auth = AuthenticationContext.forRepository(session, nexus)) {
            assertThat(auth.get(AuthenticationContext.USERNAME)).isEqualTo("deploy");
        }
        assertThat(session.getMirrorSelector().getMirror(other)).isNull();
        assertThat(session.getMirrorSelector()
                        .getMirror(routes.remoteRepositories().get(0)))
                .as("a route already at its URL is not re-mirrored")
                .isNull();
    }

    @Test
    void a_line_without_an_id_or_url_is_refused_and_a_blank_line_skipped(@TempDir Path tmp) throws Exception {
        Path file = tmp.resolve("routes.jsonl");
        Files.writeString(file, "\n{\"id\":\"central\",\"url\":\"" + MIRROR + "\"}\n\n", StandardCharsets.UTF_8);
        assertThat(RepositoryRoutes.read(file).routes()).hasSize(1);

        Files.writeString(file, "{\"id\":\"central\"}\n", StandardCharsets.UTF_8);
        assertThatThrownBy(() -> RepositoryRoutes.read(file))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("without id or url");
    }

    /** The line is the one place a route's credential sits, so a refusal names its number only. */
    @Test
    void a_refused_line_is_named_by_number_never_by_its_credential(@TempDir Path tmp) throws Exception {
        Path file = tmp.resolve("routes.jsonl");
        Files.writeString(
                file,
                "{\"id\":\"central\",\"url\":\"" + MIRROR + "\"}\n{\"id\":\"nexus\",\"secret\":\"s3cr3t-token\"}\n",
                StandardCharsets.UTF_8);
        assertThatThrownBy(() -> RepositoryRoutes.read(file))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("line 2")
                .message()
                .doesNotContain("s3cr3t-token");
    }

    /** The augment logs each remote; user info and a query token in its URL stay out of the log. */
    @Test
    void the_logged_remotes_carry_no_credential_from_a_url() {
        RepositoryRoutes routes = RepositoryRoutes.of(List.of(
                new RepositoryRoutes.Route(
                        "nexus", "https://deploy:pa55word@nexus.example.test:8443/repo/?token=abc123", null, null),
                new RepositoryRoutes.Route("central", MIRROR.toString(), null, null)));

        assertThat(routes.describe())
                .isEqualTo("nexus=https://nexus.example.test:8443/repo/, central=" + MIRROR)
                .doesNotContain("pa55word", "abc123", "deploy");
    }

    @Test
    void an_empty_file_is_no_remotes_at_all(@TempDir Path tmp) throws Exception {
        Path file = tmp.resolve("routes.jsonl");
        RepositoryRoutes.write(List.of(), file);

        assertThat(RepositoryRoutes.read(file).remoteRepositories()).isEmpty();
    }
}
