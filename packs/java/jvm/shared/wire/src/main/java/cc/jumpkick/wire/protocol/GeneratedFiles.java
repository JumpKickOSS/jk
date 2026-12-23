// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.wire.protocol;

import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * Generator file payloads: parallel absolute {@code paths}/{@code contents}, {@code notes} as {@code
 * severity|message}. Non-null {@code error} is printable.
 */
public record GeneratedFiles(@Nullable String error, List<String> paths, List<String> contents, List<String> notes) {

    public static GeneratedFiles error(String message) {
        return new GeneratedFiles(message, List.of(), List.of(), List.of());
    }
}
