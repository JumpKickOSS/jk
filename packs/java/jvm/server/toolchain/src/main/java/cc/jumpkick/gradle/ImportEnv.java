// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.config.GlobalConfig;
import cc.jumpkick.host.ChildEnv;
import java.util.ArrayList;
import java.util.Collection;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;

/**
 * The environment {@code jk import} hands the project's own Gradle build while it reads the model:
 * what finding programs, the user's directories, temporary space, the locale and the network's
 * proxies take, and no more. The build is someone else's code, run to read its model; it gets
 * neither the caller's tokens nor any other variable of the shell unless the user names it in
 * their own configuration ({@code [import] env} in jk's config.toml, or {@code JK_IMPORT_ENV} in
 * the shell that runs jk). Files the build's tools read themselves stay where they are: Gradle's
 * user home ({@code gradle.properties} with a repository's login), {@code ~/.m2/settings.xml}.
 * jk's own secrets ({@link ChildEnv#withheld}) never pass, named or not.
 */
final class ImportEnv {

    /** The user-level variable naming more variables to pass, comma- or space-separated. */
    static final String ALLOW_ENV = "JK_IMPORT_ENV";

    /** Upper-cased: matched in any case, as Windows does (and proxies come in both spellings). */
    private static final Set<String> NAMES = Set.of(
            "PATH",
            "HOME",
            "USER",
            "LOGNAME",
            "TMPDIR",
            "TMP",
            "TEMP",
            "LANG",
            "LANGUAGE",
            "TZ",
            "JAVA_HOME",
            "GRADLE_USER_HOME",
            "HTTP_PROXY",
            "HTTPS_PROXY",
            "NO_PROXY",
            "ALL_PROXY",
            "XDG_CONFIG_HOME",
            "XDG_CACHE_HOME",
            "XDG_DATA_HOME",
            "XDG_STATE_HOME",
            "XDG_RUNTIME_DIR",
            // Windows: the system, the user's profile and the program directories.
            "SYSTEMROOT",
            "SYSTEMDRIVE",
            "WINDIR",
            "COMSPEC",
            "PATHEXT",
            "USERPROFILE",
            "USERNAME",
            "USERDOMAIN",
            "HOMEDRIVE",
            "HOMEPATH",
            "APPDATA",
            "LOCALAPPDATA",
            "PROGRAMDATA",
            "PROGRAMFILES",
            "PROGRAMFILES(X86)",
            "PROGRAMW6432",
            "NUMBER_OF_PROCESSORS",
            "PROCESSOR_ARCHITECTURE",
            "OS");

    private ImportEnv() {}

    /** {@link #of(Map, Collection)} with the user's {@code [import] env} and {@link #ALLOW_ENV}. */
    static Map<String, String> of(Map<String, String> caller) {
        List<String> allowed = new ArrayList<>(GlobalConfig.importEnv());
        String more = ChildEnv.get(caller, ALLOW_ENV);
        if (more != null) {
            for (String n : more.split("[,\\s]+")) {
                if (!n.isBlank()) allowed.add(n.strip());
            }
        }
        return of(caller, allowed);
    }

    /** The minimal part of {@code caller}, the names in {@code allowed} added, less jk's own secrets. */
    static Map<String, String> of(Map<String, String> caller, Collection<String> allowed) {
        Set<String> extra = new HashSet<>();
        for (String a : allowed) extra.add(a.toUpperCase(Locale.ROOT));
        Map<String, String> out = ChildEnv.map();
        caller.forEach((name, value) -> {
            String upper = name.toUpperCase(Locale.ROOT);
            boolean keep = NAMES.contains(upper) || upper.startsWith("LC_") || extra.contains(upper);
            if (keep && !ChildEnv.withheld(name)) ChildEnv.put(out, name, value);
        });
        return out;
    }
}
