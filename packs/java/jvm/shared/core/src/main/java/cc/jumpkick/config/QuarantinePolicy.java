// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

/**
 * When a test class is quarantined on its own, the root's {@code [test] quarantine}: one that passed
 * on a re-run {@code flakes} times in its last {@code runs} runs.
 */
record QuarantinePolicy(int flakes, int runs) {

    /** Two re-run passes in a class's last twenty runs. */
    static final QuarantinePolicy DEFAULT = new QuarantinePolicy(2, 20);
}
