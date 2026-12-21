package action

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"strconv"
)

// Read sets on the remote tier. A result kept under the key its reads give (WithReads) is found
// from its stable key through the read sets the stable key holds; locally those sit in
// <root>/reads/, and a second machine needs them too. The remote tier keeps them as records of its
// own protocol, so a store needs nothing new: stable key k has MaxReadSets slots, keys
// ReadSetSlot(k, 0..7), each holding one read set (WRITES read-set, READS k, the set as its one
// INPUT line). Slots are written once (a store keeps the first record under a key): a writer takes
// the first free slot unless one holds its set already, and the slots of a stable key expire with
// the store's other records.
//
// A slot record is parsed as untrusted, as every remote record is: its KEY must be the slot's,
// its READS the stable key asked for, its set well-formed JSON of at most MaxSharedReadSet bytes.
// What the set names (relative paths, variable names) is the caller's to check, and the key a
// result is looked up under is always made here, from the set and this machine's own values, so a
// set the store altered can only lead to a miss. Variable values never travel: a set holds names.

// MaxSharedReadSet is the largest read set, as JSON, that leaves the machine.
const MaxSharedReadSet = 64 << 10

const (
	readSetKind  = "core:read-set"
	readSetTask  = "read-set"
	readSetInput = "read-set"
	maxSlotStash = 4096
)

// ReadSetSlot is the key of slot i of stable key k's shared read sets.
func ReadSetSlot(k Key, i int) Key {
	return sha256.Sum256([]byte("jk-read-set 1\n" + k.String() + "\n" + strconv.Itoa(i) + "\n"))
}

func slotKeys(k Key) []Key {
	out := make([]Key, MaxReadSets)
	for i := range out {
		out[i] = ReadSetSlot(k, i)
	}
	return out
}

// HasRemote reports whether the cache has a remote tier.
func (c *Cache) HasRemote() bool { return c.remote != nil }

// stashSlots keeps what a remote lookup of stable said of its read-set slots, for the read-set
// lookup that follows a miss. Bounded: a lookup nobody follows (a forecast) leaves at most
// maxSlotStash behind.
func (c *Cache) stashSlots(stable Key, texts map[Key][]byte) {
	slots := map[Key][]byte{}
	for _, k := range slotKeys(stable) {
		if t, ok := texts[k]; ok {
			slots[k] = t
		}
	}
	if c.nslots.Add(1) > maxSlotStash {
		c.slots.Range(func(k, _ any) bool { c.slots.Delete(k); return true })
		c.nslots.Store(1)
	}
	c.slots.Store(stable, slots)
}

// RemoteReadSets are the read sets the remote tier keeps for stable key k, in slot order, each as
// its writer encoded it: one lookup of the slots, none when the remote lookup of k just answered
// them. A slot whose record is refused is skipped and counted. Nil without a remote tier or when
// it cannot be reached.
func (c *Cache) RemoteReadSets(ctx context.Context, k Key) [][]byte {
	if c.remote == nil {
		return nil
	}
	var texts map[Key][]byte
	if v, ok := c.slots.LoadAndDelete(k); ok {
		texts = v.(map[Key][]byte)
	} else {
		var err error
		if texts, err = c.remote.Records(ctx, Lookup{Keys: slotKeys(k), Platform: c.host}); err != nil {
			c.remoteErrors.Add(1)
			c.logf("jk: remote cache %s unreachable: %v", c.remote.Name(), err)
			return nil
		}
	}
	var out [][]byte
	for _, slot := range slotKeys(k) {
		text, ok := texts[slot]
		if !ok {
			continue
		}
		set, err := parseReadSet(text, slot, k)
		if err != nil {
			c.refused.Add(1)
			c.logf("jk: remote read set refused: key=%s slot=%s cause=%v", k, slot, err)
			continue
		}
		out = append(out, set)
	}
	return out
}

// parseReadSet is the read set a slot record holds, refused unless the record is one.
func parseReadSet(text []byte, slot, stable Key) ([]byte, error) {
	r, err := Parse(text, slot)
	if err != nil {
		return nil, err
	}
	if r.Writes != WritesReadSet || r.Kind != readSetKind {
		return nil, refused("not a read set: writes %q kind %q", r.Writes, r.Kind)
	}
	if r.ReadsOf != stable {
		return nil, refused("a read set of another key")
	}
	set := []byte(r.Inputs[readSetInput])
	if len(set) == 0 || len(set) > MaxSharedReadSet || !json.Valid(set) {
		return nil, refused("the read set is not JSON of at most %d bytes", MaxSharedReadSet)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, set); err != nil {
		return nil, refused("the read set: %v", err)
	}
	return compact.Bytes(), nil
}

func (c *Cache) readSetRecord(slot, stable Key, set []byte) ([]byte, error) {
	r := &Record{Task: readSetTask, Key: slot, Kind: readSetKind, Writes: WritesReadSet,
		Created: c.now().UTC().Truncate(1e9), Producer: "jk", Wall: -1, ReadsOf: stable,
		Inputs: map[string]string{readSetInput: string(set)}}
	return r.MarshalText()
}

// ShareReadSet offers set, a read set of stable key k fit to leave the machine (names only, no
// path of this machine), to the remote tier behind the build, as uploads go: into the first free
// slot of k unless a slot holds it already. Nothing happens without a writable remote tier and
// uploads (WithUploads) that ctx allows (Uploading), or for a set over MaxSharedReadSet.
func (c *Cache) ShareReadSet(ctx context.Context, k Key, set []byte) {
	var compact bytes.Buffer
	if c.up == nil || c.remote == nil || !c.remote.Writable() || !c.up.on(ctx) || json.Compact(&compact, set) != nil || compact.Len() > MaxSharedReadSet {
		return
	}
	c.up.offerReadSet(k, compact.Bytes())
}

// putReadSet puts set into k's first free slot unless one holds it: one lookup of the slots, then
// per slot tried a put and a lookup of it again (a writer that took it first keeps it).
func (c *Cache) putReadSet(ctx context.Context, k Key, set []byte) error {
	keys := slotKeys(k)
	texts, err := c.remote.Records(ctx, Lookup{Keys: keys, Platform: c.host})
	if err != nil {
		return err
	}
	for slot, text := range texts {
		if s, err := parseReadSet(text, slot, k); err == nil && bytes.Equal(s, set) {
			return nil
		}
	}
	for _, slot := range keys {
		if _, taken := texts[slot]; taken {
			continue
		}
		text, err := c.readSetRecord(slot, k, set)
		if err != nil {
			return err
		}
		if err := c.remote.PutRecord(ctx, slot, text); err != nil {
			return err
		}
		again, err := c.remote.Records(ctx, Lookup{Keys: []Key{slot}, Platform: c.host})
		if err != nil {
			return err
		}
		got, ok := again[slot]
		if !ok {
			return nil // the store took it and does not say: done
		}
		if s, err := parseReadSet(got, slot, k); err == nil && bytes.Equal(s, set) {
			return nil
		}
	}
	return ErrSkipped // every slot holds another set: k's sets are full on this store
}
