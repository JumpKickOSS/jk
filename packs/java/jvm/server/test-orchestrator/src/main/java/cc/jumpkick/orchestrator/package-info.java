// SPDX-License-Identifier: Apache-2.0
/**
 * The code that judges a suite: how the runner's event stream is counted, when a run that ended
 * short is red, when an empty discovery or a {@code --class} that matched nothing fails, which
 * failures a retry answers, which of a suite's recorded reads count as its inputs, which suites a
 * run runs, which classes a discovery fork listed, which tags a test class carries, what each test
 * class's static cone holds, and the listener and failure text it hands on.
 */
@NullMarked
package cc.jumpkick.orchestrator;

import org.jspecify.annotations.NullMarked;
