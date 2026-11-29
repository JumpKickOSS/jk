package trio.app;

import trio.lib.Names;
import trio.service.Greeting;

public final class Main {
    public static void main(String[] args) {
        System.out.println(new Greeting(Names.title("world")).text());
    }
}
