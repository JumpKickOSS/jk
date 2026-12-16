package javapack_test

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// hotSpotDeaths are how JDK 25's HotSpot says a worker or host JVM died (-XX:+ExitOnOutOfMemoryError
// prints "Terminating due to …" on stdout and exits 3; an error a thread did not catch is
// "Exception in thread …" on stderr), and what jkd must read each as: the heap's (the ladder
// climbs), a limit apart from it (named, never a larger heap), or neither.
var hotSpotDeaths = []struct {
	name    string
	code    int
	signal  string
	tail    []string
	ceiling bool
	limit   string
}{
	{"heap space", 3, "", []string{"Terminating due to java.lang.OutOfMemoryError: Java heap space"}, true, ""},
	{"GC overhead", 1, "", []string{`Exception in thread "main" java.lang.OutOfMemoryError: GC overhead limit exceeded`}, true, ""},
	{"exit 3, nothing said", 3, "", nil, true, ""},
	{"killed by the OS", -1, "killed", nil, true, ""},
	{"Metaspace", 3, "", []string{"Terminating due to java.lang.OutOfMemoryError: Metaspace"}, false, "Metaspace"},
	{"Metaspace, uncaught", 1, "", []string{`Exception in thread "jk-javac-1" java.lang.OutOfMemoryError: Metaspace`}, false, "Metaspace"},
	{"compressed class space", 3, "", []string{"Terminating due to java.lang.OutOfMemoryError: Compressed class space"}, false, "compressed class space"},
	{"direct buffer memory", 1, "", []string{
		`Exception in thread "main" java.lang.OutOfMemoryError: Cannot reserve 8388608 bytes of direct buffer memory (allocated: 1040384, limit: 1048576)`,
		"\tat java.base/java.nio.Bits.reserveMemory(Bits.java:178)",
	}, false, "direct buffer memory"},
	{"native thread", 1, "", []string{
		`[0.412s][warning][os,thread] Failed to start thread "Unknown thread" - pthread_create failed (EAGAIN) for attributes: stacksize: 1024k, guardsize: 0k, detached.`,
		`Exception in thread "main" java.lang.OutOfMemoryError: unable to create native thread: possibly out of memory or process/resource limits reached`,
	}, false, "native threads"},
	{"array limit", 3, "", []string{"Terminating due to java.lang.OutOfMemoryError: Requested array size exceeds VM limit"}, false, "room for one array larger than the JVM allows"},
	{"array length, the library's", 1, "", []string{`Exception in thread "main" java.lang.OutOfMemoryError: Required array length 2147483639 + 9 is too large`}, false, "room for one array larger than the JVM allows"},
	{"a crash", 134, "", []string{"# A fatal error has been detected by the Java Runtime Environment:"}, false, ""},
}

// TestJavaMemoryDeathsAreRead holds the Java pack's declarations of how its JVMs die of memory
// (pack.json's host, describe.json's pools) to HotSpot's real words: only the heap climbs the
// ladder, and Metaspace, the compressed class space, direct buffers, native threads and the array
// limit are named with the setting a person changes. jkd raises only Metaspace itself, the one
// limit the pack's launches set (-XX:MaxMetaspaceSize).
func TestJavaMemoryDeathsAreRead(t *testing.T) {
	specs := map[string]*protocol.OutOfMemory{}
	// pack.json alone, which is checked in: pack.ReadDescriptor would also read describe.json,
	// which only an assembled pack has.
	p, err := os.ReadFile("pack.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Host struct {
			Memory protocol.MemorySpec `json:"memory"`
		} `json:"host"`
	}
	if err := json.Unmarshal(p, &f); err != nil {
		t.Fatal(err)
	}
	specs["host"] = f.Host.Memory.OutOfMemory
	if b, err := os.ReadFile("describe.json"); err == nil {
		var desc protocol.Descriptor
		if err := json.Unmarshal(b, &desc); err != nil {
			t.Fatal(err)
		}
		for _, w := range desc.Workers {
			specs["pool "+w.Pool] = w.Memory.OutOfMemory
		}
	} else {
		t.Log("no describe.json (packs/java/assemble.sh): the host's declaration only")
	}
	for who, spec := range specs {
		if spec == nil {
			t.Errorf("%s declares no death of memory", who)
			continue
		}
		for _, c := range hotSpotDeaths {
			ceiling, limit := pack.MemoryDeath(spec, c.code, c.signal, c.tail)
			got := ""
			if limit != nil {
				got = limit.Name
				if limit.Name != "native threads" && limit.Name != "room for one array larger than the JVM allows" && limit.Remedy == "" {
					t.Errorf("%s, %s: no remedy said", who, c.name)
				}
			}
			if ceiling != c.ceiling || got != c.limit {
				t.Errorf("%s, %s: ceiling %v limit %q, want %v %q", who, c.name, ceiling, got, c.ceiling, c.limit)
			}
		}
	}
}

// metaspaceMiB is a Metaspace the pack host plans the fixture in but cannot compile it in, and in
// twice which it can: on JDK 25.0.4 the host plans in 30 MiB and compiles in 48 but not 40, so 36
// sits inside that window with room on both sides (JK_TEST_HOST_METASPACE_MIB overrides it).
var metaspaceMiB = func() string {
	if v := os.Getenv("JK_TEST_HOST_METASPACE_MIB"); v != "" {
		return v
	}
	return "36"
}()

// TestJavaHostMetaspace: a pack host that runs out of Metaspace compiling (HotSpot's
// ExitOnOutOfMemoryError exit, its words on stdout) is not run again on a larger heap, which would
// not cure it. Its launch's own -XX:MaxMetaspaceSize is raised once and the compile passes; one a
// person set in JK_PACK_HOST_JVM_ARGS fails the compile at once, saying what ran out and what to
// change.
func TestJavaHostMetaspace(t *testing.T) {
	parallelRows(t)
	for _, c := range []struct {
		name   string
		own    bool
		passes bool
		said   string
	}{
		{"the launch's own", true, true, "ran out of Metaspace at " + metaspaceMiB + " MiB running app:java:compile; ran it again with -XX:MaxMetaspaceSize="},
		{"a person's", false, false, "ran out of Metaspace running app:java:compile; not run again: a larger memory ceiling does not cure it (raise -XX:MaxMetaspaceSize in JK_PACK_HOST_JVM_ARGS)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setupAlone(t)
			flag := "-XX:MaxMetaspaceSize=" + metaspaceMiB + "m"
			var env []string
			if c.own {
				argv := slices.Clone(f.d.Host.Argv)
				i := slices.Index(argv, "-XX:MaxMetaspaceSize=1024m")
				if i < 0 {
					t.Fatalf("the host's launch sets no -XX:MaxMetaspaceSize=1024m: %v", argv)
				}
				argv[i] = flag
				f.d.Host.Argv = argv
			} else {
				env = []string{"JK_PACK_HOST_JVM_ARGS=" + flag}
			}
			dir := fixture(t)
			b := newBuilder(t, f, dir, func(cf *pack.Config) {
				cf.Env = func() []string { return append(f.env(), env...) }
			})
			did, r := b.build()
			ds := b.diagnostics()
			var why string
			for _, id := range r.Failed {
				if r.Nodes[id].Err != nil {
					why += r.Nodes[id].Err.Error() + "\n"
				}
			}
			if c.passes != (did["compile"] == "ran") {
				t.Fatalf("compile %q, want it to pass %v; diagnostics %v; failures %s", did["compile"], c.passes, ds, why)
			}
			if said(ds, c.said) == 0 && !strings.Contains(why, c.said) {
				t.Errorf("the run did not say %q: diagnostics %v; failures %s", c.said, ds, why)
			}
			if n := said(ds, "ran out of memory"); n != 0 || strings.Contains(why, "ran out of memory") {
				t.Errorf("a Metaspace death climbed the heap ladder: %v; failures %s", ds, why)
			}
		})
	}
}
