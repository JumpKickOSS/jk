// Package term is jk's terminal layer: the controlling terminal and its input modes, key
// decoding, styled output and display width, OSC status reporting, and the live region painter.
//
// It ports the behaviour of jk's earlier client terminal library; it is not a terminal UI framework.
// The rules it keeps:
//
//   - One controlling terminal per process, opened on /dev/tty (POSIX) or CONIN$/CONOUT$
//     (Windows), never on file descriptors 0, 1 or 2, so redirected stdio does not matter and
//     closing a session never closes the process's own streams. [Controlling] returns it, or a
//     non-live session when there is none; only [Shutdown] closes its descriptors.
//   - Named input modes ([ModeCooked], [ModePrompt], [ModePlanKeys], [ModeInheritChild]) on a
//     stack: [Session.Enter] pushes one and the returned [ModeGuard] pops it. The original
//     settings, captured when the terminal is opened, are what cooked restores.
//   - Timed reads are clock driven: poll or select (POSIX), WaitForSingleObject and
//     PeekConsoleInputW (Windows), non-blocking reads, no helper goroutine parked in a read.
//   - No terminfo and no terminal queries on open: size comes from ioctl or the console API, then
//     $LINES/$COLUMNS, then 24x80.
//   - Styles emit attribute-leading SGR (1;38;2;r;g;b, never colour first) and never rewrite
//     glyphs. Display width strips CSI and OSC and sums wcwidth.
//   - [RegionPainter] repaints a live region in place, writing only the cells that changed.
//
// Which output mode a stream gets (ANSI, plain, JSONL) is decided elsewhere; this package supplies
// the facts that decision needs ([StdoutIsTTY], [StderrIsTTY], [ControllingIsTTY],
// [DetectColorDepth], [CurrentSize]) and the primitives it renders with.
//
// [Memory] is an in-memory session for tests, and the vtscreen sub-package is a small virtual
// terminal that turns written bytes back into the cells a person would see.
package term
