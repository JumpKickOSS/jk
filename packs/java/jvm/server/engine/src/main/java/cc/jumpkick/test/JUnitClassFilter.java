// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import cc.jumpkick.model.BuildBlock;
import java.util.ArrayList;
import java.util.List;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * Class-name filters for {@link JUnitLauncher}: exact names ({@code --affected}), {@code --class}
 * patterns, each a class pattern or {@code <class pattern>#<method>}, and {@code [test]
 * exclude-classes} and the run's suites, which narrow every selection. A pattern written {@code
 * regex:<regex>} is a Java regex over the whole binary class name ({@code com.acme.Outer$Inner}),
 * as a build's own regex patterns (Surefire's {@code %regex[…]}) need.
 */
public final class JUnitClassFilter {

    /** The prefix of a class pattern that is a regex over the binary class name. */
    public static final String REGEX = "regex:";

    private JUnitClassFilter() {}

    /**
     * The classes no test of a module runs: {@code [java.test] exclude-classes}, and every class that
     * matches none of {@code [java.test] include-classes} when it names any (one {@code regex:} pattern
     * that holds every name its patterns do not).
     */
    public static List<String> unrunClasses(BuildBlock build) {
        return unrunClasses(build.testExcludeClasses(), build.testScan().includeClasses());
    }

    /** {@link #unrunClasses(BuildBlock)} of the two lists. */
    public static List<String> unrunClasses(List<String> excludeClasses, List<String> includeClasses) {
        if (includeClasses.isEmpty()) return excludeClasses;
        List<String> out = new ArrayList<>(excludeClasses);
        String included = patternRegex(includeClasses);
        out.add(REGEX + "(?!" + included.substring(1, included.length() - 1) + "$).*");
        return List.copyOf(out);
    }

    /**
     * One anchored regex over class names for {@code --class} patterns: a name with a dot is a
     * fully qualified class or a package, whose own top-level classes it selects (not its
     * subpackages': {@code com.acme.*} takes those too); a bare name matches that simple name in
     * any package, and {@code *} stands for any run of characters in either form. A {@code
     * #method} suffix selects methods, not classes, and is left to {@link #methodArgs}.
     */
    static String patternRegex(List<String> patterns) {
        StringBuilder re = new StringBuilder("^(");
        boolean first = true;
        for (String raw : patterns) {
            String p = classPart(raw);
            if (p.isEmpty()) continue;
            if (!first) re.append('|');
            first = false;
            re.append(selectRegex(p));
        }
        return re.append(")$").toString();
    }

    /**
     * The alternation of {@code [java.test] exclude-classes} patterns, each also matching the nested
     * classes of the class it names; null when there are none.
     */
    static @Nullable String excludeBody(List<String> patterns) {
        return excludeBody(patterns, List.of());
    }

    /**
     * {@link #excludeBody(List)} over {@code patterns}, and over {@code classNames} taken as exact
     * binary names: a default-package {@code SmokeTest} there is that class and its nested ones,
     * never {@code com.acme.SmokeTest} as the pattern grammar would read it.
     */
    static @Nullable String excludeBody(List<String> patterns, List<String> classNames) {
        List<String> parts = new ArrayList<>();
        for (String raw : patterns) {
            String p = classPart(raw);
            if (!p.isEmpty()) parts.add(classRegex(p) + "(\\$.*)?");
        }
        for (String name : classNames) parts.add(Pattern.quote(name) + "(\\$.*)?");
        return parts.isEmpty() ? null : String.join("|", parts);
    }

    /** One anchored regex over exactly {@code classNames}. */
    static String exactRegex(List<String> classNames) {
        StringBuilder re = new StringBuilder("^(");
        for (int i = 0; i < classNames.size(); i++) {
            if (i > 0) re.append('|');
            re.append(Pattern.quote(classNames.get(i)));
        }
        return re.append(")$").toString();
    }

    /**
     * The runner's {@code --filter}: the anchored {@code include} regex (null for every class),
     * within the classes {@code suiteBody} keeps ({@link SuiteFilter#body}, null for all), less
     * the classes {@code excludeBody} names; null when nothing narrows anything.
     */
    static @Nullable String filter(@Nullable String include, @Nullable String excludeBody, @Nullable String suiteBody) {
        if (excludeBody == null && suiteBody == null) return include;
        String kept = include == null ? ".*" : include.substring(1, include.length() - 1);
        StringBuilder re = new StringBuilder("^");
        if (suiteBody != null) re.append("(?=(?:").append(suiteBody).append(")$)");
        if (excludeBody != null) re.append("(?!(?:").append(excludeBody).append(")$)");
        return re.append(kept).append('$').toString();
    }

    /**
     * The runner's {@code --method=<class regex>#<method>} arguments, one per pattern, when any
     * pattern names a method; a pattern without one becomes {@code #*} so the whole class it names
     * still runs beside the selected methods. Empty when every pattern names whole classes.
     */
    static List<String> methodArgs(List<String> patterns) {
        boolean any = false;
        for (String raw : patterns) {
            if (raw.indexOf('#') >= 0 && !raw.trim().startsWith(REGEX)) any = true;
        }
        if (!any) return List.of();
        List<String> out = new ArrayList<>();
        for (String raw : patterns) {
            String cls = classPart(raw);
            if (cls.isEmpty()) continue;
            out.add("--method=^(" + selectRegex(cls) + ")$#" + methodPart(raw));
        }
        return out;
    }

    /** The class half of a pattern, trimmed: everything before the first {@code #}; a regex whole. */
    static String classPart(String pattern) {
        if (pattern.trim().startsWith(REGEX)) return pattern.trim();
        int hash = pattern.indexOf('#');
        return (hash < 0 ? pattern : pattern.substring(0, hash)).trim();
    }

    /**
     * The method half of a pattern, or {@code *} for a pattern that names a whole class. A case as
     * a run reports it ({@code adds()}, {@code passes(int)[2]}) names its method: the parameter
     * list and what follows it are dropped, so a failed case's name selects it again.
     */
    static String methodPart(String pattern) {
        if (pattern.trim().startsWith(REGEX)) return "*";
        int hash = pattern.indexOf('#');
        if (hash < 0) return "*";
        String method = pattern.substring(hash + 1).trim();
        int params = method.indexOf('(');
        if (params >= 0) method = method.substring(0, params).trim();
        return method.isEmpty() ? "*" : method;
    }

    /**
     * {@link #classRegex} of a selecting pattern: a qualified name without a wildcard is the class
     * of that name, or a top-level class directly in the package of that name ({@code jk test -S
     * com.acme}). A binary name nests with {@code $}, so the second reading never takes a nested
     * class of the first.
     */
    private static String selectRegex(String p) {
        String re = classRegex(p);
        if (p.startsWith(REGEX) || p.indexOf('*') >= 0 || !p.contains(".")) return re;
        return re + "(?:\\.[^.$]+)?";
    }

    private static String classRegex(String p) {
        if (p.startsWith(REGEX)) return "(?:" + p.substring(REGEX.length()) + ")";
        return (p.contains(".") ? "" : "(.*\\.)?") + glob(p);
    }

    private static String glob(String pattern) {
        StringBuilder out = new StringBuilder();
        String[] literals = pattern.split("\\*", -1);
        for (int i = 0; i < literals.length; i++) {
            if (i > 0) out.append(".*");
            if (!literals[i].isEmpty()) out.append(Pattern.quote(literals[i]));
        }
        return out.toString();
    }
}
