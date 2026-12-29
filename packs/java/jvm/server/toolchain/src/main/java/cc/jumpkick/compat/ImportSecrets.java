// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.discovery.GradleProbe;
import cc.jumpkick.host.DomXml;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.SafeUri;
import cc.jumpkick.host.SecretNames;
import cc.jumpkick.m2.MavenSettings;
import java.io.IOException;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.util.Base64;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Properties;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.w3c.dom.Element;

/**
 * The secrets of whoever imports a build, which the import must write nowhere. It evaluates the
 * build, and a build reads the person's own settings: a password of {@code gradle.properties} in
 * Gradle's user home, of {@code settings.xml} or of the environment can stand in any value the
 * evaluated build has (a repository's URL, a test's environment, a compiler or JVM argument, a
 * manifest attribute). What is secret is what a name that {@link SecretNames reads as a
 * credential's} holds there, and the logins of the URLs in them; any other value is imported as it is.
 */
public final class ImportSecrets {

    /** A shorter value is in too much that is no secret: jkd's own floor ({@code secrets.MinLength}). */
    private static final int MIN_LENGTH = 6;

    /** From this length on a value is looked for within a word too. */
    private static final int LONG = 8;

    private static final Pattern BASIC = Pattern.compile("(?i)\\bBasic\\s+([A-Za-z0-9+/]{8,}={0,2})");

    /** What each secret is, for the report: {@code nexusPassword of gradle.properties}. */
    private final Map<String, String> origins = new LinkedHashMap<>();

    private ImportSecrets() {}

    /** Those of the request being served: its environment, its Gradle user home and its settings.xml. */
    public static ImportSecrets current() {
        return of(BuildEnv.callerEnv(), GradleProbe.gradleUserHome(), MavenSettings.settingsFiles(BuildEnv::get));
    }

    static ImportSecrets of(Map<String, String> env, Path gradleUserHome, List<Path> settings) {
        ImportSecrets out = new ImportSecrets();
        env.forEach((name, value) -> out.add(name, value, "the environment"));
        out.gradle(gradleUserHome.resolve("gradle.properties"));
        settings.forEach(out::maven);
        return out;
    }

    private void gradle(Path file) {
        Properties read = new Properties();
        try (var in = Files.newInputStream(file)) {
            read.load(in);
        } catch (NoSuchFileException none) {
            return;
        } catch (IOException | IllegalArgumentException unread) {
            // Gradle reads the same file and says what is wrong with it.
            Log.warn("import: " + file + " is not read: " + unread.getClass().getSimpleName());
            return;
        }
        for (String name : read.stringPropertyNames()) add(name, read.getProperty(name), "gradle.properties");
    }

    private void maven(Path file) {
        try (var in = Files.newInputStream(file)) {
            settings(DomXml.parse(in).getDocumentElement());
        } catch (NoSuchFileException none) {
            Log.debug("import: no " + file);
        } catch (IOException unread) {
            Log.warn("import: " + file + " is not read: " + unread.getClass().getSimpleName());
        }
    }

    /** Every element of settings.xml that holds a text, and its {@code <property><name><value>} pairs. */
    private void settings(Element e) {
        List<Element> children = DomXml.childElements(e);
        if (children.isEmpty()) {
            String name = e.getTagName();
            add(name, MavenSettings.expand(e.getTextContent().strip()).value(), "settings.xml");
            return;
        }
        String named = DomXml.childText(e, "name");
        String value = DomXml.childText(e, "value");
        if (named != null && value != null) {
            add(named.strip(), MavenSettings.expand(value.strip()).value(), "settings.xml");
        }
        for (Element child : children) settings(child);
    }

    private void add(String name, String value, String where) {
        String origin = name + " of " + where;
        if (SecretNames.looksSecret(name) || name.equalsIgnoreCase("Authorization")) secret(value.strip(), origin);
        Matcher url = Pattern.compile("://([^\\s/?#@]*:)?([^\\s/?#@]+)@").matcher(value);
        while (url.find()) secret(url.group(2), "the login in " + origin);
    }

    private void secret(String value, String origin) {
        // A directory every path of the build is under is no secret, whatever its variable's name.
        if (value.length() < MIN_LENGTH || System.getProperty("user.home").startsWith(value)) return;
        origins.putIfAbsent(value, origin);
        origins.putIfAbsent(URLEncoder.encode(value, StandardCharsets.UTF_8), origin);
    }

    /** {@code text} with no secret and no URL's login in it, for the report and every message. */
    public String shown(String text) {
        String out = SafeUri.inText(text);
        // The longest first: a secret can be a part of another.
        for (String secret : origins.keySet().stream()
                .sorted(Comparator.comparingInt(String::length).reversed())
                .toList()) {
            for (int at = find(out, secret, 0); at >= 0; at = find(out, secret, at + SafeUri.MASK.length())) {
                out = out.substring(0, at) + SafeUri.MASK + out.substring(at + secret.length());
            }
        }
        return out;
    }

    /**
     * {@code toml}, the manifest {@code file}, without the logins in its URLs and without every value
     * that holds a secret; {@code report} gets a row for each. A coordinate is none: what a build is
     * named and what it depends on is no one's setting.
     */
    String without(String toml, String file, ImportReport.Builder report) {
        return TomlEdits.apply(toml, (key, value) -> {
            String kept = SafeUri.inText(value);
            if (!kept.equals(value)) report.warning(loginLeftOut(file, key, kept));
            if (key.contains("dependencies") || key.startsWith("project.")) return kept;
            String origin = origin(kept);
            if (origin == null) return kept;
            report.warning(
                    file + ": " + shown(key) + " is left out: it holds " + origin + ", and jk.toml holds no secret");
            return null;
        });
    }

    private static String loginLeftOut(String file, String key, String url) {
        int table = key.indexOf("repositories.");
        if (table < 0) return file + ": " + key + " is written without the login in its URL";
        String name = key.substring(table + "repositories.".length()).replaceAll("\\.url$", "");
        return "repository " + name + " is written without the login in its URL; `jk repo login " + name + " --url "
                + url + "` stores one";
    }

    /** What the secret {@code value} holds is, or null when it holds none. */
    private @Nullable String origin(String value) {
        for (Map.Entry<String, String> e : origins.entrySet()) {
            if (find(value, e.getKey(), 0) >= 0) return e.getValue();
        }
        Matcher basic = BASIC.matcher(value);
        while (basic.find()) {
            try {
                String login = new String(Base64.getDecoder().decode(basic.group(1)), StandardCharsets.UTF_8);
                String origin = origin(login);
                if (origin != null) return origin;
            } catch (IllegalArgumentException notBase64) {
                Log.debug("import: a Basic value that is no base64");
            }
        }
        return null;
    }

    /** Where {@code secret} is in {@code text} from {@code from} on: a short one only as a word of its own. */
    private static int find(String text, String secret, int from) {
        for (int at = text.indexOf(secret, from); at >= 0; at = text.indexOf(secret, at + 1)) {
            int end = at + secret.length();
            if (secret.length() >= LONG
                    || (at == 0 || !Character.isLetterOrDigit(text.charAt(at - 1)))
                            && (end == text.length() || !Character.isLetterOrDigit(text.charAt(end)))) return at;
        }
        return -1;
    }
}
