// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;
import org.junit.platform.engine.EngineDiscoveryRequest;
import org.junit.platform.engine.ExecutionRequest;
import org.junit.platform.engine.TestDescriptor;
import org.junit.platform.engine.TestEngine;
import org.junit.platform.engine.TestExecutionResult;
import org.junit.platform.engine.TestSource;
import org.junit.platform.engine.UniqueId;
import org.junit.platform.engine.discovery.ClassSelector;
import org.junit.platform.engine.support.descriptor.AbstractTestDescriptor;
import org.junit.platform.engine.support.descriptor.ClassSource;
import org.junit.platform.engine.support.descriptor.EngineDescriptor;
import org.junit.platform.engine.support.descriptor.MethodSource;

/**
 * An engine that answers a scan with every spec it knows, whatever class name filter the request
 * holds, and names its tests only as it runs them, as Kotest 6 does; it honours class selectors
 * unless {@link #stoneDeaf}. Registered by a test's own loader, never for this module's suite.
 */
public final class DeafEngineFixture implements TestEngine {

    static final List<String> SPECS =
            List.of(OneSpec.class.getName(), TwoSpec.class.getName(), ThreeSpec.class.getName());

    static volatile boolean stoneDeaf;

    /** Answers a scan of the root with nothing, as Kotest 6.0 does, and class selectors as ever. */
    static volatile boolean mute;

    /** The classes the last request with class selectors named. */
    static volatile Set<String> asked = Set.of();

    @Override
    public String getId() {
        return "deaf";
    }

    @Override
    public TestDescriptor discover(EngineDiscoveryRequest request, UniqueId id) {
        Set<String> named = new LinkedHashSet<>();
        for (ClassSelector s : request.getSelectorsByType(ClassSelector.class)) named.add(s.getClassName());
        EngineDescriptor engine = new EngineDescriptor(id, "Deaf") {
            @Override
            public boolean mayRegisterTests() {
                return true;
            }
        };
        if (!named.isEmpty()) asked = Set.copyOf(named);
        if (mute && named.isEmpty()) return engine;
        for (String spec : SPECS) {
            if (!stoneDeaf && !named.isEmpty() && !named.contains(spec)) continue;
            engine.addChild(
                    new Node(id.append("spec", spec), spec, ClassSource.from(spec), TestDescriptor.Type.CONTAINER));
        }
        return engine;
    }

    @Override
    public void execute(ExecutionRequest request) {
        var listener = request.getEngineExecutionListener();
        TestDescriptor engine = request.getRootTestDescriptor();
        listener.executionStarted(engine);
        for (TestDescriptor spec : new ArrayList<>(engine.getChildren())) {
            listener.executionStarted(spec);
            for (String name : List.of("adds", "fails")) {
                Node test = new Node(
                        spec.getUniqueId().append("test", name),
                        name,
                        MethodSource.from(spec.getDisplayName(), name),
                        TestDescriptor.Type.TEST);
                spec.addChild(test);
                listener.dynamicTestRegistered(test);
                listener.executionStarted(test);
                boolean red = name.equals("fails") && spec.getDisplayName().equals(TwoSpec.class.getName());
                listener.executionFinished(
                        test,
                        red ? TestExecutionResult.failed(new AssertionError("red")) : TestExecutionResult.successful());
            }
            listener.executionFinished(spec, TestExecutionResult.successful());
        }
        listener.executionFinished(engine, TestExecutionResult.successful());
    }

    private static final class Node extends AbstractTestDescriptor {
        private final Type type;

        Node(UniqueId id, String name, TestSource source, Type type) {
            super(id, name, source);
            this.type = type;
        }

        @Override
        public Type getType() {
            return type;
        }

        @Override
        public boolean mayRegisterTests() {
            return type == Type.CONTAINER;
        }
    }
}

/** The deaf engine's specs. */
final class OneSpec {}

final class TwoSpec {}

final class ThreeSpec {}
