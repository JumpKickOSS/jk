package protocol

var (
	exRunTotals  = TestTotals{Total: 12, Passed: 9, Failed: 1, Skipped: 1, Aborted: 1, Replayed: 2, PassedOnRerun: 1, Containers: 3, DurationMs: 830}
	exRunSummary = RunSummary{
		Workspace: "/work", Dir: "/work/app", BuildNumber: 27, Job: 7, Origin: "c1", Verb: "test", Trigger: "cli",
		Session: "tty:/dev/pts/3", Commit: "0a1b2c3d", State: RunFinished, Status: JobFailed, ExitCode: ExitTestsFailed,
		Noop: "up to date", BegunAt: 1767225600000, StartedAt: 1767225600050, FinishedAt: 1767225605120, DurationMs: 5120,
		Errors: 1, Warnings: 2, Members: 2, FailedMembers: 1, Tests: &exRunTotals,
		DetailsPath: "/state/workspaces/work-0123456789ab/runs/27/details.jsonl",
		ResultsPath: "/state/workspaces/work-0123456789ab/runs/27/results.md",
	}
	exRunRecord = RunRecord{
		Workspace: "/work", Dir: "/work/app", BuildNumber: 27, Job: 7, Origin: "c1", Verb: "test", Trigger: "cli",
		Session: "tty:/dev/pts/3", Client: "jk", Version: "9.9.9", Commit: "0a1b2c3d", Shape: "release",
		State: RunIncomplete, IncompleteReason: "the daemon recording it is gone", Status: JobFailed, ExitCode: ExitTestsFailed,
		Errors: 1, Warnings: 2, Noop: "up to date", Warning: "config.toml does not parse",
		Error:   &ErrorObject{Code: -32005, Message: "needs 6 GiB, budget is 4 GiB", Data: raw(`{"needBytes":6442450944}`)},
		BegunAt: 1767225600000, StartedAt: 1767225600050, FinishedAt: 1767225605120, DurationMs: 5120,
		QueuedMs: 50, SuspendedMs: 1500, HeldMs: 500, EtaMs: ptr(int64(5000)),
		Request: &exBuildRequest, Args: raw(`{"extra":true}`),
		Phases: []PhaseRecord{{Phase: "lock", Status: "finished", Label: "3 dirty members", StartMs: 5, EndMs: 40}},
		Members: []MemberRecord{{Member: "app", Name: "app", Packs: []string{"java"}, Status: "failed", StartMs: 40, DurationMs: 4100,
			Steps: []StepRecord{{Step: "compile", Kind: "java:compile", Stage: "compile", Label: "42 files", Status: "succeeded", CacheHit: true,
				StartMs: 40, EndMs: 852, DurationMs: 812, WaitMs: 3, HoldMs: 2, PredictedMs: 790, Rung: "history", Waiting: "memory lease",
				Suspended: true, Tests: true, Phases: exPhases}}}},
		Diagnostics:        []DiagRecord{{Member: "app", Step: "test", Diagnostic: exDiag}},
		DiagnosticsDropped: 4, Tests: &exRunTotals, Notes: []string{"the lock follows the running jk"},
		Events: 120, LastSeq: 120, OutputLines: 30, OutputDropped: 5,
		Owner: &RunOwner{Instance: "jkd-0001", PID: 4242},
	}
	exQuarantined = QuarantinedTest{Container: "com.acme.OrdersTest", Member: "orders", Reason: "passed on a re-run 2 of its last 20 runs",
		Since: "2026-11-22", Issue: "PROJ-88", IssueURL: "https://issues.example/PROJ-88", History: "PFRPR", RerunPasses: 2, Runs: 5}
	exFlaky = FlakyTest{Member: "app", Test: exTestID, History: "PFPRP", Runs: 5, Reruns: 1, Flips: 2, LastBuild: 27}
)
