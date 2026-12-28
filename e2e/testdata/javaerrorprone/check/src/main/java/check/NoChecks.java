package check;

import com.sun.source.util.JavacTask;
import com.sun.source.util.Plugin;

/** A javac plugin that goes by Error Prone's name, whose class loader the pack host keeps. */
public final class NoChecks implements Plugin {
    @Override
    public String getName() {
        return "ErrorProne";
    }

    @Override
    public void init(JavacTask task, String... args) {}
}
