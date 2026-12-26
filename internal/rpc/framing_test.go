package rpc

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
)

func TestLineReader(t *testing.T) {
	long := strings.Repeat("x", 100)
	tests := []struct {
		name    string
		in      string
		max     int
		want    []string
		wantErr error
	}{
		{"single", "{}\n", 0, []string{"{}"}, io.EOF},
		{"crlf", "a\r\nb\r\n", 0, []string{"a", "b"}, io.EOF},
		{"blank lines skipped", "\n\r\n  \na\n\n", 0, []string{"a"}, io.EOF},
		{"final line without newline", "a\nb", 0, []string{"a", "b"}, io.EOF},
		{"empty", "", 0, nil, io.EOF},
		{"exactly max", long + "\n", 100, []string{long}, io.EOF},
		{"exactly max crlf", long + "\r\n", 100, []string{long}, io.EOF},
		{"exactly max at eof", long, 100, []string{long}, io.EOF},
		{"one over max", long + "x\n", 100, nil, ErrLineTooLong},
		{"one over max at eof", long + "x", 100, nil, ErrLineTooLong},
		{"over max after good line", "ok\n" + long + "x\n", 100, []string{"ok"}, ErrLineTooLong},
		{"many buffer fills", strings.Repeat("y", 200000) + "\n", 300000, []string{strings.Repeat("y", 200000)}, io.EOF},
		{"many buffer fills over", strings.Repeat("y", 200001) + "\n", 200000, nil, ErrLineTooLong},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lr := NewLineReader(strings.NewReader(tt.in), tt.max)
			var got []string
			var err error
			for {
				var line []byte
				line, err = lr.ReadLine()
				if err != nil {
					break
				}
				got = append(got, string(line))
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %d lines, want %d", len(got), len(tt.want))
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("line %d = %.20q, want %.20q", i, got[i], tt.want[i])
				}
			}
		})
	}
}

// A reader that hands out one byte at a time exercises every fragment boundary.
type oneByteReader struct{ r io.Reader }

func (o oneByteReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return o.r.Read(p[:1])
}

func TestLineReaderOneByteAtATime(t *testing.T) {
	lr := NewLineReader(oneByteReader{strings.NewReader("{\"a\":1}\r\n{\"b\":2}\n")}, 0)
	for _, want := range []string{`{"a":1}`, `{"b":2}`} {
		got, err := lr.ReadLine()
		if err != nil || string(got) != want {
			t.Fatalf("ReadLine = %q, %v; want %q", got, err, want)
		}
	}
	if _, err := lr.ReadLine(); err != io.EOF {
		t.Fatalf("want EOF, got %v", err)
	}
}

func TestLineWriterValuesAreOneLineEach(t *testing.T) {
	var buf bytes.Buffer
	lw := NewLineWriter(&buf)
	v := map[string]any{"s": "a\nb<c>&", "raw": rawPretty()}
	if err := lw.WriteValue(v); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("not one line: %q", out)
	}
	if !strings.Contains(out, "<c>&") {
		t.Errorf("HTML escaping should be off: %q", out)
	}
	if err := lw.WriteLine([]byte("{\n}")); err == nil {
		t.Error("WriteLine accepted a newline")
	}
}

func rawPretty() any {
	return jsonRaw("{\n  \"pretty\": true\n}")
}

type jsonRaw string

func (j jsonRaw) MarshalJSON() ([]byte, error) { return []byte(j), nil }

// syncBuffer records every Write call, to check that concurrent writers never split a line.
type syncBuffer struct {
	mu     sync.Mutex
	writes []string
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes = append(s.writes, string(p))
	return len(p), nil
}

func TestLineWriterConcurrent(t *testing.T) {
	sb := &syncBuffer{}
	lw := NewLineWriter(sb)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = lw.WriteValue(map[string]int{"i": i, "j": j})
			}
		}(i)
	}
	wg.Wait()
	if len(sb.writes) != 1000 {
		t.Fatalf("writes = %d", len(sb.writes))
	}
	for _, w := range sb.writes {
		if strings.Count(w, "\n") != 1 || !strings.HasSuffix(w, "\n") {
			t.Fatalf("write is not exactly one line: %q", w)
		}
	}
}

// One huge line does not keep its buffer for the life of the connection: neither the reader,
// waiting for the next line, nor the writer (JK-D12HY).
func TestAHugeLinesBufferIsLetGo(t *testing.T) {
	const huge = 8 << 20
	r, w := io.Pipe()
	waiting := make(chan struct{})
	lr := NewLineReader(io.MultiReader(strings.NewReader(strings.Repeat("x", huge)+"\n"), readerFunc(func(p []byte) (int, error) {
		close(waiting)
		return r.Read(p)
	})), 0)
	if line, err := lr.ReadLine(); err != nil || len(line) != huge {
		t.Fatalf("%d bytes, %v", len(line), err)
	}
	t.Logf("held after a %d byte line: %d bytes", huge, cap(lr.buf))
	next := make(chan error, 1)
	go func() { _, err := lr.ReadLine(); next <- err }()
	<-waiting // the reader is blocked on the stream: it touches lr.buf no more until a line comes
	if n := cap(lr.buf); n > keepBuffer {
		t.Errorf("a reader waiting for its next line holds %d bytes", n)
	}
	w.Close()
	<-next

	lw := NewLineWriter(io.Discard)
	if err := lw.WriteLine([]byte(strings.Repeat("x", huge))); err != nil {
		t.Fatal(err)
	}
	if n := lw.buf.Cap(); n > keepBuffer {
		t.Errorf("a writer holds %d bytes after a raw line", n)
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }
