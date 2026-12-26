// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.discovery.MiseProbe;
import cc.jumpkick.host.GraalLauncher;
import cc.jumpkick.jdk.JdkVendor;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.TreeMap;
import java.util.concurrent.ConcurrentHashMap;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The {@code jdk} toolchain kind described as data (the pack contract's {@code ToolchainKindDecl}):
 * jkd's toolchain service finds, identifies and activates JDKs from this alone. Vendor ids and
 * their aliases come from {@link JdkVendor}; the discovery roots are the ones the
 * {@code cc.jumpkick.discovery} probes walk.
 */
final class JdkToolchain {

    static final String KIND = "jdk";

    /** GraalVM Community's vendor id: the GraalVM jk may download without asking. */
    static final String GRAALVM_CE = "graalvm-ce";

    /** Oracle GraalVM's vendor id. Its licence is the user's to accept, so it is downloaded only when named. */
    static final String ORACLE_GRAALVM = "graalvm";

    /**
     * The vendor of the build with {@code native-image} by the vendor its release file names, where
     * two builds of one maker name the same: Oracle's GraalVM and OpenJDK, Mandrel and Temurin.
     */
    private static final Map<String, Object> GRAALVM_OF = J.obj("openjdk", ORACLE_GRAALVM, "temurin", "mandrel");

    private JdkToolchain() {}

    /**
     * mise's JDK installs under its default data directory, as {@link MiseProbe} (the owner of
     * mise's layout) resolves it with no variable set, in the descriptor's {@code ~/} form.
     */
    static String miseJavaInstalls() {
        Path dir =
                MiseProbe.resolveDataDir(name -> null, "~").resolve("installs").resolve("java");
        return dir.toString().replace('\\', '/') + "/*";
    }

    static Map<String, Object> decl() {
        return J.obj(
                "kind", KIND,
                "label", "JDK",
                "level", J.obj("components", 1, "compat", "floor"),
                "identity", "{vendor}-{version}",
                "channels", J.list("lts"),
                "vendors", J.obj("aliases", aliases(), "preferred", preferred()),
                "discover",
                        J.obj(
                                "env", J.list("JAVA_HOME", "JDK_HOME"),
                                "dirs",
                                        J.list(
                                                "~/.jdks/*",
                                                "~/.jk/jdks/*",
                                                "$SDKMAN_DIR/candidates/java/*",
                                                "~/.sdkman/candidates/java/*",
                                                "~/.asdf/installs/java/*",
                                                miseJavaInstalls(),
                                                "~/.jabba/jdk/*",
                                                "~/.cache/coursier/jvm/*",
                                                "~/.gradle/jdks/*",
                                                "~/Library/Java/JavaVirtualMachines/*",
                                                "/Library/Java/JavaVirtualMachines/*",
                                                "/usr/lib/jvm/*",
                                                "/usr/lib64/jvm/*",
                                                "/usr/java/*",
                                                "/usr/local/java/*",
                                                "/opt/java/*",
                                                "/opt/homebrew/opt/openjdk*/libexec/openjdk.jdk"),
                                "onPath", J.list(J.obj("name", "javac", "up", 1)),
                                "homeSubdirs", J.list("Contents/Home")),
                "inspect",
                        J.obj(
                                "markers", J.list("bin/java{exe}", "bin/javac{exe}"),
                                "versionFile",
                                        J.obj(
                                                "path", "release",
                                                "version", "^JAVA_RUNTIME_VERSION=\"([0-9][0-9.]*)",
                                                "vendor", "^IMPLEMENTOR=\"([^\"]+)\""),
                                "probe",
                                        J.obj(
                                                "argv",
                                                        J.list(
                                                                "bin/java{exe}",
                                                                "-XshowSettings:properties",
                                                                "-version"),
                                                "stream", "stderr",
                                                "version", "java\\.runtime\\.version = ([0-9][0-9.]*)",
                                                "vendor", "java\\.vendor = (.+)"),
                                "features",
                                        J.list(J.obj(
                                                "name",
                                                GraalLauncher.NAME,
                                                "marker",
                                                "bin/" + GraalLauncher.NAME + "{exe}",
                                                "activate",
                                                J.obj("env", J.obj("GRAALVM_HOME", "{home}")),
                                                "supplement",
                                                true,
                                                "vendors",
                                                GRAALVM_OF,
                                                "table",
                                                "native.graal"))),
                "activate", J.obj("path", J.list("bin"), "env", J.obj("JAVA_HOME", "{home}")),
                "catalog", J.obj("fromPack", true, "ttlMs", JdkCatalogs.TTL_MS));
    }

    /** Reported IMPLEMENTOR spellings and catalog ids, each to the vendor id jk uses (its JetBrains prefix). */
    private static Map<String, Object> aliases() {
        Map<String, Object> m = new TreeMap<>();
        m.put("Eclipse Adoptium", "temurin");
        m.put("Amazon.com Inc.", "corretto");
        m.put("Azul Systems, Inc.", "zulu");
        m.put("BellSoft", "liberica");
        m.put("Oracle Corporation", "openjdk");
        m.put("SAP SE", "sapmachine");
        m.put("JetBrains s.r.o.", "jbr");
        m.put("International Business Machines Corporation", "semeru");
        m.put("Microsoft", "microsoft");
        m.put("GraalVM Community", GRAALVM_CE);
        for (JdkVendor v : JdkVendor.values()) {
            String id = vendorId(v);
            if (id == null) continue;
            v.sdkmanSuffix().ifPresent(s -> m.putIfAbsent(s, id));
            v.foojayDistro().ifPresent(s -> m.putIfAbsent(s, id));
            m.putIfAbsent(v.displayName(), id);
        }
        return m;
    }

    private static List<Object> preferred() {
        List<Object> out = new ArrayList<>();
        for (JdkVendor v : JdkVendor.PREFERENCE) {
            String id = vendorId(v);
            if (id != null) out.add(id);
        }
        return out;
    }

    static @Nullable String vendorId(JdkVendor v) {
        if (v == JdkVendor.UNKNOWN) return null;
        return v.jbPrefix().orElse(v.name().toLowerCase(Locale.ROOT).replace('_', '-'));
    }

    /** The identity of the JDK at {@code home} under this kind's template, from its release file. */
    static String identityOf(Path home) {
        String stamp;
        try {
            BasicFileAttributes a = Files.readAttributes(home.resolve("release"), BasicFileAttributes.class);
            stamp = a.size() + " " + a.lastModifiedTime().toMillis();
        } catch (IOException e) {
            stamp = "-";
        }
        String[] known = IDENTITIES.get(home);
        if (known != null && known[0].equals(stamp)) return known[1];
        String id = readIdentity(home);
        IDENTITIES.put(home, new String[] {stamp, id});
        return id;
    }

    /** {@link #identityOf} by home, with the release file's size and mtime it was read at: a plan asks per member. */
    private static final Map<Path, String[]> IDENTITIES = new ConcurrentHashMap<>();

    private static String readIdentity(Path home) {
        String version = System.getProperty("java.runtime.version", "0");
        String vendor = "";
        try {
            String release = Files.readString(home.resolve("release"));
            String v = group(release, "^JAVA_RUNTIME_VERSION=\"([0-9][0-9.]*)");
            if (v == null) v = group(release, "^JAVA_VERSION=\"([0-9][0-9.]*)");
            if (v != null) version = v;
            String impl = group(release, "^IMPLEMENTOR=\"([^\"]+)\"");
            if (impl != null) vendor = impl;
        } catch (IOException e) {
            // no release file: the running JVM's version stands
        }
        Matcher m = Pattern.compile("^[0-9][0-9.]*").matcher(version);
        if (m.find()) version = m.group();
        Object id = aliases().get(vendor);
        String vendorId =
                id instanceof String s ? s : vendor.toLowerCase(Locale.ROOT).replace(' ', '-');
        if (GRAALVM_OF.get(vendorId) instanceof String graalvm
                && GraalLauncher.in(home).isPresent()) vendorId = graalvm;
        return vendorId.isEmpty() ? version : vendorId + "-" + version;
    }

    /** The vendor id of {@code named}, a vendor as a manifest writes it (graalce, for one). */
    static String vendorNamed(String named) {
        for (Map.Entry<String, Object> e : aliases().entrySet()) {
            if (e.getKey().equalsIgnoreCase(named)) return String.valueOf(e.getValue());
        }
        return named;
    }

    private static @Nullable String group(String text, String regex) {
        Matcher m = Pattern.compile(regex, Pattern.MULTILINE).matcher(text);
        return m.find() ? m.group(1) : null;
    }
}
