// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static cc.jumpkick.host.DomXml.childElement;
import static cc.jumpkick.host.DomXml.childElements;
import static cc.jumpkick.host.DomXml.childText;

import cc.jumpkick.config.EnvValues;
import cc.jumpkick.config.JavaRelease;
import java.util.ArrayList;
import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.w3c.dom.Element;

/**
 * Which {@code <profiles>} of a dependency's POM are active, by Maven's rules for a POM read from a
 * repository: every condition a profile states has to hold, nothing is set on a command line, and
 * an {@code activeByDefault} profile is active only while no other profile of the same POM is.
 *
 * <p>A lock is one for every machine, so a condition is judged only when every machine answers it
 * alike. A {@code <jdk>} is judged over the JDKs jk builds and tests on, {@value
 * JavaRelease#FLOOR} and later; a file is one a published POM cannot name, so {@code <exists>} never
 * holds. A condition machines answer differently (an operating system, {@code <jdk>21</jdk>}, a
 * property of the environment) leaves its profile out and among the {@linkplain Selection#unjudged
 * unjudged}, for the lock to say so.
 */
final class PomProfiles {

    /** Newer than any JDK: a condition that holds up to here holds on every later JDK. */
    private static final int LATEST = 99;

    private static final Pattern RANGE = Pattern.compile("([\\[(])([^\\])]*)([\\])])");

    private static final Pattern LEADING_NUMBER = Pattern.compile("(?:1\\.(?=[2-9]))?(\\d+).*");

    private enum Answer {
        YES,
        NO,
        /** Yes on some machines, no on others. */
        VARIES;

        Answer and(Answer other) {
            if (this == NO || other == NO) return NO;
            return this == VARIES || other == VARIES ? VARIES : YES;
        }

        static Answer of(boolean holds) {
            return holds ? YES : NO;
        }
    }

    /** The active profiles in the order written, and the ones whose activation machines answer differently. */
    record Selection(List<Element> active, List<Element> unjudged) {}

    private PomProfiles() {}

    static Selection select(Element project) {
        Element profiles = childElement(project, "profiles");
        if (profiles == null) return new Selection(List.of(), List.of());
        List<Element> active = new ArrayList<>();
        List<Element> byDefault = new ArrayList<>();
        List<Element> unjudged = new ArrayList<>();
        for (Element profile : childElements(profiles, "profile")) {
            Element activation = childElement(profile, "activation");
            if (activation == null) continue;
            Answer stated = conditions(activation);
            if (stated == Answer.YES) active.add(profile);
            else if (EnvValues.parseBool(childText(activation, "activeByDefault"))
                    .orElse(false)) byDefault.add(profile);
            else if (stated == Answer.VARIES) unjudged.add(profile);
        }
        return new Selection(active.isEmpty() ? byDefault : active, unjudged);
    }

    /** What the conditions {@code activation} states come to together; no when it states none. */
    private static Answer conditions(Element activation) {
        Answer all = null;
        String jdk = childText(activation, "jdk");
        if (jdk != null) all = and(all, jdk(jdk.strip()));
        if (childElement(activation, "os") != null) all = and(all, Answer.VARIES);
        Element property = childElement(activation, "property");
        if (property != null) all = and(all, property(property));
        Element file = childElement(activation, "file");
        if (file != null) all = and(all, file(file));
        return all == null ? Answer.NO : all;
    }

    private static Answer and(@Nullable Answer sofar, Answer next) {
        return sofar == null ? next : sofar.and(next);
    }

    /**
     * No {@code -D} is given, so a property that has to be set is not, and one that has to be absent
     * ({@code !name}) or other than a value ({@code !value}) is. What the JVM and the environment set
     * by themselves differs by machine.
     */
    private static Answer property(Element property) {
        String name = childText(property, "name");
        if (name == null) return Answer.NO;
        String value = childText(property, "value");
        boolean absent = name.startsWith("!");
        String bare = absent ? name.substring(1) : name;
        if (setByTheMachine(bare)) return Answer.VARIES;
        return Answer.of(value == null ? absent : value.startsWith("!"));
    }

    private static boolean setByTheMachine(String property) {
        return property.startsWith("env.")
                || property.startsWith("java.")
                || property.startsWith("os.")
                || property.startsWith("user.")
                || property.startsWith("sun.")
                || property.startsWith("file.")
                || property.startsWith("maven.")
                || property.equals("path.separator")
                || property.equals("line.separator");
    }

    /** A POM from a repository has no {@code ${basedir}}: Maven answers no to a file under it, there or missing. */
    private static Answer file(Element file) {
        if (childText(file, "exists") != null) return Answer.NO;
        String missing = childText(file, "missing");
        if (missing == null || missing.contains("${basedir}")) return Answer.NO;
        return Answer.VARIES;
    }

    private static Answer jdk(String condition) {
        boolean some = false;
        boolean all = true;
        for (int feature = JavaRelease.FLOOR; feature <= LATEST; feature++) {
            boolean holds = holdsOn(condition, feature);
            some |= holds;
            all &= holds;
        }
        return all ? Answer.YES : some ? Answer.VARIES : Answer.NO;
    }

    /** Whether {@code <jdk>condition</jdk>} holds on the JDKs of line {@code feature}: a prefix, {@code !prefix} or ranges. */
    private static boolean holdsOn(String condition, int feature) {
        if (condition.startsWith("!")) return feature(condition.substring(1)) != feature;
        if (!condition.startsWith("[") && !condition.startsWith("(")) return feature(condition) == feature;
        Matcher ranges = RANGE.matcher(condition);
        while (ranges.find()) {
            String[] bounds = ranges.group(2).split(",", -1);
            String low = bounds[0].strip();
            String high = bounds.length > 1 ? bounds[1].strip() : low;
            boolean above = low.isEmpty() || feature >= feature(low);
            boolean below = high.isEmpty()
                    || feature < feature(high)
                    || (feature == feature(high) && ranges.group(3).equals("]"));
            if (above && below) return true;
        }
        return false;
    }

    /** The feature release a version names ({@code 1.8.0_40} is 8), or 0 when it names none. */
    private static int feature(String version) {
        Matcher number = LEADING_NUMBER.matcher(version.strip());
        if (!number.matches()) return 0;
        String digits = number.group(1);
        return digits.length() > 4 ? LATEST + 1 : Integer.parseInt(digits);
    }
}
