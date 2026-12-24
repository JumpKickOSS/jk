// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.run;

/** Workload kind for scheduler executor selection: main-thread, a thread of its own, or CPU pool. */
public enum TaskKind {
    SYNC,
    IO,
    CPU
}
