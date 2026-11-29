package protocol

// The D7 measurement: what the JSON-RPC notification envelope costs per event on the hot build
// stream, against a bare {"type":…} line. Results and the decision are in
// SPIKE-jsonrpc-envelope.md. Run:
//
//	go test -run '^$' -bench Envelope -benchmem -count 5 ./protocol/

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/rpc"
)

// The hottest events of a build, in the new shape.
func hotEvents() map[string]JobEvent {
	return map[string]JobEvent{
		"step-progress": Stamp(&StepProgress{StepRef: StepRef{Member: "server/core", Step: "compile"}, Done: 17, Total: 40}, 7, 1234),
		"step-started":  Stamp(&StepStarted{StepRef: StepRef{Member: "server/core", Step: "test"}, Kind: "java:test", Ticks: 120}, 7, 1235),
		"step-finished": Stamp(&StepFinished{StepRef: StepRef{Member: "server/core", Step: "compile"}, Status: "succeeded", DurationMs: 812, WaitMs: 3, PredictedMs: 790, Rung: "history"}, 7, 1236),
		"output":        Stamp(&Output{Member: "server/core", Step: "test", Stream: "stdout", Line: "[INFO] Tests run: 12, Failures: 0, Errors: 0, Skipped: 1, Time elapsed: 0.412 s"}, 7, 1237),
		"progress":      Stamp(&Progress{Done: 1234, Total: 5000, Phase: "build", MembersDone: 3, MembersTotal: 12, RemainingMs: ptr(int64(41200))}, 7, 1238),
	}
}

// javaFrozen is today's Java wire line for the same events (ProgressFields, TaskStartEvent,
// TaskFinishEvent, OutputEvent, WorkspaceProgressEvent), for byte comparison only.
var javaFrozen = map[string]string{
	"step-progress": `{"schema":1,"type":"progress","dir":"/home/u/src/app/server/core","task":"compile","delta":1,"numerator":1234,"denominator":5000,"progress":24.7,"tasksTotal":120,"tasksComplete":31,"cancelled":false}`,
	"step-started":  `{"schema":1,"type":"task-start","dir":"/home/u/src/app/server/core","task":"test","stage":"test","ticks":120}`,
	"step-finished": `{"type":"task-finish","dir":"/home/u/src/app/server/core","task":"compile","stage":"compile","status":"ok","millis":812,"waitMillis":3,"predictedMs":790,"rung":"history"}`,
	"output":        `{"schema":1,"type":"output","dir":"/home/u/src/app/server/core","task":"test","line":"[INFO] Tests run: 12, Failures: 0, Errors: 0, Skipped: 1, Time elapsed: 0.412 s"}`,
	"progress":      `{"schema":1,"type":"workspace-progress","dir":"/home/u/src/app","numerator":1234,"denominator":5000,"progress":24.7,"phase":"build","modulesComplete":3,"modulesTotal":12,"remainingMs":41200,"R0":52000}`,
}

type notification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type inNotification struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func encodeBare(e JobEvent) ([]byte, error) { return json.Marshal(e) }

func encodeRPC(e JobEvent) ([]byte, error) {
	return json.Marshal(notification{JSONRPC: rpc.Version, Method: MethodJobEvent, Params: e})
}

func decodeBare(b []byte) (JobEvent, error) { return DecodeJobEvent(b) }

func decodeRPC(b []byte) (JobEvent, error) {
	var n inNotification
	if err := json.Unmarshal(b, &n); err != nil {
		return nil, err
	}
	return DecodeJobEvent(n.Params)
}

func BenchmarkEnvelopeEncode(b *testing.B) {
	for name, e := range hotEvents() {
		for _, v := range []struct {
			env string
			fn  func(JobEvent) ([]byte, error)
		}{{"bare", encodeBare}, {"jsonrpc", encodeRPC}} {
			b.Run(name+"/"+v.env, func(b *testing.B) {
				line, _ := v.fn(e)
				b.ReportMetric(float64(len(line)+1), "wire-B")
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if _, err := v.fn(e); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func BenchmarkEnvelopeDecode(b *testing.B) {
	for name, e := range hotEvents() {
		bare, _ := encodeBare(e)
		wrapped, _ := encodeRPC(e)
		for _, v := range []struct {
			env  string
			line []byte
			fn   func([]byte) (JobEvent, error)
		}{{"bare", bare, decodeBare}, {"jsonrpc", wrapped, decodeRPC}} {
			b.Run(name+"/"+v.env, func(b *testing.B) {
				b.ReportMetric(float64(len(v.line)+1), "wire-B")
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if _, err := v.fn(v.line); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// BenchmarkEnvelopeStream measures one event end to end over an in-memory pipe: encode, frame,
// write, read, unframe, decode and dispatch. "bare" is a LineWriter/LineReader pair with a type
// switch; "jsonrpc" is two rpc.Conns with the event delivered to a notification handler.
func BenchmarkEnvelopeStream(b *testing.B) {
	e := hotEvents()["step-progress"]
	b.Run("bare", func(b *testing.B) {
		r, w := io.Pipe()
		lw := rpc.NewLineWriter(w)
		lr := rpc.NewLineReader(r, 0)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for i := 0; i < b.N; i++ {
				line, err := lr.ReadLine()
				if err != nil {
					b.Error(err)
					return
				}
				if _, err := DecodeJobEvent(line); err != nil {
					b.Error(err)
					return
				}
			}
		}()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := lw.WriteValue(e); err != nil {
				b.Fatal(err)
			}
		}
		<-done
		w.Close()
	})
	b.Run("jsonrpc", func(b *testing.B) {
		var wg sync.WaitGroup
		wg.Add(b.N)
		mux := rpc.NewMux()
		mux.RegisterFunc(MethodJobEvent, func(ctx context.Context, req *rpc.Request) (any, error) {
			if _, err := DecodeJobEvent(req.Params); err != nil {
				b.Error(err)
			}
			wg.Done()
			return nil, nil
		})
		ar, bw := io.Pipe()
		br, aw := io.Pipe()
		sender := rpc.NewConn(ar, aw, rpc.Options{})
		receiver := rpc.NewConn(br, bw, rpc.Options{Handler: mux})
		ctx := context.Background()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := sender.Notify(ctx, MethodJobEvent, e); err != nil {
				b.Fatal(err)
			}
		}
		wg.Wait()
		b.StopTimer()
		sender.Close()
		receiver.Close()
	})
}

func TestEnvelopeBenchPayloadsAreValid(t *testing.T) {
	v := newValidator(t)
	for name, e := range hotEvents() {
		line, _ := encodeRPC(e)
		if err := v.ValidateJSON("envelope.schema.json#/$defs/Notification", line); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		bare, _ := encodeBare(e)
		if err := v.ValidateJSON(def(sEvents, "JobEvent"), bare); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if javaFrozen[name] == "" {
			t.Errorf("%s: no Java reference line", name)
		}
	}
}
