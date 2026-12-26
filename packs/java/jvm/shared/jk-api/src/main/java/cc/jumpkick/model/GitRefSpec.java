// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import java.util.Objects;

/**
 * Git ref to resolve: {@link Tag}, {@link Branch}, or {@link Rev}. All pin in {@code jk-lock.toml};
 * only {@code jk update -g}/{@code jk fetch} re-resolves (branch tip moves; tag/rev should not).
 * Shallow clone is governed by {@link GitSource#shallow()}, not this type alone.
 */
public sealed interface GitRefSpec {

    record Tag(String name) implements GitRefSpec {
        public Tag {
            Objects.requireNonNull(name, "name");
        }
    }

    record Branch(String name) implements GitRefSpec {
        public Branch {
            Objects.requireNonNull(name, "name");
        }
    }

    record Rev(String sha) implements GitRefSpec {
        public Rev {
            Objects.requireNonNull(sha, "sha");
        }
    }
}
