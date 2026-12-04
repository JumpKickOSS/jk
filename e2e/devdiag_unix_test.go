//go:build unix

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/transport"
)

// devDiagEnv is what a dev session under TestDevStopsWithoutItsClient adds to jk's environment:
// jkd (spawned by that jk, so it inherits it through the minimal environment) serves its
// goroutines on a loopback port of its choosing, to a request carrying the home's HTTP token.
const devDiagEnv = "JKD_PPROF=127.0.0.1:0"

// jkdDiagnostics says, for a session that outlived its client, what decides why: whether jkd
// still holds a connection whose other end is open (and which process holds that end), and
// where each of jkd's goroutines that serve a connection, a job or a dev session is waiting.
// Every part says so when it could not be read.
func jkdDiagnostics(home string) string {
	var b strings.Builder
	p := transport.Paths(home)
	pid := transport.ReadPID(p)
	fmt.Fprintf(&b, "jkd pid %d (alive %v)\n", pid, pid > 0 && alive(pid))
	if pid > 0 {
		b.WriteString(socketPeers(pid))
		b.WriteString(openFiles(pid))
	}
	b.WriteString(jkdGoroutines(p))
	return b.String()
}

// socketPeers lists jkd's Unix sockets with their peers and the processes holding either end:
// `ss -xpn` on Linux (the peer's inode comes from sock_diag), `lsof -U` elsewhere.
func socketPeers(pid int) string {
	if runtime.GOOS != "linux" {
		out, err := exec.Command("lsof", "-n", "-P", "-U", "-p", strconv.Itoa(pid)).CombinedOutput()
		if err != nil {
			return fmt.Sprintf("lsof -U -p %d: %v\n%s", pid, err, out)
		}
		return "jkd's Unix sockets (lsof -U):\n" + string(out)
	}
	out, err := exec.Command("ss", "-xpn").Output()
	if err != nil {
		return fmt.Sprintf("ss -xpn: %v (no socket table)\n", err)
	}
	// ss -xpn: Netid State Recv-Q Send-Q Local-Address Local-Inode Peer-Address Peer-Inode Process
	type row struct {
		line        string
		local, peer string
	}
	var rows []row
	mine := fmt.Sprintf("pid=%d,", pid)
	peers := map[string]bool{}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) < 8 || f[0] != "u_str" {
			continue
		}
		r := row{line: l, local: f[5], peer: f[7]}
		rows = append(rows, r)
		if strings.Contains(l, mine) {
			peers[r.peer] = true
		}
	}
	var b strings.Builder
	b.WriteString("jkd's Unix stream sockets and their peers (ss -xpn; a peer row with no users is held by no process):\n")
	for _, r := range rows {
		if strings.Contains(r.line, mine) || peers[r.local] {
			b.WriteString("  " + strings.Join(strings.Fields(r.line), " ") + "\n")
		}
	}
	return b.String()
}

// openFiles lists what each of jkd's descriptors refers to (Linux /proc): a connection whose
// descriptor was closed under its reader would be missing here while its goroutine still waits.
func openFiles(pid int) string {
	dir := fmt.Sprintf("/proc/%d/fd", pid)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("jkd's descriptors:")
	for _, e := range ents {
		target, _ := os.Readlink(dir + "/" + e.Name())
		b.WriteString(" " + e.Name() + "=" + target)
	}
	return b.String() + "\n"
}

var pprofAddr = regexp.MustCompile(`"msg":"pprof","addr":"([^"]+)"`)

// jkdGoroutines is jkd's goroutine dump (JKD_PPROF), keeping the goroutines with a frame of
// jk's own code that serve connections, jobs and dev sessions.
func jkdGoroutines(p transport.DaemonPaths) string {
	log, _ := os.ReadFile(p.Log)
	m := pprofAddr.FindAllSubmatch(log, -1)
	if len(m) == 0 {
		return "jkd goroutines: no pprof address in jkd.log (" + devDiagEnv + " not set?)\n"
	}
	addr := string(m[len(m)-1][1])
	tok, err := os.ReadFile(p.HTTPToken)
	if err != nil {
		return fmt.Sprintf("jkd goroutines: %v\n", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+addr+"/debug/pprof/goroutine?debug=2", nil)
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(tok)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Sprintf("jkd goroutines: %v\n", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Sprintf("jkd goroutines: %s\n", resp.Status)
	}
	var b strings.Builder
	keep := []string{"jk/internal/rpc.", "jk/internal/daemon.", "jk/internal/devloop.", "jk/internal/pipeline.(*Pipeline).dev", "jk/internal/transport."}
	n := 0
	for _, g := range bytes.Split(body, []byte("\n\n")) {
		n++
		for _, k := range keep {
			if bytes.Contains(g, []byte(k)) {
				b.Write(bytes.TrimSpace(g))
				b.WriteString("\n\n")
				break
			}
		}
	}
	return fmt.Sprintf("jkd goroutines (%d in all; those in rpc, daemon, devloop, the dev pipeline, transport):\n%s", n, b.String())
}
