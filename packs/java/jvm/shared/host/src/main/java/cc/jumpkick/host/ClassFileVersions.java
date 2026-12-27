// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

/**
 * The version a class file declares, and reading one a newer JDK's javac wrote. The JDK's own
 * parsers ({@code java.lang.classfile}, {@code ModuleDescriptor.read}) refuse a version above their
 * JDK's, though what jk reads of a class (its name, its members, its module) is written the same: a
 * Java 27 class reads the same on Java 25 as on 27 once its version is capped.
 */
public final class ClassFileVersions {

    /** Class-file major version of Java 1 is 45; feature N is 44 + N. */
    private static final int MAJOR_OFFSET = 44;

    private ClassFileVersions() {}

    /**
     * {@code classFile} as this JVM's parsers read it: itself, or a copy whose version is this JDK's
     * when it is newer. For reading only, never for a class that is written or loaded.
     */
    public static byte[] readable(byte[] classFile) {
        int max = Runtime.version().feature() + MAJOR_OFFSET;
        if (classFile.length < 8) return classFile;
        int major = ((classFile[6] & 0xff) << 8) | (classFile[7] & 0xff);
        if (major <= max) return classFile;
        byte[] bytes = classFile.clone();
        bytes[4] = 0; // minor: a preview minor (0xffff) belongs to the newer release
        bytes[5] = 0;
        bytes[6] = (byte) (max >>> 8);
        bytes[7] = (byte) max;
        return bytes;
    }
}
