package javapack_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// TestJavaPoolsFollowTheRuntimeHostRules holds every worker pool the Java pack declares to the
// rules of docs/design/runtime-hosts.md: jkd owns its memory (a declared size, which the lease
// ledger charges), it is leased per compile or test action and idles out (no pool stays resident
// past ten minutes), and a pool of one action per JVM is never sized by slots (langs, Kotlin,
// Groovy and Scala's compilers, takes several compiles at once and is).
func TestJavaPoolsFollowTheRuntimeHostRules(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("describe.json"))
	if err != nil {
		t.Skip("no describe.json: run packs/java/assemble.sh")
	}
	var d protocol.Descriptor
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, w := range d.Workers {
		seen[w.Pool] = true
		if w.Memory.DefaultBytes <= 0 {
			t.Errorf("pool %s declares no memory", w.Pool)
		}
		if w.IdleMs <= 0 || w.IdleMs > 10*60*1000 {
			t.Errorf("pool %s idles out after %d ms, want (0, 10 min]", w.Pool, w.IdleMs)
		}
		if w.Reuse == "" {
			t.Errorf("pool %s declares no reuse", w.Pool)
		}
		if w.Concurrency == 1 && w.Memory.PerSlotBytes != 0 {
			t.Errorf("pool %s runs one action per JVM but is sized by slots", w.Pool)
		}
	}
	for _, want := range []string{"javac", "langs", "junit"} {
		if !seen[want] {
			t.Errorf("no %s pool in the descriptor: %v", want, seen)
		}
	}
}

// TestJavaHostLaunchIsTheCompilers: the host serves the compiler and test pools itself (servedBy
// host), so pack.json launches it as the javac pool's JVM would be (the same flags, environment and
// memory, PackHostMain for PackWorkerMain): the two cannot drift apart.
func TestJavaHostLaunchIsTheCompilers(t *testing.T) {
	b, err := os.ReadFile("describe.json")
	if err != nil {
		t.Skip("no describe.json: run packs/java/assemble.sh")
	}
	var d protocol.Descriptor
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	p, err := os.ReadFile("pack.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Host struct {
			Name   string              `json:"name"`
			Argv   []string            `json:"argv"`
			Env    map[string]string   `json:"env"`
			Memory protocol.MemorySpec `json:"memory"`
		} `json:"host"`
	}
	if err := json.Unmarshal(p, &f); err != nil {
		t.Fatal(err)
	}
	for _, w := range d.Workers {
		if w.Pool != "javac" && w.Pool != "junit" {
			continue
		}
		if w.ServedBy != "host" {
			t.Errorf("pool %s is not served by the host", w.Pool)
			continue
		}
		var want []string
		for _, a := range w.Argv {
			if a == "cc.jumpkick.pack.PackWorkerMain" {
				want = append(want, "cc.jumpkick.pack.PackHostMain")
				break
			}
			want = append(want, a)
		}
		if strings.Join(f.Host.Argv, " ") != strings.Join(want, " ") {
			t.Errorf("pack.json's host launch is not the %s pool's:\n host %v\n pool %v", w.Pool, f.Host.Argv, want)
		}
		// The memory too: jkd sizes a host with perSlotBytes as it would that pool's worker, and
		// knows its death of memory as that pool's.
		if fmt.Sprint(f.Host.Env) != fmt.Sprint(w.Env) || !reflect.DeepEqual(f.Host.Memory, w.Memory) {
			t.Errorf("pack.json's host env or memory is not the %s pool's: %v %+v, want %v %+v", w.Pool, f.Host.Env, f.Host.Memory, w.Env, w.Memory)
		}
	}
	if f.Host.Name != "jk-java" {
		t.Errorf("the host process is called %q, want jk-java", f.Host.Name)
	}
}
