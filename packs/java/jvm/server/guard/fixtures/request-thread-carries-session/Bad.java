package fx.threads;

class Bad {
    Thread pump(Runnable body) {
        return Thread.ofPlatform().name("jk-worker-pump").start(body);
    }
}
