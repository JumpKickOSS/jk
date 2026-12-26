// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import java.util.ArrayList;
import java.util.List;
import org.jspecify.annotations.Nullable;
import org.objectweb.asm.AnnotationVisitor;
import org.objectweb.asm.ClassReader;
import org.objectweb.asm.ClassVisitor;
import org.objectweb.asm.Opcodes;

/**
 * What kotlinc wrote of a class in its {@code @kotlin.Metadata}: the annotation as a canonical
 * line (the declarations a dependent's kotlinc compiles against: nullability, default arguments,
 * extension receivers), and whether the class declares an inline function or property accessor,
 * whose body kotlinc copies into every caller.
 *
 * <p>The second is read from the metadata's protobuf (Kotlin's {@code metadata.proto}), not from
 * the {@code $i$f$} variables of the byte code: those mark a caller's inlined copies as well, and
 * go with the debug information. What this cannot read counts as declaring one.
 */
final class KotlinMetadata {

    /** {@code Metadata.k}: a class, a file's top-level declarations, one part of a multi-file facade. */
    private static final int KIND_CLASS = 1;

    private static final int KIND_FILE = 2;
    private static final int KIND_MULTI_FILE_PART = 5;

    /** Field numbers of {@code Class} and {@code Package}. */
    private static final int CLASS_FUNCTION = 9;

    private static final int CLASS_PROPERTY = 10;
    private static final int PACKAGE_FUNCTION = 3;
    private static final int PACKAGE_PROPERTY = 4;

    /** {@code Function.flags} and its {@code isInline} bit. */
    private static final int FUNCTION_FLAGS = 9;

    private static final long FUNCTION_INLINE = 1L << 10;

    /** {@code Property.getter_flags} and {@code setter_flags}, and their {@code isInlineAccessor} bit. */
    private static final int GETTER_FLAGS = 7;

    private static final int SETTER_FLAGS = 8;
    private static final long ACCESSOR_INLINE = 1L << 8;

    /** The canonical line of the annotation. */
    final String line;

    /** Whether the class declares an inline function or accessor, or its metadata cannot be read. */
    final boolean declaresInline;

    private KotlinMetadata(String line, boolean declaresInline) {
        this.line = line;
        this.declaresInline = declaresInline;
    }

    /** The metadata of a class; null for one kotlinc did not write. */
    static @Nullable KotlinMetadata of(byte[] classBytes) {
        List<String> lines = new ArrayList<>(1);
        List<String> d1 = new ArrayList<>();
        int[] kind = {KIND_CLASS};
        new ClassReader(classBytes)
                .accept(
                        new ClassVisitor(Opcodes.ASM9) {
                            @Override
                            public @Nullable AnnotationVisitor visitAnnotation(String descriptor, boolean visible) {
                                if (!ClassAbi.KOTLIN_METADATA.equals(descriptor)) return null;
                                return new Values(ClassAbiAnns.collect(descriptor, visible, lines, null), kind, d1);
                            }
                        },
                        ClassReader.SKIP_CODE | ClassReader.SKIP_DEBUG | ClassReader.SKIP_FRAMES);
        return lines.isEmpty() ? null : new KotlinMetadata(lines.getFirst(), declaresInline(kind[0], d1));
    }

    /** Passes the annotation on, keeping its {@code k} and {@code d1}. */
    private static final class Values extends AnnotationVisitor {
        private final int[] kind;
        private final List<String> d1;

        Values(AnnotationVisitor next, int[] kind, List<String> d1) {
            super(Opcodes.ASM9, next);
            this.kind = kind;
            this.d1 = d1;
        }

        @Override
        public void visit(String name, Object value) {
            if ("k".equals(name) && value instanceof Integer k) kind[0] = k;
            super.visit(name, value);
        }

        @Override
        public AnnotationVisitor visitArray(String name) {
            AnnotationVisitor next = super.visitArray(name);
            if (!"d1".equals(name)) return next;
            return new AnnotationVisitor(Opcodes.ASM9, next) {
                @Override
                public void visit(String n, Object value) {
                    d1.add(String.valueOf(value));
                    super.visit(n, value);
                }
            };
        }
    }

    static boolean declaresInline(int kind, List<String> d1) {
        int functions;
        int properties;
        switch (kind) {
            case KIND_CLASS -> {
                functions = CLASS_FUNCTION;
                properties = CLASS_PROPERTY;
            }
            case KIND_FILE, KIND_MULTI_FILE_PART -> {
                functions = PACKAGE_FUNCTION;
                properties = PACKAGE_PROPERTY;
            }
            default -> { // a lambda or another synthetic class, a facade that holds only delegates
                return false;
            }
        }
        // kotlinc writes the message one byte to a char, after a marker char. Its older 7-bit form is not read.
        if (d1.isEmpty() || d1.getFirst().isEmpty() || d1.getFirst().charAt(0) != '\0') return true;
        String chars = String.join("", d1);
        byte[] message = new byte[chars.length() - 1];
        for (int i = 0; i < message.length; i++) message[i] = (byte) chars.charAt(i + 1);
        try {
            Proto all = new Proto(message, 0, message.length);
            all.skip((int) all.varint()); // the string table, length-delimited, ahead of the declarations
            while (all.next()) {
                if (all.field == functions && all.bytes()) {
                    if ((flags(all, FUNCTION_FLAGS, FUNCTION_FLAGS) & FUNCTION_INLINE) != 0) return true;
                } else if (all.field == properties && all.bytes()) {
                    if ((flags(all, GETTER_FLAGS, SETTER_FLAGS) & ACCESSOR_INLINE) != 0) return true;
                }
            }
            return false;
        } catch (IndexOutOfBoundsException | IllegalStateException unreadable) {
            return true;
        }
    }

    /** The varints of fields {@code a} and {@code b} of the message {@code outer} stands at, or-ed. */
    private static long flags(Proto outer, int a, int b) {
        Proto in = outer.message();
        long flags = 0;
        while (in.next()) if (in.field == a || in.field == b) flags |= in.value;
        return flags;
    }

    /** The fields of one protobuf message, in order. */
    private static final class Proto {
        private final byte[] in;
        private final int end;
        private int at;
        private int from;

        /** The field read last, and its value when it is a varint. */
        int field;

        long value;
        private int wire;

        Proto(byte[] in, int at, int end) {
            this.in = in;
            this.at = at;
            this.end = end;
        }

        /** Whether another field was read. */
        boolean next() {
            if (at >= end) return false;
            long tag = varint();
            field = (int) (tag >>> 3);
            wire = (int) (tag & 7);
            value = 0;
            switch (wire) {
                case 0 -> value = varint();
                case 1 -> skip(8);
                case 2 -> {
                    int length = (int) varint();
                    from = at;
                    skip(length);
                }
                case 5 -> skip(4);
                default -> throw new IllegalStateException("wire type " + wire);
            }
            return true;
        }

        /** Whether the field read last is length-delimited. */
        boolean bytes() {
            return wire == 2;
        }

        /** The field read last, as a message. */
        Proto message() {
            return new Proto(in, from, at);
        }

        long varint() {
            long v = 0;
            for (int shift = 0; shift < 64; shift += 7) {
                if (at >= end) throw new IllegalStateException("truncated");
                byte b = in[at++];
                v |= (long) (b & 0x7f) << shift;
                if (b >= 0) return v;
            }
            throw new IllegalStateException("varint too long");
        }

        void skip(int n) {
            if (n < 0 || n > end - at) throw new IllegalStateException("truncated");
            at += n;
        }
    }
}
