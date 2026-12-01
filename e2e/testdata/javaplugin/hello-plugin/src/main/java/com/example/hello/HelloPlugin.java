package com.example.hello;

import cc.jumpkick.plugin.Plugin;
import cc.jumpkick.plugin.PluginManifest;
import cc.jumpkick.plugin.ProtocolWriter;
import cc.jumpkick.plugin.build.BuildPlugin;
import cc.jumpkick.plugin.build.BuildPluginContext;
import cc.jumpkick.plugin.build.BuildPluginHarness;
import cc.jumpkick.plugin.build.In;
import cc.jumpkick.plugin.build.TaskExec;
import cc.jumpkick.plugin.build.TaskSpec;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.util.List;

/** Writes greeting.txt into the consumer's resources; every load of the class leaves a mark. */
public final class HelloPlugin implements Plugin, BuildPlugin {

    static {
        // The test's evidence that this plugin's code ran (it must not, untrusted): one line per
        // JVM that loaded the class, in the fork's user.home.
        try {
            Files.writeString(
                    Path.of(System.getProperty("user.home"), "hello-plugin-ran"),
                    "loaded\n",
                    StandardCharsets.UTF_8,
                    StandardOpenOption.CREATE,
                    StandardOpenOption.APPEND);
        } catch (IOException e) {
            throw new IllegalStateException(e);
        }
    }

    @Override
    public PluginManifest manifest() {
        return new PluginManifest("hello", "##HELLO:");
    }

    @Override
    public int run(List<String> args, ProtocolWriter out) throws Exception {
        return BuildPluginHarness.run(this, args, out);
    }

    @Override
    public void register(BuildPluginContext ctx) {
        ctx.task(TaskSpec.named("hello-greeting")
                .inputs(In.config())
                .outputs("res")
                .contributesResources("res")
                .run(HelloPlugin::writeGreeting));
    }

    private static void writeGreeting(TaskExec exec) throws Exception {
        String greeting = exec.config().stringOpt("greeting").orElse("hello");
        Files.writeString(exec.outputDir("res").resolve("greeting.txt"), greeting + "\n", StandardCharsets.UTF_8);
        exec.label("greeting.txt: " + greeting);
    }
}
