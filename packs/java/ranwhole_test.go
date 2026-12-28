package javapack_test

import (
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// engineTemplate is a test engine of the project's own that finds one class, com.example.Plain, and
// whose execution is EXECUTE.
const engineTemplate = `package com.example;

import org.junit.platform.engine.EngineDiscoveryRequest;
import org.junit.platform.engine.EngineExecutionListener;
import org.junit.platform.engine.ExecutionRequest;
import org.junit.platform.engine.TestDescriptor;
import org.junit.platform.engine.TestEngine;
import org.junit.platform.engine.TestExecutionResult;
import org.junit.platform.engine.UniqueId;
import org.junit.platform.engine.support.descriptor.AbstractTestDescriptor;
import org.junit.platform.engine.support.descriptor.ClassSource;
import org.junit.platform.engine.support.descriptor.EngineDescriptor;

public class PlainEngine implements TestEngine {
    static class Node extends AbstractTestDescriptor {
        final Type type;

        Node(UniqueId id, Type type) {
            super(id, "Plain", type == Type.CONTAINER ? ClassSource.from(Plain.class) : null);
            this.type = type;
        }

        @Override
        public Type getType() {
            return type;
        }
    }

    @Override
    public String getId() {
        return "plain";
    }

    @Override
    public TestDescriptor discover(EngineDiscoveryRequest request, UniqueId id) {
        EngineDescriptor engine = new EngineDescriptor(id, "Plain Engine");
        boolean asked = request.getSelectorsByType(org.junit.platform.engine.discovery.ClassSelector.class).stream()
                .allMatch(c -> c.getClassName().equals("com.example.Plain"));
        if (!asked) return engine;
        Node type = new Node(id.append("class", "com.example.Plain"), TestDescriptor.Type.CONTAINER);
        type.addChild(new Node(type.getUniqueId().append("case", "works"), TestDescriptor.Type.TEST));
        engine.addChild(type);
        return engine;
    }

    @Override
    public void execute(ExecutionRequest request) {
        TestDescriptor engine = request.getRootTestDescriptor();
        EngineExecutionListener to = request.getEngineExecutionListener();
        to.executionStarted(engine);
        for (TestDescriptor type : engine.getChildren()) {
            TestDescriptor test = type.getChildren().iterator().next();
            EXECUTE
        }
        to.executionFinished(engine, TestExecutionResult.successful());
    }
}
`

const sessionTemplate = `package com.example;

import org.junit.platform.launcher.LauncherSession;
import org.junit.platform.launcher.LauncherSessionListener;

public class Licence implements LauncherSessionListener {
    @Override
    public void EVENT(LauncherSession session) {
        throw new IllegalStateException("no licence for this host");
    }
}
`

const passes = "to.executionStarted(type); to.executionStarted(test); to.executionFinished(test, TestExecutionResult.successful()); to.executionFinished(type, TestExecutionResult.successful());"

// TestJavaRunIsGreenOnlyWhenAllOfItFinished proves the rule of a test run: it is green only when
// every engine, container and test it found said it finished, or was skipped, and none failed. In
// each red row something else ended, with no failed test to say so; the reason given is the one
// that was thrown. In one JVM and as a queue the same.
func TestJavaRunIsGreenOnlyWhenAllOfItFinished(t *testing.T) {
	parallelRows(t)
	const res, java = "src/test/resources/", "src/test/java/com/example/"
	engine := func(execute string) map[string]string {
		return map[string]string{
			java + "Plain.java":       "package com.example;\n\npublic class Plain {}\n",
			java + "PlainEngine.java": strings.Replace(engineTemplate, "EXECUTE", execute, 1),
			res + "META-INF/services/org.junit.platform.engine.TestEngine": "com.example.PlainEngine\n",
		}
	}
	session := func(event string) map[string]string {
		return map[string]string{
			java + "Licence.java": strings.Replace(sessionTemplate, "EVENT", event, 1),
			res + "META-INF/services/org.junit.platform.launcher.LauncherSessionListener": "com.example.Licence\n",
		}
	}
	hook := func(status string) map[string]string {
		return map[string]string{java + "HookTest.java": `package com.example;

import org.junit.jupiter.api.Test;

class HookTest {
    @Test
    void leavesAHook() {
        Runtime.getRuntime().addShutdownHook(new Thread(() -> Runtime.getRuntime().halt(` + status + `)));
    }
}
`}
	}
	for _, c := range []struct {
		name  string
		files map[string]string
		did   string
		why   string
	}{
		{"an engine that cannot start", map[string]string{res + "junit-platform.properties": "junit.jupiter.execution.parallel.enabled=true\njunit.jupiter.execution.parallel.config.strategy=fixed\n"},
			"failed", "fixed.parallelism' must be set"},
		{"an engine that throws", engine(`if (engine != null) throw new IllegalStateException("no licence for this host");`), "failed", "no licence for this host"},
		{"an engine that fails after its tests", engine(passes + ` if (engine != null) throw new IllegalStateException("no licence for this host");`), "failed", "no licence for this host"},
		{"an engine that says it failed", engine(passes + ` to.executionFinished(engine, TestExecutionResult.failed(new IllegalStateException("no licence for this host"))); if (engine != null) return;`), "failed", "no licence for this host"},
		{"an engine that says it aborted", engine(`to.executionFinished(engine, TestExecutionResult.aborted(new IllegalStateException("no licence for this host"))); if (engine != null) return;`), "failed", "no licence for this host"},
		{"a class passed over", engine(""), "failed", "com.example.Plain"},
		{"a class that never ends", engine("to.executionStarted(type); to.executionStarted(test); to.executionFinished(test, TestExecutionResult.successful());"), "failed", "com.example.Plain"},
		{"a test that never ends", engine("to.executionStarted(type); to.executionStarted(test); to.executionFinished(type, TestExecutionResult.successful());"), "failed", "lost results"},
		{"a class skipped", engine(`to.executionSkipped(type, "not here");`), "ran", ""},
		{"an engine that passes", engine(passes), "ran", ""},
		{"a session listener that throws as it opens", session("launcherSessionOpened"), "failed", "no licence for this host"},
		{"a session listener that throws as it closes", session("launcherSessionClosed"), "failed", "no licence for this host"},
		{"a shutdown hook that exits 3", hook("3"), "failed", "exited 3"},
		{"a shutdown hook that exits 0", hook("0"), "ran", ""},
	} {
		for _, mode := range []struct{ name, toml string }{{"one JVM", ""}, {"pulled", "\n[java.test]\nclasses-per-jvm = 1\n"}} {
			t.Run(c.name+", "+mode.name, func(t *testing.T) {
				f := setup(t)
				dir := fixture(t)
				toml := strings.Replace(fixtureToml, "junit-jupiter = \"6.1.3\"\n", "junit-jupiter = \"6.1.3\"\njunit-platform-engine = \"org.junit.platform:junit-platform-engine:6.1.3\"\njunit-platform-launcher = \"org.junit.platform:junit-platform-launcher:6.1.3\"\n", 1)
				write(t, filepath.Join(dir, "jk.toml"), toml+mode.toml)
				for name, body := range c.files {
					write(t, filepath.Join(dir, filepath.FromSlash(name)), body)
				}
				b := newBuilder(t, f, dir)
				did, _ := b.build()
				expect(t, "build", did, map[string]string{"test": c.did})
				said := reasons(b)
				if c.did == "ran" {
					if len(said) != 0 {
						t.Errorf("a green run says %q", said)
					}
					return
				}
				if !strings.Contains(strings.Join(said, "\n"), c.why) {
					t.Errorf("the reason is not %q: %q", c.why, said)
				}
				// Nothing of it is kept: the same run again is as red.
				did, _ = b.build()
				expect(t, "build again", did, map[string]string{"test": "failed"})
			})
		}
	}
}

// reasons is what a build said failed: its red cases and its error diagnostics.
func reasons(b *builder) []string {
	var out []string
	for _, tc := range b.cases() {
		if tc.Outcome == protocol.TestFailed || tc.Outcome == protocol.TestAborted {
			out = append(out, strings.Join(tc.Test.Container, "/")+": "+tc.Message)
		}
	}
	for _, d := range b.diagnostics() {
		if d.Severity == protocol.SeverityError {
			out = append(out, d.Code+": "+d.Message)
		}
	}
	return out
}
