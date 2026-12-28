// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.ProcessEnv;
import java.io.FileDescriptor;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;

/**
 * The connection jkd gave this process: the two files its environment names, opened before anything
 * else runs. The standard streams are not the protocol's: an annotation processor, a compiler
 * plugin or a process either starts prints to descriptor 1 and reads descriptor 0 as it likes, and
 * what it prints is this process's log. On stdout, one print with no newline took the message after it.
 */
final class ProtocolChannel {

    private ProtocolChannel() {}

    /** The connection, and {@code System.out} sent where {@code System.err} goes. */
    static Rpc open() throws IOException {
        PrintStream err = printToLog();
        FileInputStream in = new FileInputStream(name(ChildEnv.CHANNEL_IN));
        return new Rpc(in, new FileOutputStream(name(ChildEnv.CHANNEL_OUT)), err);
    }

    /** Sends {@code System.out} to this process's log, its stderr, which it answers. */
    static PrintStream printToLog() {
        PrintStream err = new PrintStream(new FileOutputStream(FileDescriptor.err), true, StandardCharsets.UTF_8);
        System.setOut(err);
        return err;
    }

    private static String name(String variable) throws IOException {
        String name = ProcessEnv.get(variable);
        if (name == null || name.isEmpty())
            throw new IOException(variable + " is not set: jkd starts this program and names its channel there");
        return name;
    }
}
