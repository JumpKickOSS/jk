// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import java.io.IOException;
import java.util.EnumSet;
import java.util.List;
import java.util.Set;
import javax.tools.ForwardingJavaFileManager;
import javax.tools.JavaFileManager;
import javax.tools.JavaFileObject;
import javax.tools.StandardLocation;

/**
 * The file manager of a compile in a named module, whose class path holds classes and no sources. A
 * module that reads the unnamed module ({@code --add-reads}, an automatic module's own reads) has its
 * packages looked up on the class path, and javac asks for sources there whatever source path it was
 * given; it would compile the newer of a dependency's source and class into the module's own output.
 */
final class ClassesOnlyPath extends ForwardingJavaFileManager<JavaFileManager> {

    ClassesOnlyPath(JavaFileManager fm) {
        super(fm);
    }

    @Override
    public Iterable<JavaFileObject> list(Location location, String pkg, Set<JavaFileObject.Kind> kinds, boolean recurse)
            throws IOException {
        if (location != StandardLocation.CLASS_PATH || !kinds.contains(JavaFileObject.Kind.SOURCE)) {
            return super.list(location, pkg, kinds, recurse);
        }
        Set<JavaFileObject.Kind> rest = EnumSet.copyOf(kinds);
        rest.remove(JavaFileObject.Kind.SOURCE);
        return rest.isEmpty() ? List.of() : super.list(location, pkg, rest, recurse);
    }
}
