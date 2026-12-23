// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.wire.protocol;

/** The {@code "type"} discriminators of the JSON lines whose codecs live in this package's records. */
public final class EngineProtocol {

    private EngineProtocol() {}

    public static final String TYPE_FIELD = "type";

    /** The IDE model's line ({@link IdeWireModel#encode()}). */
    public static final String IDE_MODEL_ACK = "ide-model-ack";
}
