package proc

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// channelHelper is the child of the channel's tests: args are the channel's two names and what to do.
func channelHelper(args []string) int {
	in, out, what := args[0], args[1], args[2]
	if what == "ignore" {
		return 0
	}
	// By name, as a runtime does that cannot adopt a descriptor.
	r, err := os.OpenFile(in, os.O_RDONLY, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	w, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Print("printed, no end of line")
	lines := bufio.NewReader(r)
	for {
		line, err := lines.ReadString('\n')
		if errors.Is(err, io.EOF) {
			fmt.Fprint(w, "end")
			return 0
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Fprint(w, "got "+line)
	}
}

func startOnChannel(t *testing.T, what string, stdout func(string)) (*Channel, *Process) {
	t.Helper()
	c, err := NewChannel()
	if err != nil {
		t.Fatal(err)
	}
	in, out := c.Names()
	argv, env := helper("channel", in, out, what)
	p, err := Start(context.Background(), Spec{Argv: argv, Env: env, Channel: c, Stdout: stdout, Stderr: func(l string) { t.Log(l) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Kill(); c.Close() })
	return c, p
}

// within fails the test when f takes too long: what each of these would do is wait for ever.
func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal(what + " never ended")
	}
}

// Both ways at once, whole, with the child's standard output apart; and the read ends as it exits.
func TestChannelCarriesBothWays(t *testing.T) {
	var printed []string
	c, p := startOnChannel(t, "echo", func(l string) { printed = append(printed, l) })
	long := strings.Repeat("x", 300<<10)
	within(t, "the exchange", func() {
		r := bufio.NewReader(c)
		for _, s := range []string{"one", long, "three"} {
			go fmt.Fprintln(c, s)
			got, err := r.ReadString('\n')
			if err != nil || got != "got "+s+"\n" {
				t.Errorf("read %d bytes, %v; want %d", len(got), err, len(s)+5)
			}
		}
	})
	p.Kill()
	within(t, "the read of a child that is gone", func() {
		if _, err := io.ReadAll(c); err != nil {
			t.Errorf("after its end: %v, want io.EOF", err)
		}
	})
	if _, err := p.Wait(); err == nil && len(printed) != 1 {
		t.Errorf("standard output %q", printed)
	}
}

// A child that never opens its ends holds nobody up: a read ends with it, a write fails.
func TestChannelOfAChildThatIgnoresIt(t *testing.T) {
	c, p := startOnChannel(t, "ignore", nil)
	within(t, "the read", func() {
		if n, err := c.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
			t.Errorf("read %d, %v; want io.EOF", n, err)
		}
	})
	_, _ = p.Wait()
	within(t, "the write", func() {
		if _, err := c.Write([]byte("x")); err == nil {
			t.Error("a write to nobody succeeded")
		}
	})
}

// Close ends a read that waits, whether or not the child ever opened its ends.
func TestChannelCloseEndsARead(t *testing.T) {
	never, err := NewChannel()
	if err != nil {
		t.Fatal(err)
	}
	open, _ := startOnChannel(t, "echo", nil)
	for name, c := range map[string]*Channel{"never opened": never, "open": open} {
		read := make(chan error, 1)
		go func() { _, err := c.Read(make([]byte, 1)); read <- err }()
		time.Sleep(50 * time.Millisecond)
		within(t, name+": the close", func() { c.Close() })
		within(t, name+": the read", func() {
			if err := <-read; err == nil {
				t.Errorf("%s: the read brought something", name)
			}
		})
	}
}
