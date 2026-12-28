// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Properties;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.apache.maven.model.Dependency;
import org.apache.maven.model.Model;

/**
 * What the placeholders the effective model leaves in a Surefire {@code <argLine>} or system property
 * stand for when the tests start. {@code @{name}} is Surefire's late form of a property; {@code
 * ${group:artifact:jar}} is the path {@code maven-dependency-plugin:properties} sets, and {@code
 * ${settings.localRepository}/…} spells the same jar in the local repository: both are the test
 * classpath's jar, {@code ${jar:group:artifact}} in {@code [java.test] jvm-args}. {@code argLine}
 * itself is nothing unless the POM sets it: coverage plugins fill it.
 */
final class ArgLineValues {

    private static final Pattern PLACEHOLDER = Pattern.compile("[$@]\\{([^{}]+)}");
    private static final Pattern ARTIFACT = Pattern.compile("([^:\\s]+):([^:\\s]+):jar");

    private final Properties properties;
    private final List<Dependency> jars = new ArrayList<>();

    ArgLineValues(Model model) {
        properties = model.getProperties();
        for (Dependency d : model.getDependencies()) {
            if (d.getClassifier() == null && (d.getType() == null || d.getType().equals("jar"))) jars.add(d);
        }
    }

    /** {@code value} with every placeholder it has a value for filled; the others stay as they are. */
    String fill(String value) {
        return expand(repositoryJars(value), new HashSet<>());
    }

    /** Whether a placeholder no one filled is left in {@code value}; jk's own {@code ${jar:…}} is none. */
    static boolean open(String value) {
        Matcher m = PLACEHOLDER.matcher(value);
        while (m.find()) if (!m.group(1).startsWith("jar:")) return true;
        return false;
    }

    private String expand(String value, Set<String> within) {
        return PLACEHOLDER.matcher(value).replaceAll(m -> {
            String name = m.group(1).trim();
            String set = properties.getProperty(name);
            String filled = m.group();
            if (set != null && within.add(name)) {
                filled = expand(set, within);
                within.remove(name);
            } else if (name.equals("argLine")) {
                filled = "";
            } else {
                Matcher artifact = ARTIFACT.matcher(name);
                if (artifact.matches() && declares(artifact.group(1), artifact.group(2)))
                    filled = jar(artifact.group(1), artifact.group(2));
            }
            return Matcher.quoteReplacement(filled);
        });
    }

    private boolean declares(String group, String artifact) {
        return jars.stream().anyMatch(d -> group.equals(d.getGroupId()) && artifact.equals(d.getArtifactId()));
    }

    /** Each declared dependency's jar in a local repository, wherever that is, as the classpath's. */
    private String repositoryJars(String value) {
        String out = value;
        for (Dependency d : jars) {
            if (!out.contains(d.getArtifactId())) continue;
            String layout = "/" + d.getGroupId().replace('.', '/') + "/" + d.getArtifactId() + "/";
            Pattern path = Pattern.compile("[^\\s=:,]*" + Pattern.quote(layout) + "[^/\\s]+/"
                    + Pattern.quote(d.getArtifactId()) + "-[^/\\s=\"]+?\\.jar\"?");
            out = path.matcher(out).replaceAll(Matcher.quoteReplacement(jar(d.getGroupId(), d.getArtifactId())));
        }
        return out;
    }

    private static String jar(String group, String artifact) {
        return "${jar:" + group + ":" + artifact + "}";
    }
}
