// Package sched runs action graphs. An action is a node with an id, an open namespaced kind
// ("java:compile", "go:test"), a stage, dependencies, declared resource needs and a weight;
// nothing here knows what an action does.
//
// The pieces:
//
//   - Graph validates nodes (missing and duplicate ids, cycles, each with a readable error) and
//     answers topological layers and critical-path heights.
//   - Scheduler owns one resource budget (run slots, memory bytes, named locks) and runs any number
//     of graphs at once against it, sharing it fairly: the job with the fewest slots in use is
//     served first, and inside a job the node on the longest remaining weighted chain. A node that
//     keeps being passed over for smaller ones eventually reserves what it needs.
//   - Run executes one graph: first-ready admission (a node starts the moment its dependencies are
//     done, never waiting for its level), a cache hook that can satisfy a node without running it,
//     fail-fast or keep-going, cancellation through the context with a bounded drain, and one
//     serialized stream of events (queued, held, started, cache-hit, finished, failed, cancelled,
//     skipped) with timings. A ready node that waits says why: slots, memory or a lock.
//   - Progress turns the events into a fraction that never goes backwards, the current stage, and,
//     given a price model, a remaining-time estimate.
//   - Gate implements the daemon's drain: stop refuses new jobs and waits for those in flight; force
//     cancels them. Watch is a job's watchdog: a wall deadline, and a note when it falls silent.
package sched
