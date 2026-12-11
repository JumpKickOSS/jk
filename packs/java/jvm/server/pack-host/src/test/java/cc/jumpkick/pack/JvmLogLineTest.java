// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** Which lines a test JVM prints are HotSpot's own logging, as JDK 25 prints them. */
class JvmLogLineTest {

    @ParameterizedTest
    @CsvSource(
            delimiter = '|',
            value = {
                // JFR's periodic task in a JVM out of Metaspace, once a second.
                "[99.269s][warning][jfr,system] Error in Periodic task: Metaspace|true",
                "[0.412s][info][gc] GC(3) Pause Full (System.gc()) 4M->1M(16M) 3.210ms|true",
                "[0.006s][info   ][gc,init] Version: 25.0.4.1+1-LTS|true",
                "[1234ms][error][os,thread] Failed to start thread|true",
                // A test's own lines, the runner's and HotSpot's unlogged reports are not.
                "##JKT:{\"event\":\"started\"}|false",
                "# java.lang.OutOfMemoryError: Metaspace|false",
                "Exception in thread \"jk-test-runner\" java.lang.BootstrapMethodError: x|false",
                "[main] INFO com.example.App - started|false",
                "[0.5s] progress|false",
                "'  [0.412s][info][gc] indented'|false",
            })
    void readsHotSpotLogging(String line, boolean jvm) {
        assertThat(JvmLogLine.is(line)).as(line).isEqualTo(jvm);
    }
}
