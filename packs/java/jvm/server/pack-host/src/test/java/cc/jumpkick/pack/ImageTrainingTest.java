// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;

/** Where and how an image's AOT cache is trained; the training itself is the image's end-to-end test. */
class ImageTrainingTest {

    private static final String PLATFORM = "linux/amd64";
    private static final ImageTraining.Base ELSEWHERE =
            new ImageTraining.Base("r.example/jre@sha256:0", PLATFORM, null);

    @TempDir
    Path dir;

    @Test
    void theBaseIsReadFromWhatJkdLaidOut() throws Exception {
        Files.writeString(
                dir.resolve("base.json"), "{\"image\":\"r.example/jre@sha256:0\",\"platform\":\"linux/amd64\"}\n");
        assertThat(ImageTraining.Base.read(dir)).isEqualTo(ELSEWHERE);
        Files.createDirectories(dir.resolve("root"));
        assertThat(ImageTraining.Base.read(dir).root()).isEqualTo(dir.resolve("root"));
    }

    /** The deepest java that starts here is the JVM; one that does not start is none. */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void theBasesJvmIsTheOneThatStarts() throws Exception {
        script(dir.resolve("root/usr/bin/java"), "exit 0");
        Path jvm = script(dir.resolve("root/usr/lib/jvm/jre/bin/java"), "exit 0");
        script(dir.resolve("root/usr/lib/jvm/other/jre/lib/bin/java"), "exit 1");
        assertThat(ImageTraining.findJava(dir.resolve("root"), Map.of())).isEqualTo(jvm);
        assertThat(ImageTraining.findJava(Files.createDirectories(dir.resolve("none")), Map.of()))
                .isNull();
    }

    @Test
    void withNoJvmAndNoEngineItSaysBoth() {
        assertThatThrownBy(() -> ImageTraining.train(
                        ELSEWHERE, program(Map.of(), Map.of("PATH", dir.toString()), null), dir, l -> {}))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("the JVM of r.example/jre@sha256:0 (linux/amd64) does not run on this host")
                .hasMessageContaining("no container engine (docker, podman, nerdctl) is on PATH")
                .hasMessageContaining("install one, or set aot-cache = false");
    }

    /** The first engine on the job's own PATH, not the daemon's. */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void theEngineIsTheJobs() throws Exception {
        script(dir.resolve("a/podman"), "");
        script(dir.resolve("b/docker"), "");
        String path = dir.resolve("a") + ":" + dir.resolve("b");
        assertThat(ImageTraining.engineOn(path))
                .isEqualTo(dir.resolve("b/docker").toString());
        assertThat(ImageTraining.engineOn(dir.resolve("a").toString()))
                .isEqualTo(dir.resolve("a/podman").toString());
        assertThat(ImageTraining.engineOn(null)).isNull();
    }

    /**
     * A container run's arguments are readable by every user of the host, and training settings may be
     * secrets: the values go in a file the engine reads, gone once the runs are over, and the engine
     * runs with the job's environment.
     */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void aContainerRunShowsNoValueAndLeavesNoFile() throws Exception {
        Path seen = Files.createDirectories(dir.resolve("seen"));
        String engine = script(
                        dir.resolve("engine"),
                        "echo \"$DOCKER_HOST $@\" >> '" + seen.resolve("argv") + "'\n"
                                + "case \"$*\" in *-XshowSettings*) echo ' os.arch = amd64'; exit 0;; esac\n"
                                + "while [ $# -gt 0 ]; do\n"
                                + "  [ \"$1\" = --env-file ] && cp -p \"$2\" '" + seen.resolve("file") + "'\n"
                                + "  shift\n"
                                + "done\n"
                                + "exit 3")
                .toString();
        Map<String, String> env = Map.of("TOKEN", " #not a comment=x", "CERT", "-----BEGIN-----\nabc");
        assertThatThrownBy(() -> ImageTraining.train(
                        ELSEWHERE,
                        program(env, Map.of("PATH", "/usr/bin:/bin", "DOCKER_HOST", "job"), engine),
                        dir,
                        l -> {}))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("exited 3");
        assertThat(Files.readString(seen.resolve("file"))).isEqualTo("TOKEN= #not a comment=x\n");
        assertThat(PosixFilePermissions.toString(Files.getPosixFilePermissions(seen.resolve("file"))))
                .isEqualTo("rw-------");
        String argv = Files.readString(seen.resolve("argv"));
        assertThat(argv).doesNotContain("not a comment").doesNotContain("BEGIN").doesNotContain("TOKEN");
        assertThat(argv.lines())
                .allMatch(l -> l.startsWith("job "))
                .anyMatch(l -> l.contains(" --platform linux/amd64 --name jk-aot-train-")
                        && l.contains(" --mount type=bind,source=" + dir.resolve("app") + ",target=/app")
                        && l.contains(" -w /app --env-file ")
                        && l.contains(" -e CERT r.example/jre@sha256:0 java ")
                        && l.endsWith(" -jar shop.jar"));
        try (var left = Files.list(dir.resolve("env"))) {
            assertThat(left).isEmpty();
        }
    }

    /** The probe's JVM must be the platform's; what else went wrong is said with the engine's words. */
    @Test
    void theProbeTakesOnlyTheImagesPlatform() {
        assertThat(ImageTraining.refusal("podman", "linux/amd64", 0, "    os.arch = amd64\n"))
                .isNull();
        assertThat(ImageTraining.refusal("docker", "linux/arm64", 0, "    os.arch = aarch64\n"))
                .isNull();
        assertThat(ImageTraining.refusal("podman", "linux/amd64", 0, "    os.arch = aarch64\n"))
                .contains("ran the arm64 JVM when asked for linux/amd64");
        assertThat(ImageTraining.refusal("docker", "linux/arm64", 1, "exec /usr/bin/java: exec format error\n"))
                .isEqualTo("docker on this host cannot run linux/arm64 programs (exec format error)");
        assertThat(ImageTraining.refusal("podman", "linux/amd64", 125, "Error: unauthorized\n"))
                .contains("linux/amd64")
                .contains("unauthorized");
    }

    /**
     * Code compiled for an emulator's CPU names features a real one lacks, and a JVM told to insist on
     * the cache refuses it whole: every switch the JVM has for it is turned off, and none it lacks,
     * since an unknown flag stops a JVM from starting.
     */
    @Test
    void emulatedTrainingTurnsOffEveryAotCodeSwitchTheJvmHas() {
        assertThat(ImageTraining.noCodeFlags("""
                     bool AOTAdapterCaching                        = false                {diagnostic} {ergonomic}
                     uint AOTCodeMaxSize                           = 10485760             {diagnostic} {default}
                     bool AOTStubCaching                           = false                {diagnostic} {ergonomic}
                     bool AbortVMOnAOTCodeFailure                  = false                {diagnostic} {default}
                """))
                .containsExactly("-XX:+UnlockDiagnosticVMOptions", "-XX:-AOTAdapterCaching", "-XX:-AOTStubCaching");
        assertThat(ImageTraining.noCodeFlags("     bool AOTClassLinking = false {product} {default}\n"))
                .isEmpty();
    }

    @Test
    void aValueNoLineCarriesGoesAnotherWay() {
        assertThat(ImageTraining.ContainerEnv.fitsFile("A", " #x = y")).isTrue();
        assertThat(ImageTraining.ContainerEnv.fitsFile("A", "")).isTrue();
        for (String value : List.of("a\nb", "a\rb", "a ", "a\t", "a\u00a0", "a\u0085", "x".repeat(70_000)))
            assertThat(ImageTraining.ContainerEnv.fitsFile("A", value)).isFalse();
        for (String name : List.of("", "#A", "A B", "A=B"))
            assertThatThrownBy(() -> ImageTraining.ContainerEnv.write(dir, Map.of(name, "x")))
                    .hasMessageContaining("cannot be given a variable named");
    }

    private ImageTraining.Program program(Map<String, String> env, Map<String, String> own, @Nullable String engine)
            throws IOException {
        Path app = Files.createDirectories(dir.resolve("app"));
        return new ImageTraining.Program(app, List.of(), List.of("-jar", "shop.jar"), env, own, engine);
    }

    private static Path script(Path file, String body) throws IOException {
        Files.createDirectories(file.getParent());
        Files.writeString(file, "#!/bin/sh\n" + body + "\n");
        Files.setPosixFilePermissions(file, PosixFilePermissions.fromString("rwxr-xr-x"));
        return file;
    }

    /** The checkout's path as it is: {@code -v} would split it at a colon, and {@code --mount} at a comma. */
    @Test
    void theProgramsPathMayHoldAColonOrAComma() throws Exception {
        ImageTraining.Containers podman = new ImageTraining.Containers("/usr/bin/podman", Map.of());
        ImageTraining.Containers docker = new ImageTraining.Containers("/usr/bin/docker", Map.of());
        assertThat(docker.mount(Path.of("/w/a:b/app"), false))
                .containsExactly("--mount", "type=bind,source=/w/a:b/app,target=/app");
        assertThat(podman.mount(Path.of("/w/a,\"b\"/app"), true))
                .containsExactly("--mount", "type=bind,\"source=/w/a,\"\"b\"\"/app\",target=/app,relabel=shared");
        // docker relabels for SELinux through -v alone.
        assertThat(docker.mount(Path.of("/w/app"), true)).containsExactly("-v", "/w/app:/app:z");
        assertThatThrownBy(() -> docker.mount(Path.of("/w/a:b/app"), true))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("/w/a:b/app");
    }
}
