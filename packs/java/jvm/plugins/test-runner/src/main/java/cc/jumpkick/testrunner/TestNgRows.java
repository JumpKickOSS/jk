// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.DataOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.lang.reflect.Method;
import java.net.URL;
import java.net.URLConnection;
import java.net.URLStreamHandler;
import java.nio.charset.StandardCharsets;
import java.util.Collections;
import java.util.Enumeration;
import java.util.Iterator;
import java.util.List;

/**
 * Lists the TestNG tests whose data provider has its rows only once the class is set up. The TestNG
 * engine lists a class by a dry run of TestNG, which calls the data providers and none of the
 * configuration methods; a method given no row is not listed, and the engine runs what it listed.
 * Cucumber's {@code AbstractTestNGCucumberTests} makes its scenarios in a {@code @BeforeClass}, so
 * none of them ran, where Maven and Gradle, which list nothing, run them all. In a dry run, a data
 * provider that gives nothing gives one empty row here, which lists the method; the run itself asks
 * the provider again.
 *
 * <p>TestNG takes a listener as a service of the context loader. The listener is TestNG's {@code
 * IDataProviderInterceptor} (TestNG 7.3 and later), a type jk does not compile against, so its class
 * is written here: a constructor, and one method that calls {@link #atLeastOne}.
 */
public final class TestNgRows {

    private TestNgRows() {}

    private static final String INTERCEPTOR = "org/testng/IDataProviderInterceptor";
    private static final String LISTENER = "cc/jumpkick/testrunner/TestNgRowsListener";
    private static final String SERVICE = "META-INF/services/org.testng.ITestNGListener";

    /** Gives this thread's context loader the listener, where TestNG on it takes one. */
    static void install() {
        Thread thread = Thread.currentThread();
        ClassLoader current = thread.getContextClassLoader();
        if (current != null && current.getResource(INTERCEPTOR + ".class") != null) {
            thread.setContextClassLoader(new Listening(current));
        }
    }

    /** {@code rows}, or in a dry run one of nulls where there is none, as wide as {@code testNgMethod} takes. */
    public static Iterator<Object[]> atLeastOne(Iterator<Object[]> rows, Object testNgMethod)
            throws ReflectiveOperationException {
        if (!Boolean.getBoolean("testng.mode.dryrun") || rows.hasNext()) return rows;
        ClassLoader testng = testNgMethod.getClass().getClassLoader();
        Object member = Class.forName("org.testng.ITestNGMethod", false, testng)
                .getMethod("getConstructorOrMethod")
                .invoke(testNgMethod);
        Method method = (Method) member.getClass().getMethod("getMethod").invoke(member);
        return List.<Object[]>of(new Object[method.getParameterCount()]).iterator();
    }

    /** The runner's loader with the listener and its registration; {@link TestThread} knows it by its name. */
    private static final class Listening extends ClassLoader {

        Listening(ClassLoader parent) {
            super(parent.getName(), parent);
        }

        @Override
        protected Class<?> findClass(String name) throws ClassNotFoundException {
            if (!name.equals(LISTENER.replace('/', '.'))) throw new ClassNotFoundException(name);
            try {
                byte[] bytes = listener();
                return defineClass(name, bytes, 0, bytes.length);
            } catch (IOException e) {
                throw new ClassNotFoundException(name, e);
            }
        }

        @Override
        protected Enumeration<URL> findResources(String name) throws IOException {
            if (!name.equals(SERVICE)) return Collections.emptyEnumeration();
            byte[] line = LISTENER.replace('/', '.').getBytes(StandardCharsets.UTF_8);
            return Collections.enumeration(List.of(new URL(null, "jk:" + name, new URLStreamHandler() {
                @Override
                protected URLConnection openConnection(URL url) {
                    return new URLConnection(url) {
                        @Override
                        public void connect() {}

                        @Override
                        public InputStream getInputStream() {
                            return new ByteArrayInputStream(line);
                        }
                    };
                }
            })));
        }
    }

    /**
     * The class file of {@code public class TestNgRowsListener implements IDataProviderInterceptor},
     * whose {@code intercept(rows, provider, method, context)} returns {@code atLeastOne(rows, method)}.
     */
    private static byte[] listener() throws IOException {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        DataOutputStream out = new DataOutputStream(bytes);
        out.writeInt(0xCAFEBABE);
        out.writeInt(52); // Java 8, the oldest any TestNG runs on
        out.writeShort(20);
        type(out, 1, LISTENER); // and 2
        type(out, 3, "java/lang/Object"); // and 4
        type(out, 5, INTERCEPTOR); // and 6
        type(out, 7, "cc/jumpkick/testrunner/TestNgRows"); // and 8
        text(out, "Code"); // 9
        text(out, "<init>"); // 10
        text(out, "()V"); // 11
        text(out, "intercept"); // 12
        text(
                out, // 13
                "(Ljava/util/Iterator;Lorg/testng/IDataProviderMethod;Lorg/testng/ITestNGMethod;"
                        + "Lorg/testng/ITestContext;)Ljava/util/Iterator;");
        text(out, "atLeastOne"); // 14
        text(out, "(Ljava/util/Iterator;Ljava/lang/Object;)Ljava/util/Iterator;"); // 15
        pair(out, 12, 10, 11); // 16: <init>()V
        pair(out, 10, 4, 16); // 17: Object.<init>
        pair(out, 12, 14, 15); // 18: atLeastOne's name and type
        pair(out, 10, 8, 18); // 19: TestNgRows.atLeastOne
        for (int s : new int[] {0x21, 2, 4, 1, 6, 0, 2}) out.writeShort(s); // public class, one interface, two methods
        method(out, 10, 11, 1, 1, new int[] {0x2A, 0xB7, 0, 17, 0xB1}); // aload_0, invokespecial 17, return
        method(out, 12, 13, 2, 5, new int[] {0x2B, 0x2D, 0xB8, 0, 19, 0xB0
        }); // aload_1, aload_3, invokestatic 19, areturn
        out.writeShort(0);
        return bytes.toByteArray();
    }

    private static void text(DataOutputStream out, String value) throws IOException {
        out.writeByte(1);
        out.writeUTF(value);
    }

    /** The name of a class at {@code index} and, after it, the class. */
    private static void type(DataOutputStream out, int index, String name) throws IOException {
        text(out, name);
        out.writeByte(7);
        out.writeShort(index);
    }

    private static void pair(DataOutputStream out, int tag, int first, int second) throws IOException {
        out.writeByte(tag);
        out.writeShort(first);
        out.writeShort(second);
    }

    private static void method(DataOutputStream out, int name, int type, int stack, int locals, int[] code)
            throws IOException {
        for (int s : new int[] {1, name, type, 1, 9}) out.writeShort(s); // public, one attribute: Code
        out.writeInt(12 + code.length);
        out.writeShort(stack);
        out.writeShort(locals);
        out.writeInt(code.length);
        for (int b : code) out.writeByte(b);
        out.writeInt(0); // no handlers, no attributes
    }
}
