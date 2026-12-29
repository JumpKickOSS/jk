// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import java.util.ArrayList;
import java.util.List;
import java.util.Locale;

/**
 * Whether a name reads as a credential's: jkd's own rule ({@code internal/secrets} {@code
 * LooksSecret}), for what jkd never sees, the properties of the user's Gradle and Maven settings. A
 * test of the pack holds the word lists to jkd's.
 */
public final class SecretNames {

    private static final List<String> SECRET_WORDS =
            List.of("TOKEN", "SECRET", "KEY", "PASSWORD", "PASSWD", "PASSPHRASE", "PASSCODE", "PASSWRD", "CREDENTIAL");

    /** These mark a name only as a word of its own: within a longer word they say something else. */
    private static final List<String> SHORT_WORDS = List.of(
            "AUTH", "OAUTH", "PWD", "PASS", "SSHPASS", "PGPASS", "PW", "PAT", "DSN", "CRED", "CREDS", "BEARER", "JWT",
            "PSK", "OTP", "TOTP", "SALT", "PIN");

    /** Before a final KEY that opens nothing: what a cache or a table files a thing under. */
    private static final List<String> LOOKUP_WORDS =
            List.of("CACHE", "FOREIGN", "INDEX", "PARTITION", "PUBLIC", "SHARD", "SORT");

    private SecretNames() {}

    public static boolean looksSecret(String name) {
        String upper = name.toUpperCase(Locale.ROOT);
        if (upper.equals("PWD") || upper.equals("OLDPWD") || upper.equals("SSH_AUTH_SOCK")) return false;
        List<String> words = words(name);
        return saysSecret(words) && !namesLookupKey(words);
    }

    /** Upper case, parted by separators and by a capital after a small letter. */
    private static List<String> words(String name) {
        List<String> words = new ArrayList<>();
        for (String word : name.split("[^\\p{L}\\p{Nd}]+|(?<=\\p{Ll})(?=\\p{Lu})")) {
            if (!word.isEmpty()) words.add(word.toUpperCase(Locale.ROOT));
        }
        return words;
    }

    private static boolean saysSecret(List<String> words) {
        for (String word : words) {
            if (SHORT_WORDS.contains(word) || SECRET_WORDS.stream().anyMatch(word::contains)) return true;
        }
        return false;
    }

    private static boolean namesLookupKey(List<String> words) {
        int n = words.size();
        if (n < 2 || !words.get(n - 1).equals("KEY") || !LOOKUP_WORDS.contains(words.get(n - 2))) return false;
        boolean remoteCache =
                n >= 3 && words.get(n - 2).equals("CACHE") && words.get(n - 3).equals("REMOTE");
        return !remoteCache && !saysSecret(words.subList(0, n - 1));
    }
}
