// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.form;

import java.util.stream.Collectors;

/**
 * One field as one compact line, for a reader that types the answers itself: MCP's
 * {@code action=form}, the {@code jk new --help} listing and the error that names what is missing.
 *
 * <pre>
 * database: none|postgres|mysql = postgres  # Database
 * deps: [guava,jackson,picocli] = []  # Libraries
 * native: true|false = false (advanced)  # Native binary
 * name: text /[a-z]+/ (required)  # Project name
 * migrations: flyway|liquibase = flyway when database != 'none'  # Migrations
 * </pre>
 */
public final class FieldLine {

    private FieldLine() {}

    /** The command-line answer the field takes: {@code -p database=none|postgres|mysql}. */
    public static String param(Field f) {
        String takes =
                switch (f.kind()) {
                    case CHOICE -> ids(f, "|");
                    case MULTI -> ids(f, ",");
                    case BOOL -> "true|false";
                    case TEXT, SEARCH, PATH -> "…";
                };
        return "-p " + f.key() + "=" + takes;
    }

    private static String ids(Field f, String separator) {
        return f.options().stream().map(Option::id).collect(Collectors.joining(separator));
    }
}
