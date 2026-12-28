// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.ProcessEnv;
import java.util.Map;
import org.junit.jupiter.api.Test;

/**
 * What a project/* request starts (Gradle, git) gets the host's environment with the proxies the
 * request carries: its asker's, which the host's own environment does not name.
 */
class AskersProxiesTest {

    @Test
    void the_requests_proxies_are_laid_over_the_hosts_environment() {
        Map<String, String> env = PackHostMain.proxied(
                Map.of("env", Map.of("HTTPS_PROXY", "http://proxy.corp:3128", "no_proxy", "localhost")));

        assertThat(env).containsAllEntriesOf(Map.of("HTTPS_PROXY", "http://proxy.corp:3128", "no_proxy", "localhost"));
        assertThat(env.keySet()).containsAll(ProcessEnv.all().keySet());
    }

    @Test
    void a_request_with_none_changes_nothing() {
        assertThat(PackHostMain.proxied(Map.of())).isEqualTo(ProcessEnv.all());
    }
}
