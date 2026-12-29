// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import java.net.URI;
import java.util.Locale;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * A URI rendered safe to print, and a URI safe to record.
 *
 * <p>Two ways a credential rides a URL into somewhere it should never be:
 *
 * <ul>
 * <li><b>userinfo</b> — {@code https://alice:s3cr3t@nexus.example.com/repo/}. The JDK's {@code
 * HttpClient} does not authenticate from userinfo (it needs an {@code Authenticator} or an explicit
 * {@code Authorization} header), so in jk the credential half is inert on the wire and live
 * everywhere the URL is printed, journalled, or written to {@code jk-lock.toml}.
 * <li><b>query parameters</b> — an OAuth {@code code} or {@code client_secret}, or a bare
 * {@code ?token=…} on a registry URL.
 * </ul>
 *
 * <p>{@link #forMessage} is for display text (exceptions, logs, the journal), {@link #inText} for a
 * text that may quote URLs (a tool's output, another error). {@link #withoutUserInfo} is for a URL
 * that goes on being used — it drops the credential and keeps everything a request needs. A caller
 * that needs a login refuses a URL that {@link #hasLogin holds one}, or says it was dropped and names
 * the remedy. The Go side's is {@code internal/secrets/urls.go}.
 *
 * <p>Both work on the URI's own {@code toString()} rather than re-assembling from decoded
 * components, so percent-encoding survives untouched: the output of {@link #withoutUserInfo} is the
 * input minus a prefix of its authority, never a re-encoding of it.
 */
public final class SafeUri {

    /** What a credential becomes. */
    public static final String MASK = "***";

    private SafeUri() {}

    /**
     * {@code uri} with any {@code user:password@} prefix removed from its authority. Returns the
     * same instance when there is none, which is the overwhelmingly common case.
     */
    public static @Nullable URI withoutUserInfo(@Nullable URI uri) {
        if (uri == null || uri.getRawUserInfo() == null) return uri;
        return URI.create(stripUserInfo(uri.toString()));
    }

    /**
     * {@code uri} as display text: no userinfo, and every query value {@link #isCredentialParam}
     * names replaced by {@link #MASK}. A null URI renders as {@code "null"} so a message never
     * depends on the caller null-checking first.
     */
    public static String forMessage(@Nullable URI uri) {
        if (uri == null) return "null";
        // mailto:dev@example.com has no authority, so no login.
        String text = uri.toString();
        return maskQuery(text.contains("://") ? stripUserInfo(text) : text);
    }

    /**
     * {@code url}, as a person wrote it and perhaps no URL at all, without its login: a password with
     * a {@code /} or a {@code #} that should have been escaped goes too, and one with no scheme before it.
     */
    public static String withoutUserInfo(String url) {
        return stripUserInfo(url);
    }

    /** {@link #forMessage(URI)} for a URL as a person wrote it. */
    public static String forMessage(String url) {
        return maskQuery(stripUserInfo(url));
    }

    /** {@code text} with the login of every URL in it taken out, as {@link #forMessage} does. */
    public static String inText(String text) {
        if (!text.contains("://")) return text;
        StringBuilder out = new StringBuilder(text.length());
        Matcher m = URL.matcher(text);
        while (m.find()) m.appendReplacement(out, Matcher.quoteReplacement(forMessage(m.group())));
        return m.appendTail(out).toString();
    }

    /**
     * Whether {@code url} holds a login: a password, a user alone over http or https (a token; over ssh
     * it is an account's name), or a credential in the query.
     */
    public static boolean hasLogin(String url) {
        if (!maskQuery(url).equals(url)) return true;
        int start = authority(url);
        int at = loginEnd(url, start);
        if (at < 0) return false;
        String scheme = url.substring(0, Math.max(0, start - 3)).toLowerCase(Locale.ROOT);
        return url.substring(start, at).contains(":") || scheme.endsWith("http") || scheme.endsWith("https");
    }

    /** A URL in a text: it ends at a space, a quote, a bracket, or where the next one starts. */
    private static final Pattern URL =
            Pattern.compile("[A-Za-z][A-Za-z0-9+.-]*://(?:(?![A-Za-z][A-Za-z0-9+.-]*://)[^\\s\"'<>`])*");

    /** Everything from the authority's start up to and including a {@code '@'}, removed. */
    private static String stripUserInfo(String uri) {
        int start = authority(uri);
        int at = loginEnd(uri, start);
        return at < 0 ? uri : uri.substring(0, start) + uri.substring(at + 1);
    }

    /** Where the authority starts; 0 for a URL without its scheme. */
    private static int authority(String uri) {
        int scheme = uri.indexOf("://");
        return scheme < 0 ? 0 : scheme + 3;
    }

    /**
     * Where the {@code '@'} after a login is, or -1. What stands after a host's colon is a port: where it
     * is no number, a password goes on past the {@code /} or {@code #} in it.
     */
    private static int loginEnd(String uri, int start) {
        int end = start;
        while (end < uri.length() && "/?#".indexOf(uri.charAt(end)) < 0) end++;
        String authority = uri.substring(start, end);
        if (authority.startsWith("[")) return -1; // an IPv6 host
        int at = authority.lastIndexOf('@');
        if (at >= 0) return start == 0 && !authority.substring(0, at).contains(":") ? -1 : start + at;
        // file://~/me:pw@corp: a file has no host, so what is written there is no address to keep.
        if (!authority.isEmpty() && uri.regionMatches(true, 0, "file:", 0, 5)) return uri.lastIndexOf('@');
        int colon = authority.indexOf(':');
        if (start == 0 || colon < 0 || authority.substring(colon + 1).matches("[0-9]+")) return -1;
        return uri.lastIndexOf('@');
    }

    /** Each {@code name=value} of the query string, with credential-named values masked. */
    private static String maskQuery(String uri) {
        int start = uri.indexOf('?');
        if (start < 0) return uri;
        int end = uri.indexOf('#', start);
        if (end < 0) end = uri.length();
        StringBuilder out = new StringBuilder(uri.length()).append(uri, 0, start + 1);
        for (int from = start + 1; from <= end; ) {
            int amp = uri.indexOf('&', from);
            int stop = amp < 0 || amp > end ? end : amp;
            int eq = uri.indexOf('=', from);
            if (eq > from && eq < stop && isCredentialParam(uri.substring(from, eq))) {
                out.append(uri, from, eq + 1).append(MASK);
            } else {
                out.append(uri, from, stop);
            }
            if (stop == end) break;
            out.append('&');
            from = stop + 1;
        }
        return out.append(uri, end, uri.length()).toString();
    }

    /**
     * Names whose value is a credential. The three the OAuth device flow and the package registries
     * actually use; the suffix forms ({@code access_token}, {@code X-Amz-Security-Token}, …) that
     * are the same secret under a longer name, with {@code _} or {@code -}; a pre-signed URL's
     * signature and credential ({@code X-Amz-Signature}, {@code X-Goog-Credential}, an Azure SAS
     * {@code sig}); and an API key however it is spelled.
     */
    private static boolean isCredentialParam(String name) {
        String n = name.toLowerCase(Locale.ROOT).replace('-', '_');
        return n.equals("token")
                || n.equals("code")
                || n.equals("client_secret")
                || n.equals("sig")
                || n.equals("apikey")
                || n.endsWith("_token")
                || n.endsWith("_secret")
                || n.endsWith("password")
                || n.endsWith("signature")
                || n.endsWith("credential")
                || n.endsWith("api_key");
    }
}
