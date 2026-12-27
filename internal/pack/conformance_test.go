package pack

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// Replays of protocol/conformance transcripts with this package playing jkd: a scripted peer
// sends the other party's lines and checks that every line jkd writes matches the recorded one
// (ignoring the line's vary pointers).

type tline struct {
	From string          `json:"from"`
	Msg  json.RawMessage `json:"msg"`
	Vary []string        `json:"vary"`
}

func transcript(t *testing.T, name string) []tline {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "protocol", "conformance", name+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []tline
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	first := true
	for sc.Scan() {
		if first {
			first = false
			continue
		}
		var l tline
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		out = append(out, l)
	}
	return out
}

// script plays party me of lines; read hears the index of every jkd line once it was checked.
func script(t *testing.T, lines []tline, me string, read chan<- int) Serve {
	return func(_ context.Context, rwc io.ReadWriteCloser) error {
		lr := rpc.NewLineReader(rwc, 0)
		for i, l := range lines {
			if l.From == me {
				var buf bytes.Buffer
				if err := json.Compact(&buf, l.Msg); err != nil {
					t.Error(err)
					return err
				}
				buf.WriteByte('\n')
				if _, err := rwc.Write(buf.Bytes()); err != nil {
					t.Errorf("line %d: write: %v", i+2, err)
					return err
				}
				continue
			}
			got, err := lr.ReadLine()
			if err != nil {
				t.Errorf("line %d: jkd wrote nothing more (%v); want %s", i+2, err, l.Msg)
				return err
			}
			if diff := sameMessage(l.Msg, got, l.Vary); diff != "" {
				t.Errorf("line %d: %s\n want %s\n  got %s", i+2, diff, l.Msg, got)
			}
			if read != nil {
				read <- i
			}
		}
		_, _ = io.Copy(io.Discard, rwc)
		return nil
	}
}

func sameMessage(want, got []byte, vary []string) string {
	var w, g any
	if err := json.Unmarshal(want, &w); err != nil {
		return err.Error()
	}
	if err := json.Unmarshal(got, &g); err != nil {
		return "not JSON: " + err.Error()
	}
	for _, p := range vary {
		w, g = dropPointer(w, p), dropPointer(g, p)
	}
	if !reflect.DeepEqual(w, g) {
		return "differs"
	}
	return ""
}

// dropPointer removes the value at a JSON Pointer (object members and array indexes).
func dropPointer(v any, ptr string) any {
	parts := strings.Split(strings.TrimPrefix(ptr, "/"), "/")
	var walk func(v any, parts []string) any
	walk = func(v any, parts []string) any {
		if len(parts) == 0 {
			return nil
		}
		key := strings.ReplaceAll(strings.ReplaceAll(parts[0], "~1", "/"), "~0", "~")
		switch x := v.(type) {
		case map[string]any:
			if len(parts) == 1 {
				delete(x, key)
			} else if c, ok := x[key]; ok {
				x[key] = walk(c, parts[1:])
			}
		case []any:
			if i, err := strconv.Atoi(key); err == nil && i < len(x) {
				if len(parts) == 1 {
					x[i] = nil
				} else {
					x[i] = walk(x[i], parts[1:])
				}
			}
		}
		return v
	}
	return walk(v, parts)
}

func TestReplayPackDescribePlan(t *testing.T) {
	lines := transcript(t, "pack-describe-plan")
	m := New(Config{
		JkdVersion: "9.9.9", WorkspaceRoot: "/contract/ws", MemoryBudget: 1 << 30,
		Platform: protocol.Platform{OS: "linux", Arch: "amd64"},
	})
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	if err := m.RegisterInProcess(InProcess{Pack: "java", Host: script(t, lines, "pack", nil)}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
	defer cancel()
	h, _ := m.Host("java")
	desc, err := h.Describe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	read, err := h.ReadMember(ctx, protocol.MemberReadParams{
		Member: "lib", Dir: "/contract/ws/lib",
		Tables: json.RawMessage(`{"java":{"release":25},"dependencies.maven":{"org.slf4j:slf4j-api":"^2"}}`),
	})
	if err != nil || read.Toolchains[0].Level != "25" {
		t.Fatalf("member/read: %+v %v", read, err)
	}
	var sel protocol.SelectResult
	err = h.Call(ctx, "toolchain/select", protocol.SelectParams{
		Kind: "jdk", Request: "25", Platform: protocol.Platform{OS: "linux", Arch: "amd64"},
		Installed: []protocol.Install{{Home: "/jdks/temurin-25.0.4", Toolchain: "toolchain:jdk:temurin-25.0.4", Version: "25.0.4", Vendor: "temurin"}},
	}, &sel)
	if err != nil || sel.Home != "/jdks/temurin-25.0.4" {
		t.Fatalf("toolchain/select: %+v %v", sel, err)
	}
	var events []protocol.PackEventParams
	res, err := h.Resolve(ctx, protocol.ResolveParams{Mode: "lock", Members: []string{"lib"}},
		func(e protocol.PackEventParams) { events = append(events, e) })
	if err != nil || len(res.Packages) != 1 || len(events) != 2 || events[0].Token != "r3" {
		t.Fatalf("deps/resolve: %+v events %+v %v", res, events, err)
	}
	plan, err := h.PlanActions(ctx, protocol.PlanParams{
		Verb: "build", Members: []protocol.PlanInput{{Member: "lib", Dir: "/contract/ws/lib"}},
		Request:    &protocol.BuildRequest{Workers: 2, Packs: protocol.PackSections{"java": json.RawMessage(`{}`)}},
		Toolchains: []protocol.BoundToolchain{{Member: "lib", Toolchain: "toolchain:jdk:temurin-25.0.4", Home: "/jdks/temurin-25.0.4"}},
		Platform:   protocol.Platform{OS: "linux", Arch: "amd64"},
	}, nil)
	if err != nil || len(plan.Actions) != 3 {
		t.Fatalf("plan/actions: %+v %v", plan, err)
	}
	if probs := ValidateActions(desc, []string{"lib"}, res.Packages, plan.Actions); len(probs) > 0 {
		t.Fatalf("the recorded plan does not validate: %v", probs)
	}
	h.Stop(ctx)
	if st := h.Status(); st.Running {
		t.Fatalf("host still running after pack/shutdown: %+v", st)
	}
}

// What a worker answers for work that failed is told in its own words: no wire code, call or worker
// name stands before a file it could not write.
func TestAFailedExecutionIsToldInTheWorkersWords(t *testing.T) {
	const said = `C:\ws\target\app.jar: The process cannot access the file because it is being used by another process`
	msg, _ := json.Marshal(said)
	lines := append(transcript(t, "worker-execute")[:2:2],
		tline{From: "jkd", Msg: json.RawMessage(`{"jsonrpc":"2.0","id":2,"method":"worker/execute","params":{"exec":"e2","action":"app:java:jar","kind":"","member":"","inputs":null,"outputs":null}}`),
			Vary: []string{"/params"}},
		tline{From: "worker", Msg: json.RawMessage(`{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":` + string(msg) + `}}`)})
	ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
	defer cancel()
	w, err := dialWorker(ctx, peerSpec{label: "worker java/tools", serve: script(t, lines, "worker", nil)},
		protocol.WorkerHelloParams{JkdVersion: "9.9.9", Pool: "javac", MemoryBudgetBytes: 805306368, Concurrency: 4, Offline: true}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.execute(ctx, protocol.ExecuteParams{Action: "app:java:jar"}, nil, nil, nil, callJob{}); err == nil || err.Error() != said {
		t.Errorf("error %v, want %s", err, said)
	}
}

func TestReplayWorkerExecute(t *testing.T) {
	lines := transcript(t, "worker-execute")
	read := make(chan int, len(lines))
	ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
	defer cancel()
	w, err := dialWorker(ctx, peerSpec{label: "worker java/javac", serve: script(t, lines, "worker", read)},
		protocol.WorkerHelloParams{JkdVersion: "9.9.9", Pool: "javac", MemoryBudgetBytes: 805306368, Concurrency: 4, Offline: true},
		t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	if w.hello.Concurrency != 4 || w.hello.Runtime != "temurin-25.0.4" {
		t.Fatalf("hello %+v", w.hello)
	}
	<-read // hello
	ctx3, cancel3 := context.WithCancel(ctx)
	defer cancel3()
	type result struct {
		r   protocol.ExecuteResult
		err error
	}
	var e2Events []protocol.WorkerEvent
	r2, r3 := make(chan result, 1), make(chan result, 1)
	go func() {
		r, err := w.execute(ctx, protocol.ExecuteParams{
			Action: "lib:java:compile", Kind: "java:compile", Member: "lib", Spec: json.RawMessage(`{"release":25}`),
			Inputs: []protocol.MaterialInput{
				{Role: "source", Path: "/contract/ws/lib/src/main/java/lib/Util.java", Digest: "sha256:00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"},
				{Role: "classpath", Path: "/store/cas/5a/9c0b2a.jar"},
			},
			Outputs: []protocol.MaterialOutput{
				{Name: "classes", Path: "/contract/ws/target/lib/classes", Kind: "dir"},
				{Name: "abi", Path: "/contract/ws/target/lib/abi.digest", Kind: "file"},
			},
			Cwd: "/contract/ws/lib", Offline: true,
		}, func(e protocol.WorkerEvent) {
			e2Events = append(e2Events, e)
			if e.Type == protocol.WevDiagnostic {
				cancel3() // the job was cancelled
			}
		}, nil, nil, callJob{})
		r2 <- result{r, err}
	}()
	<-read // e2
	go func() {
		r, err := w.execute(ctx3, protocol.ExecuteParams{
			Action: "app:java:compile", Kind: "java:compile", Member: "app", Spec: json.RawMessage(`{"release":25}`),
			Inputs:  []protocol.MaterialInput{{Role: "source", Path: "/contract/ws/app/src/main/java/app/Main.java"}},
			Outputs: []protocol.MaterialOutput{{Name: "classes", Path: "/contract/ws/target/app/classes", Kind: "dir"}},
			Offline: true,
		}, nil, nil, nil, callJob{})
		r3 <- result{r, err}
	}()
	if got := <-r3; !errors.Is(got.err, context.Canceled) {
		t.Fatalf("e3: %+v", got)
	}
	got := <-r2
	if got.err != nil || got.r.Status != "succeeded" || len(got.r.Outputs) != 2 || len(e2Events) != 3 {
		t.Fatalf("e2: %+v events %+v", got, e2Events)
	}
	if rep := w.report.Load(); rep == nil || rep.RSSBytes != 524288000 {
		t.Fatalf("worker/report not kept: %+v", rep)
	}
	if rep, err := w.trim(ctx, protocol.TrimParams{}); err != nil || rep.Inflight != 0 {
		t.Fatalf("trim: %+v %v", rep, err)
	}
	w.Close()
	if w.Alive() {
		t.Fatal("worker alive after shutdown")
	}
}
