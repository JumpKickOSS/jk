package fx.virtual;

import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.StructuredTaskScope;
import java.util.stream.Gatherer;
import java.util.stream.Gatherers;

class Bad {
    ExecutorService pool() {
        return Executors.newVirtualThreadPerTaskExecutor();
    }

    Thread one(Runnable body) {
        return Thread.ofVirtual().start(body);
    }

    Thread another(Runnable body) {
        return Thread.startVirtualThread(body);
    }

    Gatherer<String, ?, Integer> several() {
        return Gatherers.mapConcurrent(4, String::length);
    }

    StructuredTaskScope<Object, Void> scope() {
        return StructuredTaskScope.open();
    }
}
