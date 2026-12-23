// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.scaffold;

import java.util.List;
import java.util.regex.Pattern;

/**
 * jk's step of the new-project form, the one every project shares: language, template, name, group,
 * the parent directory, and the layout when the chosen template renders more than one. The engine
 * serves it ahead of a template's own step; {@code jk new}, MCP {@code new} and the web wizard all
 * render it from here, and read every other key of the form as a template property.
 */
public final class NewProjectStep {

    /** What a project is made from when nothing names a template: the blank application. */
    public static final String DEFAULT_TEMPLATE = "app";

    /**
     * The languages a catalogue template can be filed under, in the order the form offers them; the
     * template index and the {@code .jk-template.toml} loader accept exactly these.
     */
    public static final List<String> LANGS = List.of("java", "kotlin", "groovy", "scala");

    /** A project name: the directory leaf, the artifact id and an image name, so lowercase. */
    public static final Pattern NAME = Pattern.compile("[a-z][a-z0-9-]*");

    /** A group: a Java package, since templates use it as one. */
    public static final Pattern GROUP = Pattern.compile("[A-Za-z_][A-Za-z0-9_]*(\\.[A-Za-z_][A-Za-z0-9_]*)*");

    private NewProjectStep() {}
}
