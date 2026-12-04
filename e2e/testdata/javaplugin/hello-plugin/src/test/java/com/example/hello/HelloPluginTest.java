package com.example.hello;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

// jk's test runner starts this JVM through the SDK's worker host (PluginMain) on the plugin's own
// class path, so the test passes only when the SDK's POM brings what the SDK runs on (JK-SKECW).
class HelloPluginTest {

    @Test
    void speaks_with_the_id_its_manifest_declares() {
        assertEquals("hello", new HelloPlugin().manifest().id());
    }
}
