// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.engine.plugin.WorkerEnv;
import cc.jumpkick.host.Os;
import cc.jumpkick.model.EnvConfig;
import cc.jumpkick.model.JkBuild;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Set;
import java.util.TreeSet;

/**
 * What a test suite read of the caller's environment, and how that keys its result.
 *
 * <p>A test JVM fetches a variable of the shell running {@code jk} when it first looks it up; the
 * engine notes each name it hands over. The names (never the values) are kept with what the suite was
 * found to read ({@link SuiteReads.Discovered#env}), and from then on the suite's key carries, for
 * each, a digest of its value in the caller's shell now — or that it is unset, which keys as well:
 * setting it later runs the suite again. Two coarser facts key what no single name says: the suite
 * listed the environment's names ({@link Record#listed}: keyed on the names present, never on values
 * it did not read), or a test started a program, which reads the whole environment unseen ({@link
 * Record#whole}: keyed on every value). Both leave out the names that differ between two terminals of
 * one user ({@link #VOLATILE}) and the machine names jk hands every worker anyway ({@link
 * WorkerEnv#allowed}).
 *
 * <p>What the test JVM could not have been handed under the module's policy now (a name outside the
 * scope, or one it declares since) keys nothing, whatever an earlier run under another policy kept.
 * jk's own seed variable and credentials ({@link BuildEnv#withheld}) are never handed to a test JVM
 * from the caller's shell and key nothing: a read of one reads unset and is not recorded. A
 * credential the module forwards by name is held from launch, as any declared name is.
 */
public final class SuiteEnvReads {

    private SuiteEnvReads() {}

    /**
     * What one suite was found to read of the caller's environment: the variables it looked up by
     * name (unset ones too), whether it listed the names, whether it took the whole environment
     * (a test started a program). Names only; Windows names upper-cased, as Windows compares them.
     */
    public record Record(Set<String> names, boolean listed, boolean whole) {
        public static final Record NONE = new Record(Set.of(), false, false);

        public Record {
            Set<String> sorted = new TreeSet<>();
            for (String n : names) sorted.add(key(n));
            names = Set.copyOf(sorted);
        }

        /** This record with {@code more} added: a partial run adds to what the whole suite was found to read. */
        public Record with(Record more) {
            Set<String> all = new TreeSet<>(names);
            all.addAll(more.names());
            return new Record(all, listed || more.listed(), whole || more.whole());
        }

        /** The lines {@link SuiteReads} keeps this record as. */
        List<String> lines() {
            List<String> out = new ArrayList<>();
            for (String n : new TreeSet<>(names)) out.add(NAME_LINE + n);
            if (listed) out.add(LISTED_LINE);
            if (whole) out.add(WHOLE_LINE);
            return out;
        }

        /** {@code line} read into {@code into} when it is one of {@link #lines}'s; false otherwise. */
        static boolean read(String line, Set<String> names, boolean[] flags) {
            if (line.startsWith(NAME_LINE)) names.add(line.substring(NAME_LINE.length()));
            else if (line.equals(LISTED_LINE)) flags[0] = true;
            else if (line.equals(WHOLE_LINE)) flags[1] = true;
            else return false;
            return true;
        }
    }

    private static final String NAME_LINE = "env ";
    private static final String LISTED_LINE = "env-names";
    private static final String WHOLE_LINE = "env-all";

    /**
     * What a module's test JVMs may take of the caller's environment: nothing past the allow-list
     * and the declared names when {@code strict}; under a {@code scope}, only the names it matches.
     */
    public record Policy(boolean strict, List<String> scope, Set<String> declared) {
        public Policy {
            scope = List.copyOf(scope);
            Set<String> d = new TreeSet<>();
            for (String n : declared) d.add(key(n));
            declared = Set.copyOf(d);
        }

        /** No declaration, no scope, not strict: a test JVM may read any variable of the caller's. */
        public static final Policy NONE = new Policy(false, List.of(), Set.of());

        /** The policy {@code project}'s manifest sets. */
        public static Policy of(JkBuild project) {
            EnvConfig env = project.build().env();
            Set<String> declared = new LinkedHashSet<>(env.declared());
            for (var d : env.vars()) declared.add(d.name());
            for (var d : project.build().testEnvDecls()) declared.add(d.name());
            project.profiles()
                    .byName()
                    .values()
                    .forEach(p -> declared.addAll(p.env().keySet()));
            project.build()
                    .testSuites()
                    .values()
                    .forEach(s -> declared.addAll(s.settings().env().keySet()));
            return new Policy(env.strict(), env.scope(), declared);
        }

        /**
         * Whether the test JVM already holds {@code name} when it is set: jk's allow-list, a name
         * the module declares, or one set on every JVM. Such a read is no read of the caller's
         * shell: it is keyed as the declaration says, or deliberately not at all.
         */
        public boolean held(String name) {
            if (BuildEnv.refused(name)) return false;
            return declared.contains(key(name))
                    || WorkerEnv.allowed(name, Os.isWindows())
                    || WorkerEnv.alwaysComposed(name);
        }

        /** Whether a test JVM may see {@code name} of the caller's: every name, or under a scope only those it matches. */
        public boolean visible(String name) {
            String k = key(name);
            if (BuildEnv.withheld(k)) return false;
            if (scope.isEmpty()) return true;
            for (String pattern : scope) {
                String p = key(pattern);
                if (p.endsWith("*") ? k.startsWith(p.substring(0, p.length() - 1)) : k.equals(p)) return true;
            }
            return false;
        }
    }

    /**
     * The names that come and go, or change value, between two sessions of one user on one machine:
     * a new terminal tab, an ssh login, a multiplexer pane, another terminal program. Left out of the
     * name set a listing suite keys on and of the whole environment a suite that starts programs keys
     * on, and never recorded when a test reads one by name: Micronaut and Flyway list
     * the environment and read every value, which would otherwise key their suites on the terminal they
     * ran in. The cost, stated in docs/user/test.md: a test whose outcome depends on one of these
     * values (the terminal's {@code TERM}, the shell's {@code PWD}) can replay from another terminal.
     * Names only; a value never decides.
     *
     * <p>Measured (two sessions of one user, compared by name and value digest on the host): a login
     * over ssh on Windows, macOS and WSL changes {@code SSH_CLIENT} and {@code SSH_CONNECTION}; a
     * login shell against a plain one adds {@code MOTD_SHOWN} and moves {@code OLDPWD} and {@code
     * SHLVL}; the starship prompt sets a per-session {@code STARSHIP_SESSION_KEY}; JumpKick's own
     * shell hook keeps {@code __JK_*} per directory. The rest is what terminals, multiplexers and
     * desktop sessions document setting per window or login: the shell's per-command state, the
     * terminal's identity and size, the session bus and seat.
     */
    public static final Set<String> VOLATILE = Set.of(
            // the shell's per-command state
            "_",
            "PWD",
            "OLDPWD",
            "SHLVL",
            "PS1",
            "PROMPT",
            "MOTD_SHOWN",
            "MAIL",
            "STARSHIP_SESSION_KEY",
            // the terminal, its window and its colour switches
            "TERM",
            "COLORTERM",
            "TERM_PROGRAM",
            "TERM_PROGRAM_VERSION",
            "TERM_SESSION_ID",
            "TERMINAL_EMULATOR",
            "COLUMNS",
            "LINES",
            "WINDOWID",
            "VTE_VERSION",
            "WT_SESSION",
            "WT_PROFILE_ID",
            "LC_TERMINAL",
            "LC_TERMINAL_VERSION",
            "INSIDE_EMACS",
            "NO_COLOR",
            "FORCE_COLOR",
            "CLICOLOR",
            "CLICOLOR_FORCE",
            // multiplexers
            "TMUX",
            "TMUX_PANE",
            "STY",
            "WINDOW",
            // the login and the desktop session
            "GPG_TTY",
            "DESKTOP_SESSION",
            "GDMSESSION",
            "SESSION_MANAGER",
            "DBUS_SESSION_BUS_ADDRESS",
            "INVOCATION_ID",
            "JOURNAL_STREAM",
            "SECURITYSESSIONID",
            "WSL_INTEROP",
            "SESSIONNAME",
            "CLIENTNAME",
            // the shell itself: PowerShell rewrites its module path for the processes it starts, so a
            // jk run from PowerShell and one from cmd differ there (measured on Windows 11, PowerShell
            // 5.1); a launch with -ExecutionPolicy sets the preference for that session alone
            "PSMODULEPATH",
            "PSEXECUTIONPOLICYPREFERENCE");

    /**
     * The families of {@link #VOLATILE} names, by prefix: the ssh login ({@code SSH_CLIENT}, {@code
     * SSH_CONNECTION}, {@code SSH_TTY}, {@code SSH_AUTH_SOCK}), each terminal program's own window
     * and pane ids, an editor's terminal, macOS's per-login sockets, JumpKick's shell hook, and
     * Windows' per-drive directories ({@code =C:}).
     */
    static final List<String> VOLATILE_PREFIXES = List.of(
            "SSH_",
            "GNOME_TERMINAL_",
            "KONSOLE_",
            "KITTY_",
            "ALACRITTY_",
            "WEZTERM_",
            "ITERM_",
            "ZELLIJ",
            "VSCODE_",
            "Apple_PubSub_",
            "__CF",
            "XPC_",
            "__JK_",
            "=");

    /** Whether {@code name} comes and goes between two sessions of one user ({@link #VOLATILE}). */
    public static boolean volatileName(String name) {
        if (name.isEmpty() || VOLATILE.contains(name) || VOLATILE.contains(name.toUpperCase(Locale.ROOT))) return true;
        for (String prefix : VOLATILE_PREFIXES) {
            if (name.startsWith(prefix)) return true;
        }
        return false;
    }

    /** The names a listing keys on: those the module may see, less the volatile and the allow-listed, sorted. */
    public static List<String> keyedNames(Set<String> names, Policy policy) {
        Set<String> out = new TreeSet<>();
        for (String n : names) {
            if (policy.visible(n) && !volatileName(n) && !WorkerEnv.allowed(n, Os.isWindows())) out.add(key(n));
        }
        return new ArrayList<>(out);
    }

    /** {@code name} as the record keeps it: upper-cased on Windows, where case does not tell names apart. */
    static String key(String name) {
        return Os.isWindows() ? name.toUpperCase(Locale.ROOT) : name;
    }
}
