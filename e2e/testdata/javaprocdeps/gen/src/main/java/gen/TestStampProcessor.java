package gen;

import fmt.StampFormat;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.io.Writer;
import java.util.Set;
import javax.annotation.processing.AbstractProcessor;
import javax.annotation.processing.RoundEnvironment;
import javax.annotation.processing.SupportedAnnotationTypes;
import javax.lang.model.SourceVersion;
import javax.lang.model.element.TypeElement;

/**
 * Writes generated.TestStamp through fmt.StampFormat, a class of another jar: the processor runs
 * only when its own dependencies are on the processor path with it.
 */
@SupportedAnnotationTypes("*")
public class TestStampProcessor extends AbstractProcessor {
    private boolean done;

    @Override
    public SourceVersion getSupportedSourceVersion() {
        return SourceVersion.latestSupported();
    }

    @Override
    public boolean process(Set<? extends TypeElement> annotations, RoundEnvironment env) {
        if (done) return false;
        done = true;
        try (Writer w = processingEnv.getFiler().createSourceFile("generated.TestStamp").openWriter()) {
            w.write(StampFormat.source("formatted"));
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
        return false;
    }
}
