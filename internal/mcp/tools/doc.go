// Package tools is jkd's one MCP tool list: language-neutral names, the
// language packs' capabilities behind them (plan decision D8). [New] builds
// the set over the daemon's [Backends]; it is the [mcp.Catalog] an
// [mcp.Server] serves.
//
// # The list
//
// The default tools/list ([Default]) is the fix-and-rerun loop and the graph's
// one-call edits: build, usages, rename, signature, skill, call. Every other tool is on the
// extended list (tools/list with extended: true), callable by name, and
// reachable from any host through skill: skill(tool=X) answers X's card and
// skill(tool=X, args={…}) calls a read-only X (call(tool=X, args={…}) one that writes) on the same session (a host lets the model
// call only the tools it listed, and no host can send extended): status, cancel, bind, project, history, flaky, details, run, why,
// outdated, workspace, config, toolchain, query, read, find, delete, move,
// pull_up, extract_interface, diagnostics.
//
// The cards and answer formats are the Java server's wherever they did not
// name a language, because agents and the agent bench are tuned to them:
// build's verdict (OK / FAIL lines from the journal, RUNNING and TIMEOUT
// with build(jid=N) to resume), the 240 s default wait (55 s for a client
// that gives up at 60 s), progress notes on change and every 5 s, the
// decision queue's NEEDS-YOU / DECLINED / EXPIRED / ASK-AGAIN answers, the
// graph answers of [jumpkick.build/jk/internal/graph/query]. What named a
// language was rewritten: deps, why and outdated take a package id that names
// its ecosystem ([ParsePackageID]); the jdk and node tools are one toolchain
// tool over the kinds the packs declare; the graph tools address symbols by
// name or by the neutral symbol id and state completeness from the graph's
// tally and coverage, never more than the facts allow.
//
// The refactoring tools (rename, delete, move, pull_up, extract_interface, signature)
// validate their arguments and go to a [Refactor]; with none ([NoRefactor])
// they answer that the edit is not available yet, edit nothing, and list the
// uses to edit by hand from the graph.
//
// # Budgets
//
// Every card is paid for on every agent turn; tests hold the default list
// and the cards of the tools that start work to byte ceilings carried over
// from the Java server (raise one only with a measurement that the words save
// a turn). Every answer is cut to a budget with an honest count of what was
// left out and a way to page: graph answers to token_budget (default 2,000,
// clamped to 100..32,000), details to 80 events (at most 400) and 24,000
// bytes with a cursor, history to 10 runs (at most 200) with next,
// diagnostics to 200 problems; [mcp.Options.MaxTextBytes] is the backstop.
//
// # Not carried from the Java server
//
// explain, affected_tests, update, manifest, disk, new, publish, install,
// import, export, ide, graph, doctor and machine have no backend in jkd yet
// (forecast, affected-test ranking, update preview, manifest key edits, cache
// maintenance, scaffolding, publishing, installing, importing native builds,
// export, editor project files, the module graph, health rows, Windows
// hosts); each is a verb whose client-contract family is not modelled yet
// (protocol/README.md). build refuses those kinds by name. At a group root
// ([workspaces]) a job tool refuses, naming the members to call it with: a
// job runs one workspace and answers one verdict. The other-session overlap
// line, the jk://guards and jk://disk resources, the recover-disk prompt and
// the GET event stream's job events (notifications/jk/event) wait for a
// client-contract family.
//
// In jkd the backends are internal/front's: jobs and the journal over the
// daemon and the pipeline (the verdict is internal/journal's AgentVerdict,
// followed on a passing build by the places an edit left under an old name,
// internal/anchors), the graph tools over internal/graphsvc. Deps is nil (no
// pack serves dependency edits over the pack contract yet), Apps nil,
// Refactor NoRefactor; config and toolchain answer get/list and refuse what
// they cannot do yet.
package tools
