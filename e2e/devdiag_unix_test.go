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
// `ss -xapn` on Linux (the peer's inode comes from sock_diag; -a for the listener too, so a
// section with jkd's listener and nothing else says it holds no client connection), `lsof -U`
// elsewhere.
func socketPeers(pid int) string {
	if runtime.GOOS != "linux" {
		out, err := exec.Command("lsof", "-n", "-P", "-U", "-p", strconv.Itoa(pid)).CombinedOutput()
		if err != nil {
			return fmt.Sprintf("lsof -U -p %d: %v\n%s", pid, err, out)
		}
		return "jkd's Unix sockets (lsof -U):\n" + string(out)
	}
	out, err := exec.Command("ss", "-xapn").Output()
	if err != nil {
		return fmt.Sprintf("ss -xapn: %v (no socket table)\n", err)
	}
	// ss -xapn: Netid State Recv-Q Send-Q Local-Address Local-Inode Peer-Address Peer-Inode Process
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
	b.WriteString("jkd's Unix stream sockets and their peers (ss -xapn; a peer row with no users is held by no process):\n")
	n := 0
	for _, r := range rows {
		if strings.Contains(r.line, mine) || peers[r.local] {
			b.WriteString("  " + strings.Join(strings.Fields(r.line), " ") + "\n")
			n++
		}
	}
	if n == 0 {
		fmt.Fprintf(&b, "  none of %d Unix stream sockets on the host is jkd's (no listener either: ss could not see its processes?)\n", len(rows))
	}
	return b.String()
}

// openFiles lists what each of jkd's descriptors refers to (Linux /proc), each socket with its
// kind and state from jkd's /proc/<pid>/net tables: a connection whose descriptor was closed
// under its reader would be missing here while its goroutine still waits, and a client's
// connection jkd still holds shows as a connected Unix socket.
func openFiles(pid int) string {
	dir := fmt.Sprintf("/proc/%d/fd", pid)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	kinds := socketKinds(pid)
	var b strings.Builder
	b.WriteString("jkd's descriptors:")
	for _, e := range ents {
		target, _ := os.Readlink(dir + "/" + e.Name())
		b.WriteString(" " + e.Name() + "=" + target)
		if ino, ok := strings.CutPrefix(target, "socket:["); ok {
			if k, ok := kinds[strings.TrimSuffix(ino, "]")]; ok {
				b.WriteString("(" + k + ")")
			} else {
				b.WriteString("(in no unix/tcp table)")
			}
		}
	}
	return b.String() + "\n"
}

// socketKinds maps a socket inode to what it is, from /proc/<pid>/net/{unix,tcp,tcp6}: "unix
// listening <path>", "unix connected", "tcp LISTEN 127.0.0.1:port"...
func socketKinds(pid int) map[string]string {
	out := map[string]string{}
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/net/unix", pid)); err == nil {
		// Num RefCount Protocol Flags Type St Inode [Path]; Flags 00010000 is a listener, St 03 connected.
		for _, l := range strings.Split(string(b), "\n")[1:] {
			f := strings.Fields(l)
			if len(f) < 7 {
				continue
			}
			k := "unix"
			switch {
			case f[3] == "00010000":
				k += " listening"
			case f[5] == "03":
				k += " connected"
			default:
				k += " state " + f[5]
			}
			if len(f) > 7 {
				k += " " + f[7]
			}
			out[f[6]] = k
		}
	}
	states := map[string]string{"01": "ESTABLISHED", "06": "TIME_WAIT", "08": "CLOSE_WAIT", "0A": "LISTEN"}
	for _, t := range []string{"tcp", "tcp6"} {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/net/%s", pid, t))
		if err != nil {
			continue
		}
		// sl local_address rem_address st ... uid timeout inode
		for _, l := range strings.Split(string(b), "\n")[1:] {
			f := strings.Fields(l)
			if len(f) < 10 {
				continue
			}
			st := states[f[3]]
			if st == "" {
				st = "state " + f[3]
			}
			port := f[1]
			if i := strings.LastIndexByte(port, ':'); i >= 0 {
				if n, err := strconv.ParseUint(port[i+1:], 16, 16); err == nil {
					port = strconv.FormatUint(n, 10)
				}
			}
			out[f[9]] = t + " " + st + " port " + port
		}
	}
	return out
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
	keep := []string{"jk/internal/rpc.", "jk/internal/daemon.", "jk/internal/devloop.", "jk/internal/pipeline.(*Pipeline).dev", "jk/internal/transport.", "net.(*conn).Read", "net.(*UnixConn)"}
	n := 0
	var rest strings.Builder
	for _, g := range bytes.Split(body, []byte("\n\n")) {
		g = bytes.TrimSpace(g)
		if len(g) == 0 {
			continue
		}
		n++
		kept := false
		for _, k := range keep {
			if bytes.Contains(g, []byte(k)) {
				b.Write(g)
				b.WriteString("\n\n")
				kept = true
				break
			}
		}
		if !kept {
			// The others in a line each: their header and innermost frame of jk's own code (or
			// the first frame), so a connection served by code outside the filter still shows.
			lines := strings.Split(string(g), "\n")
			frame := ""
			for i := 1; i < len(lines); i += 2 {
				if frame == "" || strings.Contains(lines[i], "jumpkick.build/jk/") {
					frame = strings.TrimSpace(lines[i])
					if strings.Contains(lines[i], "jumpkick.build/jk/") {
						break
					}
				}
			}
			fmt.Fprintf(&rest, "  %s %s\n", lines[0], frame)
		}
	}
	return fmt.Sprintf("jkd goroutines (%d in all; those in rpc, daemon, devloop, the dev pipeline, transport, or reading a socket, in full):\n%s"+
		"the others:\n%s", n, b.String(), rest.String())
}
