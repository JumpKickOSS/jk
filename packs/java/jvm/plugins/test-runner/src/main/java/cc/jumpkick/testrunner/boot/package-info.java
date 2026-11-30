// SPDX-License-Identifier: Apache-2.0

/**
 * The one class of jk's on a test JVM's class path: it starts jk's test runner in a loader below
 * the tests' own, so the runner and the JUnit Platform jars jk adds stay out of the tests' view. JDK
 * classes only.
 */
@NullMarked
package cc.jumpkick.testrunner.boot;

import org.jspecify.annotations.NullMarked;
