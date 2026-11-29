// Package form asks a person questions: single prompts, confirmations and whole forms, on a live
// terminal, as plain lines, or not at all.
//
// # The asker
//
// An [Asker] is built with [New] from a [Config]: a mode, a term.Session for a live asker, a
// reader and writer for a plain one, a tui.Theme, and AssumeYes for --yes. [Decide] picks the
// mode from the facts a command has ([Facts]): nobody can answer when the run is forced
// non-interactive (CI, JK_NONINTERACTIVE, TERM=dumb, agent mode, machine output) or stdin is not
// a terminal; a live terminal under ANSI asks live; anything else asks in plain lines.
//
// Its methods ask one question each and return the answer:
//
//   - [Asker.Confirm]: yes/no. y and n answer at once, ← → and Tab move, Enter takes the focused
//     one (the default, else No). Plain: "Label [y/N]: ", re-asked on anything but y/yes/n/no.
//   - [Asker.InlineConfirm]: yes/no on the row of a lead the caller painted ("<lead> Yes No"),
//     discarding keys typed before it appeared. Plain: "<lead> [Y/n]: ".
//   - [Asker.Line]: a line of text with a pattern; the default is a placeholder, Enter takes it,
//     Tab or → types it in. A miss or an empty required line shows a red row and keeps asking.
//   - [Asker.Select]: one option. Up to five that fit the width are one inline row (← →, the
//     focused one a pill, its help under the row); more are a radio list (↑ ↓, ten rows at a
//     time, "n of m"). Plain: a numbered menu read as a position, an id or a label.
//   - [Asker.MultiSelect]: any subset. ↑ ↓ move, Space toggles, a toggles all, Enter takes the
//     ticks in option order. Plain: "1 3", "1,3", ids, "all", "none".
//   - [Asker.Typeahead]: one of a searched list, refreshed on every edit, eight matches shown.
//     Plain: a line is a query; an exact id or a single match answers, several are numbered.
//   - [Asker.Path]: a directory with Tab completion ([Directories]: one candidate fills in,
//     several fill the common prefix and are listed; "~/" is the home directory; dot-directories
//     only once a dot is typed). Plain: the line as typed.
//
// [Asker.Run] walks a [Form] (titled [Step]s of [Field]s) under a "≡ Title › Step" wedge per step:
// a field whose When is false takes its default unseen, an advanced field with a default takes it
// unasked, an answer given up front is shown settled, and every other field is asked with the
// widget for its kind. The result is settled by [Form.Check]. [Form.Command] spells the command
// line that gives the same answers, and [Asker.Summary] prints it.
//
// # Modes
//
// Live: the question is a region repainted in place on the session (term.RegionPainter): a
// "■  Label  help" row over the body, in term.ModePrompt with the cursor hidden. Keys come from
// Session.ReadKey, polled so a context that ends or a terminal that goes away is noticed. Once
// answered, the region is replaced by its settled row, "□  Label ➜ answer": a green arrow and the
// answer in italic (the house style for every answered question). Esc, Ctrl-C, a cancelled
// context or a lost terminal leave "✘  Label" in red. The mode is popped and the cursor shown
// again however the question ends.
//
// Plain: append-only ASCII lines, no escape byte: the label, a menu if any, "cue: ", and
// "-> answer". End of input takes the default; a question without one has no answer, and every
// question after it takes its default without reading ([Asker.Ended]).
//
// Unattended (or AssumeYes): nothing is asked or written. Each question takes its default, and a
// question with none fails with a [*NoAnswerError] ("<key> needs a value"); a form fails with a
// [*UnsettledError] listing each field. Confirm and InlineConfirm decline unattended, and accept
// under AssumeYes, so a destructive step runs without a person only when --yes says so.
//
// # Errors
//
// Ctrl-C on a live question is [ErrInterrupted], for the caller to map to exit 130. Backing out
// (Esc, a lost terminal, an ended context) is [ErrCancelled]. A question nobody can answer is
// [ErrNoAnswer]. Test them with errors.Is.
package form
