package e2e

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
)

// attachAndResume is the least a debugger does on a JDWP port: the handshake, then the VM's start
// event (sent with every thread suspended for the debugger), then VirtualMachine.Resume and its
// reply, and only then the detach. A client that detaches right after the handshake races the
// agent: when the detach's reset runs before the start event suspends the threads, they stay
// suspended with no debugger, and the JVM never runs (seen as a 10-minute hang in
// TestJavaDebugTestJVM: the main thread self-suspended in the agent's initialize). handshake is
// false when the port answered no handshake (not listening yet: dial again).
func attachAndResume(addr string, limit time.Duration) (handshake bool, err error) {
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return false, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(limit))
	if _, err := c.Write([]byte("JDWP-Handshake")); err != nil {
		return false, err
	}
	buf := make([]byte, 14)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "JDWP-Handshake" {
		return false, fmt.Errorf("no handshake (%q, %v)", buf, err)
	}
	// The first packet is the composite event (command set 64, command 100) holding VM_START.
	flags, body, _, err := readJdwpPacket(c)
	if err != nil {
		return true, fmt.Errorf("the VM's start event: %w", err)
	}
	if flags&0x80 != 0 || len(body) < 2 || body[0] != 64 || body[1] != 100 {
		return true, fmt.Errorf("the first packet is no event: flags %#x %x", flags, body[:min(len(body), 2)])
	}
	const resumeID = 1
	p := make([]byte, 11)
	binary.BigEndian.PutUint32(p[0:4], 11)
	binary.BigEndian.PutUint32(p[4:8], resumeID)
	p[9], p[10] = 1, 9 // VirtualMachine.Resume
	if _, err := c.Write(p); err != nil {
		return true, err
	}
	for {
		flags, body, id, err := readJdwpPacket(c)
		if err != nil {
			return true, fmt.Errorf("the resume's reply: %w", err)
		}
		if flags&0x80 != 0 && id == resumeID {
			if code := binary.BigEndian.Uint16(body[0:2]); code != 0 {
				return true, fmt.Errorf("resume: JDWP error %d", code)
			}
			return true, nil
		}
	}
}

// readJdwpPacket reads one packet: its flags, the bytes after the flags (command set and command,
// or a reply's error code, then the data) and its id.
func readJdwpPacket(c net.Conn) (byte, []byte, uint32, error) {
	h := make([]byte, 9)
	if _, err := io.ReadFull(c, h); err != nil {
		return 0, nil, 0, err
	}
	n := binary.BigEndian.Uint32(h[0:4])
	if n < 11 || n > 1<<20 {
		return 0, nil, 0, fmt.Errorf("packet length %d", n)
	}
	rest := make([]byte, n-9)
	if _, err := io.ReadFull(c, rest); err != nil {
		return 0, nil, 0, err
	}
	return h[8], rest, binary.BigEndian.Uint32(h[4:8]), nil
}

// dumpHomeProcesses logs what every process of the home is doing, for a run that hung: each
// thread's state and kernel wait (Linux), a thread dump of each JVM that answers jcmd (one
// suspended at start answers nothing, itself a finding), and the end of jkd's log.
func dumpHomeProcesses(t *testing.T, e *env) {
	t.Helper()
	for _, p := range processesOfHome(t, e.home) {
		var sb strings.Builder
		fmt.Fprintf(&sb, "pid %d: %s\n", p.pid, p.cmd)
		tasks, _ := os.ReadDir(filepath.Join("/proc", fmt.Sprint(p.pid), "task"))
		for _, task := range tasks {
			dir := filepath.Join("/proc", fmt.Sprint(p.pid), "task", task.Name())
			comm, _ := os.ReadFile(filepath.Join(dir, "comm"))
			wchan, _ := os.ReadFile(filepath.Join(dir, "wchan"))
			stat, _ := os.ReadFile(filepath.Join(dir, "stat"))
			state := ""
			if i := strings.LastIndexByte(string(stat), ')'); i > 0 && i+2 < len(stat) {
				state = string(stat[i+2 : i+3])
			}
			fmt.Fprintf(&sb, "  %s %-20s %s %s\n", task.Name(), strings.TrimSpace(string(comm)), state, wchan)
		}
		if strings.Contains(p.cmd, "java") {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			out, err := exec.CommandContext(ctx, "jcmd", fmt.Sprint(p.pid), "Thread.print").CombinedOutput()
			cancel()
			fmt.Fprintf(&sb, "  jcmd Thread.print (%v):\n%s\n", err, tail(string(out), 80))
		}
		t.Log(sb.String())
	}
	if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
		t.Logf("jkd log, last lines:\n%s", tail(string(b), 60))
	}
}
