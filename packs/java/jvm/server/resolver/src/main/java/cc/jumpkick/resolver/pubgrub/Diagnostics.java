// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver.pubgrub;

import cc.jumpkick.host.Errors;
import cc.jumpkick.model.PackageId;
import java.util.ArrayDeque;
import java.util.Collections;
import java.util.Deque;
import java.util.HashMap;
import java.util.HashSet;
import java.util.IdentityHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.regex.Pattern;

/**
 * English explanation of an {@link UnsatisfiableException} incompatibility DAG (post-order leaves
 * then "therefore" derivations; shared nodes labeled {@code (#n)}). Optional ANSI coloring is
 * self-contained (no CLI theme dependency).
 */
public final class Diagnostics {

    /**
     * ANSI color strings for one rendered diagnostic. Callers in the CLI layer build this from the
     * live theme (so updating {@code coordVersion()} in {@code JkDarkTheme} propagates here
     * automatically); the {@link #DEFAULT} is used when no palette is supplied.
     *
     * <p>Each field is either a 24-bit SGR opener ({@code "\033[38;2;R;G;Bm"}) when color is
     * enabled, or an empty string when it is not.
     *
     * @param reset  SGR reset sequence
     * @param header color for the {@code ‼} error header (NORMAL_RED)
     * @param rail   color for the {@code │} rail glyph (BRIGHT_BLACK)
     * @param group  color for the group segment of a {@code group:artifact} coord (NORMAL_CYAN)
     * @param name   color for the artifact segment (BRIGHT_CYAN)
     * @param version color for version constraints (coordVersion — midpoint cyan/white)
     */
    public record Palette(String reset, String header, String rail, String group, String name, String version) {

        /** Default palette — hardcoded to match {@code JkDarkTheme}. Used when no palette is injected. */
        public static final Palette DEFAULT = fromRgb(
                0x00, 0xD4, 0xE0, // NORMAL_CYAN  — coordGroup
                0x00, 0xF0, 0xFF, // BRIGHT_CYAN  — coordName
                0xC1, 0xFB, 0xFC, // COORD_VERSION — coordVersion (#C1FBFC)
                0xFF, 0x33, 0x66, // NORMAL_RED   — ‼ header
                0x54, 0x6E, 0x7A); // BRIGHT_BLACK — │ rail

        /** Plain palette — no colors. */
        public static final Palette PLAIN = new Palette("", "", "", "", "", "");

        /** Build a palette from raw RGB components supplied by the CLI theme layer. */
        public static Palette fromRgb(
                int groupR,
                int groupG,
                int groupB,
                int nameR,
                int nameG,
                int nameB,
                int verR,
                int verG,
                int verB,
                int headerR,
                int headerG,
                int headerB,
                int railR,
                int railG,
                int railB) {
            return new Palette(
                    "\033[m",
                    rgb(headerR, headerG, headerB),
                    rgb(railR, railG, railB),
                    rgb(groupR, groupG, groupB),
                    rgb(nameR, nameG, nameB),
                    rgb(verR, verG, verB));
        }

        private static String rgb(int r, int g, int b) {
            return "\033[38;2;" + r + ";" + g + ";" + b + "m";
        }
    }

    /** The synthetic root package injected by PubGrubResolver — not meaningful to users. */
    private static final String ROOT_PKG = "<root>";

    private Diagnostics() {}

    public static String render(Incompatibility rootCause) {
        return render(rootCause, Palette.PLAIN);
    }

    /**
     * What a root edge says beside its version where the project did not write it: jk's own root
     * ({@code added}), or a declared one held at another version than the declared; {@code why}
     * names where the version came from.
     */
    public record Origin(boolean added, String why) {}

    public static String render(Incompatibility rootCause, Palette palette) {
        return render(rootCause, palette, Map.of());
    }

    /** @param origins the {@link Origin} of each root whose version the project did not write, by package key */
    public static String render(Incompatibility rootCause, Palette palette, Map<String, Origin> origins) {
        StringBuilder out = new StringBuilder();
        boolean ansi = !palette.reset().isEmpty();
        String bang = ansi ? palette.header() + "‼" + palette.reset() : "‼";
        out.append(bang).append(" Cannot resolve dependencies:\n");
        String rail = ansi ? palette.rail() + "  │" + palette.reset() + " " : "  │ ";
        renderInco(rootCause, out, rail, sharedNodes(rootCause), palette, writtenSelectors(rootCause), origins);
        out.append('\n');
        appendSuggestions(rootCause, out, origins);
        return out.toString();
    }

    /**
     * Best-effort actionable next steps (pin / relax). Offline; only uses info already on the
     * incompatibility DAG (e.g. NoVersions.available samples). At most three lines.
     */
    static void appendSuggestions(Incompatibility rootCause, StringBuilder out, Map<String, Origin> origins) {
        LinkedHashSet<String> lines = collectSuggestions(rootCause, origins);
        if (lines.isEmpty()) return;
        out.append("Suggestions:\n");
        int n = 0;
        for (String line : lines) {
            if (n++ >= 3) break;
            out.append("  • ").append(line).append('\n');
        }
    }

    /** The first numbers of a version. */
    private static final Pattern LINE = Pattern.compile("\\d+(\\.\\d+)?");

    /** Suggestion lines in pre-order over the DAG, each node once; {@code a} before {@code b}. */
    private static LinkedHashSet<String> collectSuggestions(Incompatibility rootCause, Map<String, Origin> origins) {
        LinkedHashSet<String> lines = new LinkedHashSet<>();
        Set<Term> absent = new HashSet<>();
        Set<Term> asked = new HashSet<>();
        boolean unasked = false;
        Set<Incompatibility> visited = identitySet();
        Deque<Incompatibility> stack = new ArrayDeque<>();
        stack.push(rootCause);
        while (!stack.isEmpty()) {
            Incompatibility inco = stack.pop();
            if (!visited.add(inco)) continue;
            if (inco.cause() instanceof Incompatibility.Cause.Derived d) {
                stack.push(d.b());
                stack.push(d.a());
            } else {
                unasked |= inco.cause() instanceof Incompatibility.Cause.NoVersions nv && nv.unasked()
                        || inco.cause() instanceof Incompatibility.Cause.Unavailable u && u.unasked();
                if (inco.cause() instanceof Incompatibility.Cause.Unavailable u
                        && LINE.matcher(u.version()).matches()) {
                    absent.add(Term.positive(u.pkg(), VersionSet.exact(u.version())));
                }
                if (inco.cause() instanceof Incompatibility.Cause.Dependency dep && isRoot(dep)) asked.add(dep.to());
                suggest(inco, lines, origins);
            }
        }
        // The project wrote the first numbers of a version: a bare one is that very release.
        absent.retainAll(asked);
        for (Term cut : absent) {
            String version = versionsOf(cut.versions());
            lines.addFirst("Write \"" + (version.indexOf('.') < 0 ? "^" : "~") + version + "\" for the newest "
                    + version + ".x of " + displayPkg(cut.pkg()) + ": \"" + version + "\" is that very version");
        }
        // Advice about versions is no use where the ones there are were not asked for.
        return unasked ? new LinkedHashSet<>(List.of("jk is offline: " + Errors.ONLINE_ONCE)) : lines;
    }

    /**
     * The selector the project wrote for each of its own edges that has one ({@code ^1.5}), by the
     * term it stands for: a set equal to one of these terms prints as the user wrote it.
     */
    private static Map<Term, String> writtenSelectors(Incompatibility rootCause) {
        Map<Term, String> written = new HashMap<>();
        Set<Incompatibility> visited = identitySet();
        Deque<Incompatibility> stack = new ArrayDeque<>();
        stack.push(rootCause);
        while (!stack.isEmpty()) {
            Incompatibility inco = stack.pop();
            if (!visited.add(inco)) continue;
            switch (inco.cause()) {
                case Incompatibility.Cause.Derived d -> {
                    stack.push(d.b());
                    stack.push(d.a());
                }
                case Incompatibility.Cause.Dependency dep
                when isRoot(dep) && dep.written() != null -> written.putIfAbsent(dep.to(), dep.written());
                default -> {}
            }
        }
        return written;
    }

    private static String versionsOf(VersionSet versions) {
        return stripBraces(versions.toString());
    }

    /** {@code versions} of {@code pkg} as the project wrote them, when one of its edges asked for exactly that set. */
    private static String spelled(String pkg, VersionSet versions, Map<Term, String> written) {
        String selector = written.get(Term.positive(pkg, versions));
        return selector != null ? selector : versionsOf(versions);
    }

    private static void suggest(Incompatibility inco, LinkedHashSet<String> lines, Map<String, Origin> origins) {
        switch (inco.cause()) {
            case Incompatibility.Cause.NoVersions nv -> {
                if (nv.unknownPackage()) {
                    // Honest: do not invent a pin for a package that does not exist.
                    return;
                }
                if (nv.available().isEmpty()) return;
                String display = displayPkg(nv.pkg());
                String candidate = nv.available().getFirst();
                // Highest-first sample from the solver — first entry is the best advertised pin.
                lines.add("Pin " + display + " to " + candidate + " (e.g. `" + pinExample(display, candidate) + "`)");
                int n = Math.min(3, nv.available().size());
                lines.add("Or allow one of [" + String.join(", ", nv.available().subList(0, n)) + "] for " + display);
            }
            case Incompatibility.Cause.Dependency dep -> {
                Origin origin = origins.get(dep.to().pkg());
                // There is nothing of the project's to relax where the root is jk's own.
                if (ROOT_PKG.equals(dep.from().pkg())
                        && !ROOT_PKG.equals(dep.to().pkg())
                        && (origin == null || !origin.added())) {
                    lines.add("Relax or remove the project constraint on "
                            + displayPkg(dep.to().pkg()));
                }
            }
            default -> {}
        }
    }

    private static Set<Incompatibility> identitySet() {
        return Collections.newSetFromMap(new IdentityHashMap<>());
    }

    private static String displayPkg(String pkg) {
        if (pkg == null || pkg.isBlank() || ROOT_PKG.equals(pkg)) return pkg;
        if (PackageId.isMavenPackageKey(pkg)) {
            try {
                return PackageId.parse(pkg).display();
            } catch (RuntimeException ignored) {
                return pkg;
            }
        }
        return pkg;
    }

    private static String pinExample(String display, String version) {
        // Prefer a coord-shaped example when display is g:a or g:a:classifier.
        if (display.contains(":")) {
            return display + ":" + version;
        }
        return display + " = \"" + version + "\"";
    }

    /**
     * The nodes under {@code rootCause} with more than one parent. The DAG is a chain as deep as
     * the solve had resolution steps, so the walks here keep their own stack and key their sets
     * by identity: a record hash of a {@code Derived} node would recurse the whole chain.
     */
    private static Set<Incompatibility> sharedNodes(Incompatibility rootCause) {
        Set<Incompatibility> shared = identitySet();
        Set<Incompatibility> visited = identitySet();
        Deque<Incompatibility> stack = new ArrayDeque<>();
        stack.push(rootCause);
        while (!stack.isEmpty()) {
            Incompatibility inco = stack.pop();
            if (!visited.add(inco)) {
                shared.add(inco);
                continue;
            }
            if (inco.cause() instanceof Incompatibility.Cause.Derived d) {
                stack.push(d.b());
                stack.push(d.a());
            }
        }
        return shared;
    }

    /**
     * One frame of the rendering walk: a node on the way in, or a {@code Derived} node whose children
     * are out; {@code conclude} is false for a link of a linear chain, whose conclusion only its
     * successor's restates.
     */
    private record Frame(Incompatibility inco, boolean childrenDone, boolean conclude) {}

    /**
     * Post-order: a derived node's inputs before its "Therefore". A shared node is numbered where
     * it first prints and is a back-reference after that; any other node prints once. A linear
     * chain, each derived node concluding from one derived node and one fact, prints its facts and
     * one conclusion: an unshared derived input of such a node draws no "Therefore" of its own.
     */
    private static void renderInco(
            Incompatibility rootCause,
            StringBuilder out,
            String prefix,
            Set<Incompatibility> shared,
            Palette palette,
            Map<Term, String> written,
            Map<String, Origin> origins) {
        Map<Incompatibility, Integer> numbered = new IdentityHashMap<>();
        Set<Incompatibility> emitted = identitySet();
        Deque<Frame> stack = new ArrayDeque<>();
        stack.push(new Frame(rootCause, false, true));
        while (!stack.isEmpty()) {
            Frame frame = stack.pop();
            Incompatibility inco = frame.inco();
            if (frame.childrenDone()) {
                if (!frame.conclude()) continue;
                out.append(prefix)
                        .append(label(inco, shared, numbered))
                        .append("Therefore, ")
                        .append(describeConclusion(inco, palette, written))
                        .append('\n');
                continue;
            }
            if (!emitted.add(inco)) {
                Integer ref = numbered.get(inco);
                if (ref != null) {
                    out.append(prefix).append("(see #").append(ref).append(")\n");
                }
                continue;
            }
            if (inco.cause() instanceof Incompatibility.Cause.Derived d) {
                stack.push(new Frame(inco, true, frame.conclude()));
                stack.push(new Frame(d.b(), false, !chainLink(d.b(), d.a(), shared)));
                stack.push(new Frame(d.a(), false, !chainLink(d.a(), d.b(), shared)));
                continue;
            }
            renderLeaf(inco, out, prefix, label(inco, shared, numbered), palette, written, origins);
        }
    }

    /**
     * True when {@code input} is a link of a linear chain: an unshared derived node whose sibling
     * input is a fact, so the node they derive restates its conclusion.
     */
    private static boolean chainLink(Incompatibility input, Incompatibility sibling, Set<Incompatibility> shared) {
        return input.cause() instanceof Incompatibility.Cause.Derived
                && !(sibling.cause() instanceof Incompatibility.Cause.Derived)
                && !shared.contains(input);
    }

    /** The {@code "#n "} prefix of a shared node's line, numbered in print order; empty for any other node. */
    private static String label(
            Incompatibility inco, Set<Incompatibility> shared, Map<Incompatibility, Integer> numbered) {
        if (!shared.contains(inco)) return "";
        Integer n = numbered.get(inco);
        if (n == null) {
            n = numbered.size() + 1;
            numbered.put(inco, n);
        }
        return "#" + n + " ";
    }

    private static void renderLeaf(
            Incompatibility inco,
            StringBuilder out,
            String prefix,
            String label,
            Palette palette,
            Map<Term, String> written,
            Map<String, Origin> origins) {
        switch (inco.cause()) {
            case Incompatibility.Cause.Derived d -> throw new IllegalStateException("derived nodes render by frame");
            case Incompatibility.Cause.Dependency dep -> {
                // A coordinate keeps its case at the head of the sentence: ch.qos.logback is a
                // name, and capitalising it spells a group id nothing publishes.
                Origin origin = isRoot(dep) ? origins.get(dep.to().pkg()) : null;
                boolean added = origin != null && origin.added();
                String from =
                        added ? "jk" : isRoot(dep.from()) ? "The project" : describe(dep.from(), palette, Map.of());
                // A negative target is a constraint: it bounds the package to the complement of
                // its set without requiring it, so it reads as what it allows.
                boolean constraint = !dep.to().positive();
                Term to = constraint ? Term.positive(dep.to().pkg(), dep.to().effectiveVersions()) : dep.to();
                out.append(prefix)
                        .append(label)
                        .append(from)
                        .append(constraint ? " constrains " : added ? " adds " : " depends on ")
                        .append(describe(to, palette, isRoot(dep) ? written : Map.of()));
                if (dep.pinnedBy() != null)
                    out.append(" (pinned by ").append(dep.pinnedBy()).append(')');
                if (origin != null) out.append(" (").append(origin.why()).append(')');
                out.append('\n');
            }
            case Incompatibility.Cause.NoVersions nv -> {
                if (nv.unasked()) {
                    out.append(prefix)
                            .append(label)
                            .append(Errors.OFFLINE)
                            .append(colorPkg(nv.pkg(), palette))
                            .append(' ')
                            .append(colorVersion(spelled(nv.pkg(), nv.requested(), written), palette))
                            .append(" is not on this machine\n");
                    if (!nv.available().isEmpty()) {
                        out.append(prefix)
                                .append("  on this machine: ")
                                .append(colorVersion(String.join(", ", nv.available()), palette))
                                .append('\n');
                    }
                } else if (nv.unknownPackage()) {
                    out.append(prefix)
                            .append(label)
                            .append("Package ")
                            .append(colorPkg(nv.pkg(), palette))
                            .append(" was not found in any repository\n");
                } else {
                    out.append(prefix)
                            .append(label)
                            .append("No versions of ")
                            .append(colorPkg(nv.pkg(), palette))
                            .append(" match ")
                            .append(colorVersion(spelled(nv.pkg(), nv.requested(), written), palette))
                            .append('\n');
                    if (!nv.available().isEmpty()) {
                        out.append(prefix)
                                .append("  available: ")
                                .append(colorVersion(String.join(", ", nv.available()), palette));
                        // Hint that the list may be truncated (solver samples highest-first).
                        if (nv.available().size() >= 12) {
                            out.append(", …");
                        }
                        out.append('\n');
                    }
                }
                for (String note : nv.notes()) {
                    out.append(prefix).append("  ").append(note).append('\n');
                }
            }
            case Incompatibility.Cause.Unavailable u ->
                out.append(prefix)
                        .append(label)
                        .append(colorPkg(u.pkg(), palette))
                        .append(' ')
                        .append(colorVersion(u.version(), palette))
                        .append(
                                u.unreadable()
                                        ? " is skipped: " + u.reason() + "\n"
                                        : u.unasked()
                                                ? " is skipped: jk is offline and its POM is not on this machine\n"
                                                : u.declaredOnly()
                                                        ? " is in no declared repository; skipped\n"
                                                        : " is listed but cannot be downloaded; skipped\n");
            case Incompatibility.Cause.BudgetExceeded b ->
                out.append(prefix)
                        .append(label)
                        .append("Resolution budget exceeded: ")
                        .append(b.reason())
                        .append('\n');
            case Incompatibility.Cause.Root r ->
                out.append(prefix).append(label).append("The project\n");
        }
    }

    private static String describeConclusion(Incompatibility inco, Palette palette, Map<Term, String> written) {
        boolean ansi = !palette.reset().isEmpty();
        List<Term> terms = inco.terms();
        if (terms.isEmpty()) return "this combination is impossible";
        // All-root conclusion: plain prose instead of exposing the synthetic <root> token.
        boolean allRoot = terms.stream().allMatch(t -> ROOT_PKG.equals(t.pkg()));
        if (allRoot) return "the project's requirements cannot be resolved";
        StringBuilder sb = new StringBuilder();
        for (int i = 0; i < terms.size(); i++) {
            if (i > 0) sb.append(" and ");
            sb.append(describeForConclusion(terms.get(i), palette, written));
        }
        sb.append(" cannot be resolved");
        return sb.toString();
    }

    /** Compact user-facing version of {@link Term#toString()}; {@code written} as {@link #spelled}. */
    private static String describe(Term term, Palette palette, Map<Term, String> written) {
        boolean ansi = !palette.reset().isEmpty();
        if (isRoot(term)) return "the project";
        String prefix = term.positive() ? "" : "not ";
        VersionSet vs = term.versions();
        if (vs instanceof VersionSet.Range r
                && r.min() != null
                && r.max() != null
                && r.minInclusive()
                && r.maxInclusive()
                && r.min().equals(r.max())) {
            return prefix + colorPkg(term.pkg(), palette) + " " + colorVersion(r.min(), palette);
        }
        return prefix + colorPkg(term.pkg(), palette) + " " + colorVersion(spelled(term.pkg(), vs, written), palette);
    }

    /** Like {@link #describe} but used inside conclusion sentences (already lower-case context). */
    private static String describeForConclusion(Term term, Palette palette, Map<Term, String> written) {
        boolean ansi = !palette.reset().isEmpty();
        if (isRoot(term)) return "the project";
        return describe(term, palette, written);
    }

    /** True when the term refers to the synthetic PubGrub root package. */
    private static boolean isRoot(Term term) {
        return ROOT_PKG.equals(term.pkg());
    }

    private static boolean isRoot(Incompatibility.Cause.Dependency dep) {
        return ROOT_PKG.equals(dep.from().pkg());
    }

    /**
     * Color a package coordinate. {@code group:artifact} gets group in coordGroup and artifact in
     * coordName; bare/synthetic names fall back to coordName.
     */
    private static String colorPkg(String pkg, Palette palette) {
        boolean ansi = !palette.reset().isEmpty();
        String shown = displayPkg(pkg);
        if (!ansi) return shown;
        int colon = shown.indexOf(':');
        if (colon < 0) return palette.name() + shown + palette.reset();
        // group:artifact — color first segment only (classifier/!type stay with name color)
        return palette.group()
                + shown.substring(0, colon)
                + palette.reset()
                + ":"
                + palette.name()
                + shown.substring(colon + 1)
                + palette.reset();
    }

    private static String colorVersion(String version, Palette palette) {
        boolean ansi = !palette.reset().isEmpty();
        if (!ansi) return version;
        return palette.version() + version + palette.reset();
    }

    /** Strip PubGrub's {@code {…}} wrapper from single-version VersionSet strings. */
    private static String stripBraces(String s) {
        if (s.length() >= 2 && s.charAt(0) == '{' && s.charAt(s.length() - 1) == '}') {
            return s.substring(1, s.length() - 1);
        }
        return s;
    }
}
