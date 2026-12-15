// Package gopack is the Go language pack at intercept depth: go.mod stays the truth, go build run
// by hand keeps working, and jk sits in the extension points the go command offers. It runs inside
// jkd but speaks the pack contract (protocol/README.md) like any out-of-process host:
// [Pack.Serve] has the shape of the daemon's in-process host registration and goes through the same
// JSON-RPC framing.
//
// # Methods served
//
//	pack/describe       depth intercept; recognises go.mod (truth), go.work (workspace) and go.sum (lock);
//	                    reads the [go] table (Config); toolchain kind "go"; resolution
//	                    lock-adapter; step kinds go:build, go:vet, go:link, go:test; exact graph
//	toolchain/discover  where Go installs live (~/sdk/go*, GOTOOLCHAIN downloads, system dirs,
//	                    GOROOT, go on PATH)
//	toolchain/inspect   home/VERSION and home/pkg/tool/<os>_<arch>: toolchain:go:<ver>-<os>-<arch>
//	toolchain/select    an installed toolchain that satisfies and is at least Floor (1.24), else a
//	                    go.dev/dl archive of a current release (URL, sha256 and size from the
//	                    official JSON index) for jkd's installer
//	member/read         go.mod: module path as name, the go and toolchain lines as the request
//	                    (a minimum, GOTOOLCHAIN=auto semantics; [go] version overrides), requires
//	                    as declared packages (go:<path>), local replaces and go.work uses as
//	                    member dependencies
//	workspace/members   a go.work's use directives inside its directory: with no jk.toml there,
//	                    the go.work is the workspace and its modules the members
//	deps/resolve        the requirements as resolved packages (go.sum stays the lock; no section)
//	plan/actions        a few exec actions per module, from go list -json -deps -test (plan.go
//	                    says why so few)
//	test/collect        go test -json reports into the neutral model (package testjson);
//	                    go-vet-json and go-build-json reports into diagnostics
//	graph/extract       exact tier, go/types over export data (package gograph), one fragment
//	                    per package, cut to the files asked for
//	pack/shutdown       answers, then the connection closes
//
// # Sub-packages
//
//	golist     go list -json: Runner (injectable), Package, List
//	testjson   test2json / BuildEvent / vet JSON into protocol test results and diagnostics
//	cacheprog  GOCACHEPROG over internal/cas, as a library (Server.Serve on any reader and writer)
//	gograph    the exact-tier extractor
//	testwatch  `jk gotest`: go test under a watch that stops a package's hung test binary
//
// `jk gocacheprog` (cacheprog.Main) is the program GOCACHEPROG names (Options.CacheProg, with
// ${pack} for the directory jk ships in), when the go command's cache goes through jk's CAS: opted in
// (Options.CacheThroughCAS, jkd's JK_GO_CACHEPROG=1); by default the go command keeps its own.
// `jk gotest` (testwatch.Main, ${pack} too) is what the test step runs go test under, with the
// member's test history (${testTimes}); its bound on a package is testwatch.Bound.
// Actions write the go command's JSON streams to a declared report output (Exec.stdout/stderr)
// and declare it in Action.reports, so jkd hands it to test/collect after the action ends, success
// or failure, and again on a cache hit.
//
// The test step's passed result is replayed by jk without starting go while its key holds, from
// the run after the one that passed, whether go ran the tests or answered them from its own cache:
// the key holds more than go's check reads, and the flags go never caches under (-count, in the
// step's flags or GOFLAGS) keep the step from being replayed. plan.go, "Replaying a passed test
// step", says exactly what is keyed and what neither checks.
package gopack
