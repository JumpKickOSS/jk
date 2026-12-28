// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

/**
 * Shortens a text jkd has still to mask the project's secrets in. A cut may go through a secret, and
 * what is left of one is found by no search for the whole; so the place is marked, and beside a {@link
 * #MARK} jkd masks a part of a secret too (its {@code internal/secrets}, whose {@code Cut} is the same
 * text: a test in {@code packs/java} holds one to the other). Only jkd knows the secrets.
 */
public final class Cuts {

    /** What stands where a text was cut. */
    public static final String MARK = "...[cut]";

    private Cuts() {}

    /** {@code text}, or its first {@code most} characters, or a few less, and the mark. */
    public static String head(String text, int most) {
        if (text.length() <= most) return text;
        return text.substring(0, whole(text, most)) + MARK;
    }

    /** {@link #head}, the end of {@code text} kept. */
    public static String tail(String text, int most) {
        if (text.length() <= most) return text;
        return MARK + text.substring(whole(text, text.length() - most));
    }

    /** {@code at}, or before it the start of the surrogate pair or the escape a cut there goes through. */
    private static int whole(String text, int at) {
        int cut = at;
        if (cut > 0 && cut < text.length() && Character.isLowSurrogate(text.charAt(cut))) cut--;
        for (int i = cut - 1; i >= 0 && i >= cut - 12; i--) {
            char c = text.charAt(i);
            if (c == '\\' || c == '%' || c == '&') cut = i;
            else if (c != '#' && !(c < 0x80 && Character.isLetterOrDigit(c))) break;
        }
        return cut;
    }
}
