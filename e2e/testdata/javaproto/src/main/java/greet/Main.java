package greet;

import greet.proto.Hello;

public final class Main {
    public static void main(String[] args) throws Exception {
        Hello h = Hello.newBuilder().setName(args.length > 0 ? args[0] : "proto").setTimes(2).build();
        Hello back = Hello.parseFrom(h.toByteArray());
        System.out.println("hello " + back.getName() + " x" + back.getTimes());
    }
}
