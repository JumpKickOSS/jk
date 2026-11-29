package org.apache.commons.lang3;

/** The bench's hidden check: compiles only when StringUtils.containsOnce has the asked signature. */
final class StringUtilsContainsOnceCheck {

    private StringUtilsContainsOnceCheck() {
    }

    static boolean check() {
        final boolean once = StringUtils.containsOnce("abcabd", "cab");
        final boolean twice = StringUtils.containsOnce(new StringBuilder("abab"), "ab");
        return once && !twice;
    }
}
