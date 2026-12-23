// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.run.ContextPropagator;

/**
 * Reading each {@code jk.toml} as the one project it declares, its {@code [workspace] members} left
 * aside. A caller handed the workspace's members one by one (the pack host, by jkd, which reads
 * the list and applies its {@code exclude}) reads this way: the model then neither walks the
 * workspace again nor refuses a root that is a project beside its members.
 */
public final class ProjectAlone {

    private static final ScopedValue<Boolean> ALONE = ScopedValue.newInstance();

    static {
        ContextPropagator.carry(ALONE);
    }

    private ProjectAlone() {}

    /** A body run with every manifest read alone. */
    @FunctionalInterface
    public interface Body<T> {
        T run() throws Exception;
    }

    /** {@code body}'s result, every manifest it reads read alone. */
    public static <T> T reading(Body<T> body) throws Exception {
        return ScopedValue.where(ALONE, true).call(body::run);
    }

    /** True while a {@link #reading} call runs, on its threads and those it hands work to. */
    static boolean active() {
        return ContextPropagator.get(ALONE) != null;
    }
}
