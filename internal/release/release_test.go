package release

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
)

func TestParseLatest(t *testing.T) {
	if l, err := ParseLatest([]byte("version 1.2.3\nissued 1767225600\n")); err != nil || l.Version != "1.2.3" || l.Issued.Unix() != 1767225600 {
		t.Fatalf("%+v %v", l, err)
	}
	for _, bad := range []string{"version 1.2.3\nissued 1\nextra\n", "version 1.2\nissued 1\n", "version 1.2.3\r\nissued 1\n", "version 1.2.3\nissued x\n", "version ../1\nissued 1\n"} {
		if _, err := ParseLatest([]byte(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestParseSums(t *testing.T) {
	h := strings.Repeat("ab", 32)
	if m, err := ParseSums([]byte(h + "  jk-1.0.0-linux-amd64.tar.gz\n")); err != nil || m["jk-1.0.0-linux-amd64.tar.gz"] != h {
		t.Fatalf("%v %v", m, err)
	}
	for _, bad := range []string{h + "  a\n" + h + "  a\n", h + " a\n", h + "  ../a\n", h + "  a"} {
		if _, err := ParseSums([]byte(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	ks, err := ParseKeys(base64.StdEncoding.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("version 1.0.0\nissued 1\n")
	if err := ks.Verify(data, Sign(priv, data)); err != nil {
		t.Fatal(err)
	}
	if err := ks.Verify([]byte("version 9.9.9\nissued 1\n"), Sign(priv, data)); err == nil {
		t.Fatal("a signature over other bytes verified")
	}
	if err := (Keys{}).Verify(data, Sign(priv, data)); err == nil {
		t.Fatal("no keys verified")
	}
}

func TestUnpackRefusesEscapes(t *testing.T) {
	for _, archive := range []string{"x.tar.gz", "x.zip"} {
		for _, name := range []string{"../evil", "/abs", "a/../../b", "..", "a/..", "C:evil", `a\..\..\b`} {
			data, err := pack(archive, []Entry{{Path: name, Data: []byte("x"), Mode: 0o644}})
			if err != nil {
				t.Fatal(err)
			}
			if err := unpack(data, archive, t.TempDir()); err == nil {
				t.Errorf("%s: %s unpacked", archive, name)
			}
		}
	}
}

// A release archive unpacks to at most maxUnpacked bytes, all entries together.
func TestUnpackIsBounded(t *testing.T) {
	old := maxUnpacked
	defer func() { maxUnpacked = old }()
	maxUnpacked = 1000
	for _, archive := range []string{"x.tar.gz", "x.zip"} {
		data, err := pack(archive, []Entry{{Path: "a", Data: make([]byte, 600), Mode: 0o644}, {Path: "b", Data: make([]byte, 600), Mode: 0o644}})
		if err != nil {
			t.Fatal(err)
		}
		if err := unpack(data, archive, t.TempDir()); err == nil || !strings.Contains(err.Error(), "more than") {
			t.Errorf("%s: an archive past the bound: %v", archive, err)
		}
		data, _ = pack(archive, []Entry{{Path: "a", Data: make([]byte, 600), Mode: 0o644}})
		if err := unpack(data, archive, t.TempDir()); err != nil {
			t.Errorf("%s: an archive within the bound: %v", archive, err)
		}
	}
}

func TestBuiltinKeysAreTrusted(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	k := base64.StdEncoding.EncodeToString(pub)
	old := BuiltinKeys
	defer func() { BuiltinKeys = old }()
	BuiltinKeys = k
	ks, err := TrustedKeys(t.TempDir(), func(string) string { return "" })
	if err != nil || len(ks) != 1 || !ks[0].Equal(pub) {
		t.Fatalf("TrustedKeys with a built-in key: %v %v", ks, err)
	}
	BuiltinKeys = "not a key"
	if _, err := TrustedKeys(t.TempDir(), func(string) string { return "" }); err == nil {
		t.Error("a bad built-in key was accepted")
	}
}
