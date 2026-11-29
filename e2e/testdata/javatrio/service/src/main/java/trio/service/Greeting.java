package trio.service;

import lombok.Value;
import trio.lib.Names;

@Value
public class Greeting {
    String name;

    public String text() {
        return "Hello, " + Names.title(name) + "!";
    }
}
