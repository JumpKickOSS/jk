// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;

import java.net.URL;
import java.net.URLClassLoader;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.Iterator;
import java.util.List;
import java.util.Map;
import java.util.ServiceLoader;
import javax.tools.ToolProvider;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A data provider that gives no row in TestNG's dry run gives one, so that the engine lists its test.
 * TestNG is not on this module's class path: the types the listener touches are compiled here.
 */
class TestNgRowsTest {

    private static final Map<String, String> TESTNG = Map.of(
            "ITestNGListener", "public interface ITestNGListener {}",
            "IDataProviderMethod", "public interface IDataProviderMethod {}",
            "ITestContext", "public interface ITestContext {}",
            "ConstructorOrMethod",
                    "public class ConstructorOrMethod { public java.lang.reflect.Method getMethod() { try {"
                            + " return String.class.getMethod(\"replace\", char.class, char.class); }"
                            + " catch (NoSuchMethodException e) { throw new IllegalStateException(e); } } }",
            "ITestNGMethod", "public interface ITestNGMethod { ConstructorOrMethod getConstructorOrMethod(); }",
            "IDataProviderInterceptor",
                    "public interface IDataProviderInterceptor extends ITestNGListener {"
                            + " java.util.Iterator<Object[]> intercept(java.util.Iterator<Object[]> rows,"
                            + " IDataProviderMethod provider, ITestNGMethod method, ITestContext context); }",
            "TwoParameters",
                    "public class TwoParameters implements ITestNGMethod {"
                            + " public ConstructorOrMethod getConstructorOrMethod() { return new ConstructorOrMethod(); } }");

    @Test
    void anEmptyProviderGivesOneRowInADryRunAlone(@TempDir Path tmp) throws Exception {
        Path root = Files.createDirectories(tmp.resolve("classes"));
        List<String> args = new ArrayList<>(List.of("-proc:none", "-d", root.toString()));
        for (Map.Entry<String, String> type : TESTNG.entrySet()) {
            args.add(Files.writeString(tmp.resolve(type.getKey() + ".java"), "package org.testng; " + type.getValue())
                    .toString());
        }
        assertThat(ToolProvider.getSystemJavaCompiler().run(null, null, null, args.toArray(String[]::new)))
                .isZero();
        Thread thread = Thread.currentThread();
        ClassLoader before = thread.getContextClassLoader();
        try (URLClassLoader testng = new URLClassLoader(new URL[] {root.toUri().toURL()}, before)) {
            thread.setContextClassLoader(testng);
            TestNgRows.install();
            Object listener = ServiceLoader.load(testng.loadClass("org.testng.ITestNGListener"))
                    .iterator()
                    .next();

            assertThat(rows(testng, listener, List.of())).isEmpty();
            System.setProperty("testng.mode.dryrun", "true");
            assertThat(rows(testng, listener, List.of())).containsExactly(Arrays.asList(null, null));
            assertThat(rows(testng, listener, List.<Object[]>of(new Object[] {'a', 'b'})))
                    .containsExactly(List.of('a', 'b'));
        } finally {
            System.clearProperty("testng.mode.dryrun");
            thread.setContextClassLoader(before);
        }
    }

    @Test
    void aClassPathWithoutTestNgKeepsItsLoader() {
        ClassLoader before = Thread.currentThread().getContextClassLoader();
        TestNgRows.install();
        assertThat(Thread.currentThread().getContextClassLoader()).isSameAs(before);
    }

    private static List<List<Object>> rows(ClassLoader testng, Object listener, List<Object[]> given) throws Exception {
        Object method =
                testng.loadClass("org.testng.TwoParameters").getConstructor().newInstance();
        Iterator<?> rows = (Iterator<?>) testng.loadClass("org.testng.IDataProviderInterceptor")
                .getMethods()[0]
                .invoke(listener, given.iterator(), null, method, null);
        List<List<Object>> out = new ArrayList<>();
        while (rows.hasNext()) out.add(Collections.unmodifiableList(Arrays.asList((Object[]) rows.next())));
        return out;
    }
}
