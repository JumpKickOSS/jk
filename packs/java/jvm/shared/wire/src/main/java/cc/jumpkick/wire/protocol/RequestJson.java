// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.wire.protocol;

import cc.jumpkick.jsonl.JsonFields;
import java.util.List;
import org.jspecify.annotations.Nullable;

/** Ordered JSON writer for job requests and their optional shared fields. */
final class RequestJson {
    private final JsonFields fields;

    private RequestJson(JsonFields fields) {
        this.fields = fields;
    }

    /** A request or event line, opened with its discriminator. */
    static RequestJson request(String type) {
        return new RequestJson(JsonFields.object()).string(EngineProtocol.TYPE_FIELD, type);
    }

    RequestJson bool(String name, boolean value) {
        fields.bool(name, value);
        return this;
    }

    RequestJson number(String name, int value) {
        fields.number(name, value);
        return this;
    }

    RequestJson string(String name, @Nullable String value) {
        fields.string(name, value);
        return this;
    }

    RequestJson array(String name, @Nullable List<String> values) {
        fields.array(name, values);
        return this;
    }

    String finish() {
        return fields.finish();
    }
}
