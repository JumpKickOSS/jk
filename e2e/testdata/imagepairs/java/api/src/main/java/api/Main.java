package api;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.io.InputStream;
import java.net.InetSocketAddress;

/** The backend, and what it finds under static/ on its class path. */
public final class Main {
    private Main() {}

    public static void main(String[] args) throws IOException {
        int port = Integer.parseInt(System.getenv().getOrDefault("PORT", "8080"));
        HttpServer server = HttpServer.create(new InetSocketAddress(port), 0);
        server.createContext("/api/hello", e -> send(e, 200, "hello from Java".getBytes()));
        server.createContext("/", e -> {
            try (InputStream page = Main.class.getResourceAsStream("/static/index.html")) {
                send(e, page == null ? 404 : 200, page == null ? new byte[0] : page.readAllBytes());
            }
        });
        server.start();
    }

    private static void send(HttpExchange e, int status, byte[] body) throws IOException {
        try (e) {
            e.sendResponseHeaders(status, body.length == 0 ? -1 : body.length);
            e.getResponseBody().write(body);
        }
    }
}
