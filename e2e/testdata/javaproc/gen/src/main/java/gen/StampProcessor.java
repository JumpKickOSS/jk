package gen;

import java.io.IOException;
import java.io.UncheckedIOException;
import java.io.Writer;
import java.util.Set;
import javax.annotation.processing.AbstractProcessor;
import javax.annotation.processing.RoundEnvironment;
import javax.annotation.processing.SupportedAnnotationTypes;
import javax.lang.model.SourceVersion;
import javax.lang.model.element.TypeElement;

/** Writes generated.Stamp in the first round of every compile it runs in. */
@SupportedAnnotationTypes("*")
public class StampProcessor extends AbstractProcessor {
    private boolean done;

    @Override
    public SourceVersion getSupportedSourceVersion() {
        return SourceVersion.latestSupported();
    }

    @Override
    public boolean process(Set<? extends TypeElement> annotations, RoundEnvironment env) {
        if (done) return false;
        done = true;
        try (Writer w = processingEnv.getFiler().createSourceFile("generated.Stamp").openWriter()) {
            w.write("package generated;\n\npublic final class Stamp {\n    public static final String VALUE = \"" + value() + "\";\n}\n");
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
        return false;
    }

    private static String value() {
        return "stamp-v1";
    }
}
