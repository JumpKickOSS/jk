// Package journal is what a build leaves behind: the durable record of every job, the results
// file an agent reads after a build, the details transcript, test results in the neutral model
// with per-case history, and the step walls the ETA model prices from.
//
// # Recording
//
// The daemon calls [Journal.Begin] when a job is submitted, before its first event, so the
// job-started event can carry the run's build number and details path. It then tees every event
// of the job into [Recorder.Consume], in order, and calls [Recorder.Close] when the job is gone.
// Consuming job-finished settles the run synchronously: when Consume returns, the record, the
// results file and the histories are on disk, so the daemon may answer the submit with paths that
// already hold the run. A job whose job-finished never arrives is settled incomplete by Close.
//
// # On disk
//
// Everything lives under the journal root (a state directory the daemon chooses). Nothing is
// versioned: every JSON object is additive, readers ignore fields they do not know, and an absent
// field reads as its zero.
//
//	<root>/jobs                         the last job id handed out (NextJob; jobs.lock beside it)
//	<root>/workspaces/<key>/            one per workspace root; key = leaf + "-" + 12 hex of sha256(path)
//	    workspace.json                  {"dir": "<workspace root, forward slashes>"}
//	    seq                             the last build number handed out
//	    test-history.jsonl              one line per test case or container: recent outcome marks
//	                                    (P passed, F failed, S skipped, A aborted, R passed on a
//	                                    rerun), recent walls; rewritten after each run with tests
//	    step-history.jsonl              one line per finished run: its shape, frontier and every
//	                                    step's status and walls; appended, compacted past twice
//	                                    the runs kept
//	    runs/<build-number>/
//	        record.json                 the Record; written "running" at Begin, rewritten at the
//	                                    end. It is the commit point, written after every other file
//	        summary.json                the Summary (the record's head), for listing
//	        details.jsonl               every job event, one per line, exactly as on the wire
//	                                    (protocol.JobEvent JSON); appended live, flushed every
//	                                    FlushInterval, readable mid-run (tail -F)
//	        tests.jsonl                 the run's test results: {"kind":"container",…} and
//	                                    {"kind":"case",…} lines (CaseRecord, ContainerRecord)
//	        jk-results.md               the results file (UTF-8 with a byte-order mark)
//
// A copy of the results file also goes to <workspace>/target/jk-results.md (Meta.LatestResults).
//
// Build numbers rise per workspace and are never reused: a number is reserved by creating its run
// directory, which is exclusive.
//
// # Crash safety
//
// A record stays "running" until its job settles. [Open] finds every running record whose daemon
// is gone, replays its details.jsonl through the same fold the live recorder uses, renders its
// results file, and rewrites it "incomplete" (or "finished", when job-finished reached the
// transcript before the crash): every step it reached is kept, steps in flight read
// "interrupted". Reads of a running record no live recorder owns report it incomplete.
//
// # Retention
//
// After each run settles, its workspace keeps at most Options.MaxRuns finished runs (no-op runs
// go first, never the newest) and none older than Options.MaxAge. Running runs are never pruned. The test history
// drops tests not seen within MaxAge and keeps Options.TestHistoryRuns marks per test; the step
// history keeps Options.StepHistoryRuns runs. [Journal.Prune], the daemon's maintenance, does the
// same for the workspaces nobody builds in, and removes one whose directory is gone with its last
// run.
//
// # Two daemons
//
// A home may have more than one daemon (a successor and its draining predecessor; Windows' two
// elevations; the host's and a container's), each with a Journal over the one root. A job id is
// the home's, so it names one run whichever daemon is asked. The files of a workspace both write
// are written under its lock file, and every query first brings the index up to the disk: runs
// the other recorded or pruned, known by the directories' time stamps. A running record names its
// owner; another daemon recovers it only once that owner is gone (Options.OwnerAlive).
package journal
