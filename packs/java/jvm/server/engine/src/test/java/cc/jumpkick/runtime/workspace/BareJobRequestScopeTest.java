// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.workspace;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compile.JavaCompilerHost;
import cc.jumpkick.config.IoLedger;
import cc.jumpkick.config.Request;
import cc.jumpkick.config.RequestScope;
import cc.jumpkick.engine.plugin.JobWorkers;
import cc.jumpkick.engine.plugin.WorkerScope;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.SysProps;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Objects;
import java.util.stream.Collectors;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * A build under a job's request with no worker scope open (an in-process caller, a harness) is still
 * one request: the forecast's compile scope narrows where forks register, not which request the work
 * serves, so the module list is built once for the whole build.
 *
 * <p>The fixture locks against a loopback repository serving the JUnit Platform it is given, in a
 * store and local repository of its own: the fast tier reaches no remote, and what an earlier run
 * left in the host's shared pool or {@code ~/.m2} is not what makes it pass.
 */
@SysProps.TempRoots({"jk.env.JK_STORE_DIR", "jk.m2.local"})
class BareJobRequestScopeTest {

    /** Two modules and the compile goal reach the forecast and a compile per module, and no more. */
    private static final List<String> MODULES = List.of("a", "b");

    @TempDir
    Path tmp;

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    @AfterEach
    void clear() {
        RequestScope.clearAll();
    }

    /**
     * The compile scope a forecast opens charges its forks to an id of its own and ends them with
     * the call, while its work stays in the job's request scope.
     */
    @Test
    void a_compile_scope_opened_under_a_bare_job_request_stays_in_the_jobs_request_scope() {
        Request.of(4_243L, new IoLedger()).run(() -> {
            RequestScope job = RequestScope.current();
            JavaCompilerHost.scoped(() -> {
                WorkerScope compile = Objects.requireNonNull(WorkerScope.current(), "a compile scope");
                assertThat(compile.id()).isNegative();
                assertThat(JobWorkers.currentRequestId()).isEqualTo(compile.id());
                assertThat(RequestScope.current()).isSameAs(job);
                return null;
            });
        });
    }

    private Path workspace() throws Exception {
        Path workspace = Files.createDirectories(tmp.resolve("ws"));
        String members = MODULES.stream().map(name -> "\"" + name + "\"").collect(Collectors.joining(", "));
        Files.writeString(workspace.resolve("jk.toml"), """
                name = "root"
                version = "1"

                [java]
                group = "example"
                version = 25

                [workspace]
                members = [%s]
                """.formatted(members));
        for (String name : MODULES) {
            Path module = Files.createDirectories(workspace.resolve(name));
            Files.createDirectories(module.resolve("src/main/java"));
            Files.writeString(module.resolve("jk.toml"), """
                    name = "%s"
                    version = "1"

                    [java]
                    group = "example"
                    version = 25
                    """.formatted(name));
        }
        return workspace;
    }
}
