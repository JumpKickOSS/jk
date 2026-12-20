// Package output decides what each of the client's two output streams may carry, and writes the
// machine stream.
//
// Three modes, judged per stream:
//
//   - Interactive: colour, glyph chrome, hyperlinks, and on a real terminal a live region.
//   - Plain: no escape byte, ASCII chrome, no live region. A stream that is not a terminal is
//     plain, whether a file or a pipe; so are TERM=dumb, CI and --no-ansi.
//   - Machine: stdout is JSONL (-O jsonl, or JK_OUTPUT=jsonl, on a command that prints it).
//
// Decide is a pure function of its Inputs (environment lookup, a terminal fact per stream, the
// config-file layer and the parsed flags), so every rule is table-tested. The rules, in order:
//
//  1. --no-ansi, and agent mode (which implies it), turn everything off.
//  2. A force switch (--color always, JK_FORCE_ANSI, force-ansi in config) keeps colour, chrome
//     and hyperlinks on a non-terminal, never a live region.
//  3. TERM=dumb or a CI (ci.Detect: CI or a well-known CI's own variable) turns ANSI off.
//  4. Otherwise a stream carries ANSI exactly when it is a terminal.
//
// Colour additionally follows the --color choice (auto honours NO_COLOR); hyperlinks follow
// --no-osc; a live region needs a real terminal and no CI, JK_NONINTERACTIVE or TERM=dumb.
package output
