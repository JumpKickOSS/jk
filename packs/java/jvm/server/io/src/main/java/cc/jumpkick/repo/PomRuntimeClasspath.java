// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

/**
 * Runtime classpath for a thin jar from its Maven POM and the local repo layout.
 *
 * <p>Walks the <em>effective</em> POM ({@link EffectivePomBuilder}: parent-chain properties, BOM
 * imports, {@code dependencyManagement} version/scope defaults) and follows compile/runtime
 * dependencies (transitives included; {@code provided} / {@code test} / {@code optional}
 * transitives skipped). Artifacts are taken from {@code repos/jk-local}, {@code repos/jumpkick},
 * {@code repos/central} and {@code repos/google}, fetching a miss from the HTTP remotes — the
 * built-in repository set a lock resolves against, Google's Android Maven included, so a worker
 * whose closure lives only there (the Android worker's apksig) resolves from an empty store.
 *
 * <p>The whole POM graph a launch walks is staged into the store when the worker is installed, so a
 * fork resolves from disk: a launch that still finds a POM missing is an install that did not
 * finish, and it fails naming the coordinate and the install, rather than treating the artifact as
 * a jar without dependencies and letting the worker die later on a class its pruned subtree
 * carried.
 */
public final class PomRuntimeClasspath {

    /**
     * Product store the host engine uses. Sandboxed test JVMs ({@code JK_HOME} under {@code
     * target/test-jk-home}) cannot see Zinc there; the host passes this so a workspace-built worker
     * still resolves its POM closure.
     */
    public static final String HOST_STORE_PROPERTY = "jk.host.store";

    /**
     * System property naming the Maven local repository of the host whose store {@link
     * #HOST_STORE_PROPERTY} names. A sandboxed JVM's own local repository is a throwaway, so the
     * host store's Central artifacts are read from this one.
     */
    public static final String HOST_M2_PROPERTY = "jk.host.m2";

    private PomRuntimeClasspath() {}
}
