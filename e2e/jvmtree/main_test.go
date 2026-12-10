package main

import (
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

// perfFile builds a little-endian hsperfdata image holding the given longs and strings.
func perfFile(longs map[string]int64, strs map[string]string) []byte {
	var entries []byte
	add := func(name string, typ byte, vlen int, val []byte) {
		const hdr = 20
		nameOff := hdr
		dataOff := nameOff + len(name) + 1
		for dataOff%8 != 0 {
			dataOff++
		}
		e := make([]byte, dataOff+len(val))
		binary.LittleEndian.PutUint32(e[0:], uint32(len(e)))
		binary.LittleEndian.PutUint32(e[4:], uint32(nameOff))
		binary.LittleEndian.PutUint32(e[8:], uint32(vlen))
		e[12] = typ
		binary.LittleEndian.PutUint32(e[16:], uint32(dataOff))
		copy(e[nameOff:], name)
		copy(e[dataOff:], val)
		entries = append(entries, e...)
	}
	n := 0
	for k, v := range longs {
		b := make([]byte, 8)
		binary.LittleEndian.PutUint64(b, uint64(v))
		add(k, 'J', 0, b)
		n++
	}
	for k, v := range strs {
		b := append([]byte(v), 0)
		add(k, 'B', len(b), b)
		n++
	}
	h := make([]byte, 32)
	binary.BigEndian.PutUint32(h, 0xcafec0c0)
	h[4], h[5], h[6], h[7] = 1, 2, 0, 1
	binary.LittleEndian.PutUint32(h[24:], 32)
	binary.LittleEndian.PutUint32(h[28:], uint32(n))
	return append(h, entries...)
}

func TestParsePerf(t *testing.T) {
	b := perfFile(map[string]int64{
		"sun.gc.generation.0.capacity":     10 << 20,
		"sun.gc.generation.1.capacity":     30 << 20,
		"sun.gc.generation.0.maxCapacity":  64 << 20,
		"sun.gc.generation.1.maxCapacity":  448 << 20,
		"sun.gc.generation.0.space.0.used": 3 << 20,
		"sun.gc.generation.0.space.1.used": 1 << 20,
		"sun.gc.generation.1.space.0.used": 20 << 20,
		"sun.gc.metaspace.used":            50 << 20, // not heap
	}, map[string]string{"sun.gc.policy.name": "Copy:MSC", "java.rt.vmArgs": "-Xmx512m -XX:+UseSerialGC"})
	p, err := parsePerf(b)
	if err != nil {
		t.Fatal(err)
	}
	if p.heapCommitted() != 40<<20 || p.heapUsed() != 24<<20 || p.heapMax() != 512<<20 {
		t.Errorf("committed %d used %d max %d", p.heapCommitted(), p.heapUsed(), p.heapMax())
	}
	if p.gcName() != "Serial" || p.str("java.rt.vmArgs") != "-Xmx512m -XX:+UseSerialGC" {
		t.Errorf("gc %q args %q", p.gcName(), p.str("java.rt.vmArgs"))
	}
	if _, err := parsePerf([]byte("not perf data at all, not at all")); err == nil {
		t.Error("garbage parsed")
	}
}

func TestRole(t *testing.T) {
	for _, c := range []struct {
		argv []string
		want string
	}{
		{[]string{"/x/jk", "daemon", "run", "--home", "/h"}, "jkd"},
		{[]string{"/x/jk", "build"}, "jk"},
		{[]string{"/j/bin/java", "-Xmx512m", "-cp", "a/*", "cc.jumpkick.pack.PackHostMain"}, "jk-java (pack host)"},
		{[]string{"/j/bin/java", "-cp", "a/*", "cc.jumpkick.pack.PackWorkerMain", "javac"}, "worker javac"},
		{[]string{"/j/bin/java", "-cp", "e.jar", "cc.jumpkick.engine.EngineMain"}, "engine"},
		{[]string{"/j/bin/java", "-cp", "p.jar", "cc.jumpkick.plugin.PluginMain", "--pull"}, "compiler (pull)"},
		{[]string{"/j/bin/java", "-jar", "/a/b/tool.jar"}, "java -jar tool.jar"},
		{[]string{"/j/bin/java", "-Xmx1g", "org.junit.platform.console.ConsoleLauncher"}, "ConsoleLauncher"},
	} {
		if got := role(c.argv); got != c.want {
			t.Errorf("role(%v) = %q, want %q", c.argv, got, c.want)
		}
	}
}

func TestArgfileArgs(t *testing.T) {
	// As the pack's CaseRun writes one: a flag with a space double-quoted, single quotes inside.
	got := argfileArgs("-Xmx1G\n\"-XX:OnOutOfMemoryError=touch '/a b/oom-%p'\"\n# a comment\n'-Dx=y z'\n-cp\na.jar\ncc.Main\n")
	want := []string{"-Xmx1G", "-XX:OnOutOfMemoryError=touch '/a b/oom-%p'", "-Dx=y z", "-cp", "a.jar", "cc.Main"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("argfileArgs = %q, want %q", got, want)
	}
}

func TestSummarize(t *testing.T) {
	in := strings.Join([]string{
		`{"ev":"start","t":0,"pid":10,"argv":["/x/jkd"],"role":"jkd"}`,
		`{"ev":"start","t":0,"pid":11,"argv":["/j/bin/java","Main"],"role":"Main"}`,
		`{"ev":"jvm","t":0,"pid":11,"vmArgs":"-Xmx1g -XX:+UseG1GC -Xlog:disable","gc":"G1","heapMaxKiB":1048576}`,
		`{"ev":"s","t":0,"p":[[10,50000,40000,0,0],[11,100000,90000,60000,30000]]}`,
		`{"ev":"start","t":200,"pid":12,"argv":["/j/bin/java","T"],"role":"T"}`,
		`{"ev":"s","t":200,"p":[[10,50000,40000,0,0],[11,300000,290000,200000,150000],[12,400000,1,1,1]]}`,
		`{"ev":"exit","t":400,"pid":12}`,
		`{"ev":"s","t":400,"p":[[10,50000,40000,0,0],[11,120000,1,1,1]]}`,
		`{"ev":"end","t":400,"load":"1.0 1.0 1.0"}`,
	}, "\n")
	ru, err := parseRun("x", strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	s, peak, at := ru.summarize(0)
	if s.TreePeakMiB != 750000>>10 || s.JVMPeakMiB != 700000>>10 || peak != 1 || s.MostJVMs != 2 || s.JVMs != 2 {
		t.Errorf("peaks: %+v (peak sample %d)", s, peak)
	}
	if s.JVMAtMiB != 120000>>10 || at != 2 {
		t.Errorf("at the end: %+v", s)
	}
	if s, _, _ := ru.summarize(150 * time.Millisecond); s.AtS != 0.2 {
		t.Errorf("-at 150ms: the first sample at or after it, got %v s", s.AtS)
	}
	if fl := flagSummary(ru.procs[11]); fl != "-Xmx1g -XX:+UseG1GC" {
		t.Errorf("flags %q", fl)
	}
	var b strings.Builder
	ru.render(&b, s, peak, at)
	if !strings.Contains(b.String(), "| Main | 1 |") {
		t.Errorf("render:\n%s", b.String())
	}
}
