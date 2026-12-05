package devloop

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"net"
	"strconv"
	"strings"
)

// The OS listener tables' parsers, here so that every host's tests read every format.

// afInet6 is Windows' AF_INET6 (afInet its AF_INET).
const (
	afInet  = 2
	afInet6 = 23
)

// procNetListeners parses one /proc/net/tcp* table: the LISTEN (0A) rows on port, by inode.
func procNetListeners(b []byte, port int) []listener {
	var out []listener
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Scan() // the header
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 10 || f[3] != "0A" {
			continue
		}
		hexAddr, hexPort, ok := strings.Cut(f[1], ":")
		if !ok {
			continue
		}
		if p, err := strconv.ParseUint(hexPort, 16, 16); err != nil || int(p) != port {
			continue
		}
		out = append(out, listener{id: f[9], addr: procNetAddr(hexAddr)})
	}
	return out
}

// procNetAddr is a /proc/net/tcp* address: 32-bit words in the host's order (little-endian on
// every Linux jk runs on).
func procNetAddr(h string) string {
	raw, err := hex.DecodeString(h)
	if err != nil || len(raw)%4 != 0 {
		return ""
	}
	ip := make(net.IP, len(raw))
	for i := 0; i < len(raw); i += 4 {
		ip[i], ip[i+1], ip[i+2], ip[i+3] = raw[i+3], raw[i+2], raw[i+1], raw[i]
	}
	return ip.String()
}

// lsofListeners parses lsof -F pcfn: a p (pid) line and a c (command) line per process, then f
// (fd) and n (address) per file.
func lsofListeners(b []byte) []listener {
	var out []listener
	var pid int
	var cmd, fd string
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		l := sc.Text()
		if l == "" {
			continue
		}
		switch v := l[1:]; l[0] {
		case 'p':
			pid, _ = strconv.Atoi(v)
		case 'c':
			cmd = v
		case 'f':
			fd = v
		case 'n':
			out = append(out, listener{id: strconv.Itoa(pid) + "/" + fd, addr: v, pid: pid, cmd: shortCmd(cmd)})
		}
	}
	return out
}

// tcpTableListeners parses a MIB_TCPTABLE_OWNER_PID (af AF_INET: rows of six DWORDs, state,
// local address, local port, remote address, remote port, pid) or MIB_TCP6TABLE_OWNER_PID (rows
// of 56 bytes: local address[16], scope, local port, remote address[16], scope, remote port,
// state, pid). A port is in network order in its DWORD's low two bytes.
func tcpTableListeners(b []byte, af uint32, port int) []listener {
	if len(b) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(b))
	row, portAt, pidAt := 24, 8, 20
	if af == afInet6 {
		row, portAt, pidAt = 56, 20, 52
	}
	var out []listener
	for i := range n {
		r := b[4+i*row:]
		if len(r) < row {
			break
		}
		p := binary.LittleEndian.Uint32(r[portAt:])
		if int(p&0xff)<<8|int(p>>8&0xff) != port {
			continue
		}
		var ip net.IP
		if af == afInet6 {
			ip = net.IP(append([]byte(nil), r[:16]...))
		} else {
			ip = net.IP(append([]byte(nil), r[4:8]...))
		}
		pid := int(binary.LittleEndian.Uint32(r[pidAt:]))
		out = append(out, listener{id: strconv.Itoa(pid) + "/" + ip.String(), addr: ip.String(), pid: pid})
	}
	return out
}
