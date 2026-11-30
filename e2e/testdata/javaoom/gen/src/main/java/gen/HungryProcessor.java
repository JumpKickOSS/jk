package gen;

import java.io.IOException;
import java.io.UncheckedIOException;
import java.io.Writer;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.util.Set;
import javax.annotation.processing.AbstractProcessor;
import javax.annotation.processing.RoundEnvironment;
import javax.annotation.processing.SupportedAnnotationTypes;
import javax.lang.model.SourceVersion;
import javax.lang.model.element.Element;
import javax.lang.model.element.TypeElement;

/**
 * A compile that needs more heap than the compiler had the first time: with no line in the marker
 * yet it records the heap it ran on and asks for an array larger than it (an OutOfMemoryError of
 * the compiler's JVM), and on a compiler whose heap is larger than the first it records that heap
 * and writes generated.Fed.
 */
@SupportedAnnotationTypes("gen.Hungry")
public class HungryProcessor extends AbstractProcessor {
    static long[] held;

    @Override
    public SourceVersion getSupportedSourceVersion() {
        return SourceVersion.latestSupported();
    }

    @Override
    public boolean process(Set<? extends TypeElement> annotations, RoundEnvironment env) {
        for (Element e : env.getElementsAnnotatedWith(Hungry.class)) {
            Path marker = Path.of(e.getAnnotation(Hungry.class).marker());
            long heap = Runtime.getRuntime().maxMemory();
            try {
                long first = Files.exists(marker)
                        ? Long.parseLong(Files.readAllLines(marker, StandardCharsets.UTF_8).get(0).trim())
                        : 0;
                Files.writeString(marker, heap + "\n", StandardCharsets.UTF_8,
                        StandardOpenOption.CREATE, StandardOpenOption.APPEND);
                if (first == 0 || heap <= first) {
                    if (heap / 8 + 1 > Integer.MAX_VALUE - 8) throw new IllegalStateException("a heap past 16 GiB: no array outgrows it");
                    held = new long[(int) (heap / 8 + 1)];
                }
                try (Writer w = processingEnv.getFiler().createSourceFile("generated.Fed").openWriter()) {
                    w.write("package generated;\n\npublic final class Fed {\n    public static final long HEAP = " + heap + "L;\n}\n");
                }
            } catch (IOException x) {
                throw new UncheckedIOException(x);
            }
        }
        return true;
    }
}
