// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

/**
 * The test results report a {@code java:test} action writes and the host's test/collect reads:
 * {@value #FILE} in the action's results directory, one JSON object per line, each either
 * {@code {"case": <TestResult>}} or {@code {"container": <TestContainerResult>}} in the pack
 * contract's neutral test model.
 */
final class CaseReport {

    static final String FILE = "results.jsonl";

    private CaseReport() {}
}
