// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.http;

import cc.jumpkick.host.SafeUri;
import java.io.IOException;
import java.net.URI;
import org.jspecify.annotations.Nullable;

/** A request a server answered with a status the caller does not accept: neither a success nor a 404. */
public final class HttpStatusException extends IOException {

    private final int status;
    private final @Nullable String login;

    public HttpStatusException(int status, URI uri) {
        super("HTTP " + status + " fetching " + SafeUri.forMessage(uri));
        this.status = status;
        this.login = null;
    }

    /** An answer said in the caller's words. */
    public HttpStatusException(int status, String message) {
        this(status, message, null);
    }

    /**
     * An answer another client got: {@code message} is what it said of the refusal, {@code login} which
     * login it sent or why it sent none.
     */
    public HttpStatusException(int status, String message, @Nullable String login) {
        super(message);
        this.status = status;
        this.login = login;
    }

    public int status() {
        return status;
    }

    /** Which login the client that got this answer sent, or why it sent none; null when it did not say. */
    public @Nullable String login() {
        return login;
    }

    /** True for 401 and 403: the server wants credentials, or refuses the ones it was given. */
    public boolean refusesAccess() {
        return status == 401 || status == 403;
    }
}
