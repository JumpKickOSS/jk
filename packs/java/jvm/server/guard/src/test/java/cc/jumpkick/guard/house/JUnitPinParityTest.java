// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.house;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.CodeText;
import cc.jumpkick.testing.RepoText;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Every project a test scaffolds pins the JUnit train at the version {@code jk-lock.toml} resolved.
 * The pin is exact on purpose (a lock a test writes is then the same whatever was published last);
 * what the pins must not do is drift from the JUnit the tree is tested with, so a bump of the lock
 * carries them along. A coordinate that is only fixture data is not a pin, and a pin that is the
 * point of its fixture says so on its own line: {@code # off the train: why}.
 */
@Tag("tree")
class JUnitPinParityTest {

    private static final Pattern PIN = Pattern.compile(
            "name = \"junit-(?:jupiter|platform-launcher|vintage-engine)\", version = \"=?([0-9][^\"]*)\"([^\\n]*)");
    private static final String OFF_THE_TRAIN = "# off the train:";
    private static final Pattern LOCKED = Pattern.compile(
            "name\\s*=\\s*\"org\\.junit\\.[^:\"]+:[^:\"]+:jar:\"\\s*\\n\\s*version\\s*=\\s*\"([^\"]+)\"");

    @Test
    void every_fixture_pins_the_junit_the_lock_resolved() {
        RepoText text = HouseTree.checkout();
        assertThat(lockedVersions(text)).as("the train's artifacts in the lock").hasSizeGreaterThan(4);
        assertThat(lockedVersions(text).stream().distinct()).as("one version").hasSize(1);
        Pins pins = pins(text);
        assertThat(pins.count()).as("pins found").isPositive();
        assertThat(pins.astray())
                .as("carry the pin with the lock, or say '# off the train: why' on its line")
                .isEmpty();
    }

    @Test
    void a_pin_off_the_locked_version_is_found_unless_it_says_why(@TempDir Path root) throws Exception {
        HouseTree.plant(root, "jk-lock.toml", """
                [[package]]
                name = "org.junit.jupiter:junit-jupiter:jar:"
                version = "6.1.3"
                """);
        String pin = "junit = { group = \"org.junit.jupiter\", name = \"junit-jupiter\", version = \"%s\" }%s\n";
        HouseTree.plant(
                root,
                "m/src/test/java/Pins.java",
                pin.formatted("6.1.3", "")
                        + pin.formatted("6.1.1", "")
                        + pin.formatted("5.0.0", "  # off the train: provokes a conflict"));
        Pins pins = pins(HouseTree.of(root));
        assertThat(pins.count()).isEqualTo(2);
        assertThat(pins.astray()).containsExactly("m/src/test/java/Pins.java:2: 6.1.1, the lock has 6.1.3");
    }

    private record Pins(int count, List<String> astray) {}

    private static Pins pins(RepoText text) {
        String expected = lockedVersions(text).getFirst();
        List<String> astray = new ArrayList<>();
        int count = 0;
        for (String rel : text.files("**/src/test/**/*.java")) {
            String src = text.blanked(rel, CodeText.Blank.NONE);
            Matcher m = PIN.matcher(src);
            while (m.find()) {
                if (m.group(2).contains(OFF_THE_TRAIN)) continue;
                count++;
                if (!expected.equals(m.group(1)))
                    astray.add(rel + ":" + HouseTree.lineOf(src, m.start()) + ": " + m.group(1) + ", the lock has "
                            + expected);
            }
        }
        return new Pins(count, astray);
    }

    /** The version of each {@code org.junit.*} artifact in the lock. */
    private static List<String> lockedVersions(RepoText text) {
        List<String> out = new ArrayList<>();
        Matcher m = LOCKED.matcher(text.blanked("jk-lock.toml", CodeText.Blank.NONE));
        while (m.find()) out.add(m.group(1));
        return out;
    }
}
