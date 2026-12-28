// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.io.File;
import java.util.List;
import java.util.Optional;
import org.junit.platform.engine.EngineDiscoveryRequest;
import org.junit.platform.engine.ExecutionRequest;
import org.junit.platform.engine.TestDescriptor;
import org.junit.platform.engine.TestEngine;
import org.junit.platform.engine.TestExecutionResult;
import org.junit.platform.engine.TestSource;
import org.junit.platform.engine.UniqueId;
import org.junit.platform.engine.discovery.ClassSelector;
import org.junit.platform.engine.discovery.ClasspathRootSelector;
import org.junit.platform.engine.support.descriptor.AbstractTestDescriptor;
import org.junit.platform.engine.support.descriptor.ClassSource;
import org.junit.platform.engine.support.descriptor.EngineDescriptor;
import org.junit.platform.engine.support.descriptor.FileSource;

/**
 * An engine whose tests are files, as Cucumber's: a scan of the root finds them, a class selector
 * does not, unless the engine is {@link #configured} to run them whatever it is asked ({@code
 * cucumber.features}). Registered by a test's own loader, never for this module's suite.
 */
public final class FeatureEngineFixture implements TestEngine {

    static volatile boolean configured;

    @Override
    public String getId() {
        return "features";
    }

    @Override
    public TestDescriptor discover(EngineDiscoveryRequest request, UniqueId id) {
        EngineDescriptor engine = new EngineDescriptor(id, "Features") {
            /** Cucumber's engine is its own source. */
            @Override
            public Optional<TestSource> getSource() {
                return Optional.of(ClassSource.from(FeatureEngineFixture.class));
            }
        };
        boolean scan = !request.getSelectorsByType(ClasspathRootSelector.class).isEmpty();
        boolean classes = !request.getSelectorsByType(ClassSelector.class).isEmpty();
        if (scan || (configured && classes)) {
            for (String name : List.of("one.feature", "two.feature")) engine.addChild(new Feature(id, name));
        }
        return engine;
    }

    @Override
    public void execute(ExecutionRequest request) {
        var listener = request.getEngineExecutionListener();
        TestDescriptor engine = request.getRootTestDescriptor();
        listener.executionStarted(engine);
        for (TestDescriptor feature : engine.getChildren()) {
            listener.executionStarted(feature);
            listener.executionFinished(feature, TestExecutionResult.successful());
        }
        listener.executionFinished(engine, TestExecutionResult.successful());
    }

    private static final class Feature extends AbstractTestDescriptor {
        Feature(UniqueId engine, String name) {
            super(engine.append("feature", name), name, FileSource.from(new File(name)));
        }

        @Override
        public Type getType() {
            return Type.TEST;
        }
    }
}
