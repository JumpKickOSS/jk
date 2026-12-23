package fixture;

import java.util.List;

/** The variable named for jkd to seal its value, and a digest of something that is no value. */
final class Ok {
    void token(List<Object> inputs, String name) {
        inputs.add(J.obj("env", name));
        String jar = "env-probe-2-" + Hashing.sha256Hex(name);
    }
}
