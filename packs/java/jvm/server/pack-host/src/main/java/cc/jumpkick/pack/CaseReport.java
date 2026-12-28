// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

/**
 * The test results report a {@code java:test} action writes: {@value #FILE} in the action's
 * results directory, in the neutral report format jkd reads itself ({@code jk:jsonl}, {@link
 * Planner#REPORT_FORMAT}), one line per case, container or warning: {@code {"type": "test-case",
 * "result": <TestResult>}}, {@code {"type": "test-container", "result": <TestContainerResult>}} or
 * {@code {"type": "diagnostic", "diagnostic": <Diagnostic>}}. jkd reads it
 * line by line; through test/collect the whole report went back to jkd in one message, 31 MB for
 * commons-lang's 85,502 cases and past the line bound for more.
 */
final class CaseReport {

    static final String FILE = "results.jsonl";

    private CaseReport() {}
}
