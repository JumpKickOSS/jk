package trio.lib;

import org.apache.commons.lang3.StringUtils;

public final class Names {
    private Names() {}

    public static String title(String s) {
        return StringUtils.capitalize(s);
    }
}
