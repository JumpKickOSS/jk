// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.wire;

/**
 * Resolves the on-disk identity of the engine for a given state directory: a short key
 * derived from the resolved, absolute state-dir path, and the socket/lock/pid/log files under it.
 *
 * <p>Keying off the state dir (rather than a fixed machine-wide name) means a different {@code
 * JK_HOME}/{@code JK_STATE_DIR} naturally gets its own engine, and every invocation that resolves the
 * same state dir naturally shares one — see {@code docs/contributors/architecture.md}.
 *
 * <p>The artifact store ({@code JK_STORE_DIR}) is part of the identity for the same reason. Without it,
 * an invocation asking for a different store silently reused an engine already bound to another one and
 * the setting did nothing — measured before closed this: {@code /proc/<engine>/environ} carried
 * no {@code JK_STORE_DIR} at all. The state dir alone is not enough, because two invocations can share
 * a state dir while disagreeing about where downloads belong.
 *
 * <p>On Windows the kind of logon is part of it too: an engine started from an ssh logon
 * cannot reach the desktop's credential vault, so a desktop command is never served by one, nor an
 * ssh command by the desktop's.
 */
public final class EnginePaths {

    private EnginePaths() {}

    /**
     * Resolve against the live {@link JkDirs} (honors {@code JK_HOME}/{@code JK_STATE_DIR}/{@code
     * JK_STORE_DIR}).
     */
    /**
     * Set to a true value, a client in this process may use an engine already serving but never
     * starts or takes one over. The launcher sets it for every fast-tier test JVM: a test that needs
     * a real engine is an integration test.
     */
    public static final String NO_SPAWN_ENV = "JK_ENGINE_NO_SPAWN";
}
