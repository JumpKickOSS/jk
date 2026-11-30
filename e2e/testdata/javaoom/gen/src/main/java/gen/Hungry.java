package gen;

import java.lang.annotation.ElementType;
import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;
import java.lang.annotation.Target;

/** Marks a class whose compile needs more heap than the compiler first had (HungryProcessor). */
@Retention(RetentionPolicy.SOURCE)
@Target(ElementType.TYPE)
public @interface Hungry {
    /** A file the processor records the compiler's heap in, one line per compile. */
    String marker();
}
