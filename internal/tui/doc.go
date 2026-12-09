// Package tui renders jk's human and machine output: the theme and its three glyph modes, the
// building blocks every command settles with (the wedge chip, status lines, dotted detail rows,
// trees, durations and sizes as jk spells them), and the progress display that turns a stream of
// protocol job events into one of three outputs.
//
// # Modes
//
// Which renderer runs is decided by output.Decide, never here:
//
//   - Interactive (Caps.Live): a live region painted in place through term.Region — the wedge
//     header with the overall bar, ETA and clock, the running and failed work rows, the last few
//     finished members — plus OSC 9;4 or OSC 7501 terminal status. It settles to one wedge line.
//   - Plain: append-only lines, no escape byte, ASCII only. On a terminal (--no-ansi, TERM=dumb,
//     CI) the run speaks in "jk: * Build > subject :: N% (ETA …) - status" lines at the cadence
//     the earlier client's JkManagerPlainView kept (stage changes, a member built, a 30 s
//     heartbeat, the final done); on a pipe or file it prints each member's block as the member finishes and the
//     settle line.
//   - Machine (-O jsonl): one JSON object per job event under the output.Printer envelope, and
//     exactly one terminal job-finished line on every outcome, failures before the job started
//     included.
//
// # Audiences
//
// The two human renderers show errors, warnings, notices and result notes; network notes when the
// run did not succeed; info diagnostics and operational notes only under -v (humanSees,
// heldNotes). The machine renderer writes every event whatever the flags (AGENTS.md, "Output:
// three audiences").
//
// # Around the run
//
// A live region also keeps the terminal's title ("◐ JumpKick - Building shop...", the glyph
// swapping every 500 ms) and clears it when it settles; it gives the screen back on Ctrl-Z
// (Suspender) and repaints on fg. A run that settles may send a desktop notification (Notifier,
// OSC 99) under the notify policy. A test run prints its slowest containers and cases above the
// settle line (Slowest), and -O jsonl writes them as one slowest-tests line before job-finished.
// The downloads in flight lead the live tree with one row per transfer.
//
// Also here: Table (the box-drawn table every report prints), DrainView (jk daemon stop's live
// region), and the form sub-package (prompts, forms and wizards in all three modes).
//
// # Look
//
// The palette, chip geometry, bar gradient, glyphs and the plain-ASCII rewrite are the earlier
// client's (cli/theme/JkDarkTheme, cli/tui/JkWedge, ProgressBar, Glyphs, PlainAscii), so a person
// who used it sees the same lines. Colours always go out as truecolor, as it sent them.
//
// Nothing here names a language: members are workspace paths, steps carry open kind strings, and
// a stage the client has never heard of is rendered by its name.
package tui
