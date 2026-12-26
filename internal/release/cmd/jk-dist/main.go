// Command jk-dist makes and checks jk releases (package internal/release/dist):
//
//	jk-dist build     -version V -out SITE [-pack DIR]... [-platform OS/ARCH]... [-keys K1,K2] [-allow-dirty]
//	jk-dist sign      -site SITE -version V [-latest] [-key-env NAME | -key-file FILE]
//	jk-dist index     -site SITE -from URL|DIR|none [-version V] [-withdraw V=S]... [-defunct N=YYYY-MM-DD]... [-key-env NAME | -key-file FILE]
//	jk-dist verify    -site URL|DIR [-version V | -pointers [-served URL|DIR]] [-keys K1,K2] [-platform OS/ARCH]...
//	jk-dist manifests -site SITE -version V [-base URL] -out DIR
//	jk-dist notices   [-check] [-out FILE]
//	jk-dist keygen    -out FILE [-pub FILE]
//	jk-dist windows-exes -site SITE -version V -out DIR
//	jk-dist swap-signed  -site SITE -version V -from DIR
//	jk-dist sdk       -version V -out REPO -manifest FILE [-tree DIR] [-existing URL|DIR] [-allow-snapshot]
//
// Run from the repository root (go run ./internal/release/cmd/jk-dist …). The signing key is
// base64 of an ed25519 seed, read from $JK_RELEASE_SIGNING_KEY by default; keygen writes one
// (mode 0600, never printed) and the public key the clients and installers must trust: to the
// -pub file, printing nothing, or else to stdout. windows-exes and swap-signed take the Windows
// executables out of the archives to be Authenticode-signed and put the signed ones back
// (dist.SwapSigned), before sign.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/release/dist"
	"jumpkick.build/jk/internal/release/notices"
)

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(s string) error { *l = append(*l, s); return nil }

func platforms(l list) ([][2]string, error) {
	if len(l) == 0 {
		return dist.Platforms, nil
	}
	var out [][2]string
	for _, p := range l {
		goos, goarch, ok := strings.Cut(p, "/")
		if !ok {
			return nil, fmt.Errorf("-platform %q: want OS/ARCH", p)
		}
		out = append(out, [2]string{goos, goarch})
	}
	return out, nil
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: jk-dist build|sign|index|verify|manifests|notices|keygen|windows-exes|swap-signed|sdk [flags]")
		os.Exit(2)
	}
	ctx := context.Background()
	var err error
	switch os.Args[1] {
	case "build":
		err = cmdBuild(ctx, os.Args[2:])
	case "sign":
		err = cmdSign(os.Args[2:])
	case "index":
		err = cmdIndex(ctx, os.Args[2:])
	case "verify":
		err = cmdVerify(ctx, os.Args[2:])
	case "manifests":
		err = cmdManifests(os.Args[2:])
	case "notices":
		err = cmdNotices(os.Args[2:])
	case "keygen":
		err = cmdKeygen(os.Args[2:])
	case "windows-exes":
		err = cmdWindowsExes(os.Args[2:])
	case "swap-signed":
		err = cmdSwapSigned(os.Args[2:])
	case "sdk":
		err = cmdSDK(ctx, os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "jk-dist:", err)
		os.Exit(1)
	}
}

func cmdBuild(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("build", flag.ExitOnError)
	version := fs.String("version", "", "the version, without a leading v")
	out := fs.String("out", "", "the site directory")
	dirty := fs.Bool("allow-dirty", false, "build from a tree with uncommitted changes")
	keys := fs.String("keys", os.Getenv("JK_RELEASE_KEYS"), "release public keys (base64, comma separated) to build into the binaries; the installers must name them too")
	var packs, plats, extra list
	fs.Var(&packs, "pack", "a pack directory to ship (repeatable)")
	fs.Var(&extra, "extra", "a file published as it is in the version's directory and listed in SHA256SUMS (repeatable)")
	fs.Var(&plats, "platform", "OS/ARCH to build (repeatable; default every release platform)")
	_ = fs.Parse(args)
	if *version == "" || *out == "" {
		return errors.New("build needs -version and -out")
	}
	ps, err := platforms(plats)
	if err != nil {
		return err
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	start := time.Now()
	arts, err := dist.Build(ctx, dist.Options{Root: root, Version: *version, Out: *out, Platforms: ps, Packs: packs,
		AllowDirty: *dirty, Extra: extra, Keys: strings.FieldsFunc(*keys, func(r rune) bool { return r == ',' || r == ' ' }), Log: func(f string, a ...any) { fmt.Fprintf(os.Stderr, f+"\n", a...) }})
	if err != nil {
		return err
	}
	for _, a := range arts {
		fmt.Printf("%s  %s  %d\n", a.SHA256, a.Name, a.Size)
	}
	fmt.Fprintf(os.Stderr, "built %d files in %s\n", len(arts), time.Since(start).Round(time.Second))
	return nil
}

func signingKey(env, file string) (ed25519.PrivateKey, error) {
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		return dist.ParsePrivateKey(string(b))
	}
	s := os.Getenv(env)
	if s == "" {
		return nil, fmt.Errorf("$%s is empty: no signing key", env)
	}
	return dist.ParsePrivateKey(s)
}

func cmdSign(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ExitOnError)
	site := fs.String("site", "", "the site directory")
	version := fs.String("version", "", "the version to sign")
	latest := fs.Bool("latest", false, "also point latest/LATEST at the version")
	keyEnv := fs.String("key-env", "JK_RELEASE_SIGNING_KEY", "the environment variable holding the key")
	keyFile := fs.String("key-file", "", "a file holding the key, instead of the environment")
	_ = fs.Parse(args)
	if *site == "" || *version == "" {
		return errors.New("sign needs -site and -version")
	}
	k, err := signingKey(*keyEnv, *keyFile)
	if err != nil {
		return err
	}
	if err := dist.Sign(*site, *version, k, *latest, time.Now()); err != nil {
		return err
	}
	fmt.Printf("signed %s with %s\n", *version, dist.PublicKey(k))
	return nil
}

// cmdIndex writes and signs SITE/latest/INDEX: the index -from serves (verified against the
// signing key and JK_RELEASE_KEYS; none: a first, empty one) with the changes the flags name. A
// withdrawal and a tombstone are only ever these flags, given by the release operator.
func cmdIndex(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("index", flag.ExitOnError)
	site := fs.String("site", "", "the site directory the index is written into (latest/INDEX, latest/INDEX.sig)")
	from := fs.String("from", "", "the served site whose index is changed (a URL or a directory), or none for a first index")
	version := fs.String("version", "", "a release just published: the line of the form this jk-dist's release reads names it")
	keys := fs.String("keys", os.Getenv("JK_RELEASE_KEYS"), "public keys besides the signing key's that the served index may be signed with")
	keyEnv := fs.String("key-env", "JK_RELEASE_SIGNING_KEY", "the environment variable holding the key")
	keyFile := fs.String("key-file", "", "a file holding the key, instead of the environment")
	var withdraw, defunct list
	fs.Var(&withdraw, "withdraw", "V=S: release V is withdrawn, its users move to S (repeatable)")
	fs.Var(&defunct, "defunct", "N=YYYY-MM-DD: form N is defunct since that day (repeatable)")
	_ = fs.Parse(args)
	if *site == "" || *from == "" {
		return errors.New("index needs -site and -from (none for a first index)")
	}
	ch := dist.IndexChange{Version: *version, Form: release.Form, ReadsSince: release.ReadsSince, Defunct: map[int]time.Time{}}
	for _, w := range withdraw {
		v, s, ok := strings.Cut(w, "=")
		if !ok || v == "" || s == "" {
			return fmt.Errorf("-withdraw %q: want VERSION=SUCCESSOR", w)
		}
		ch.Withdraw = append(ch.Withdraw, release.Withdrawal{Version: strings.TrimPrefix(v, "v"), Successor: strings.TrimPrefix(s, "v")})
	}
	for _, d := range defunct {
		n, day, ok := strings.Cut(d, "=")
		num, err := strconv.Atoi(n)
		t, derr := time.Parse(time.DateOnly, day)
		if !ok || err != nil || derr != nil {
			return fmt.Errorf("-defunct %q: want FORM=YYYY-MM-DD", d)
		}
		ch.Defunct[num] = t
	}
	k, err := signingKey(*keyEnv, *keyFile)
	if err != nil {
		return err
	}
	trusted, err := release.ParseKeys(*keys)
	if err != nil {
		return err
	}
	trusted = append(trusted, k.Public().(ed25519.PublicKey))
	var prev *release.Index
	var prevDigest string
	if *from != "none" {
		if prev, prevDigest, err = dist.ReadIndex(ctx, dist.SiteFetcher(*from, nil), trusted); err != nil {
			return fmt.Errorf("the index %s serves: %w (none starts the first one)", *from, err)
		}
	}
	for _, w := range ch.Withdraw {
		if *from == "none" {
			return fmt.Errorf("-withdraw %s=%s: a first index withdraws nothing", w.Version, w.Successor)
		}
		if err := dist.CheckPublished(ctx, dist.SiteFetcher(*from, nil), trusted, w.Successor); err != nil {
			return fmt.Errorf("-withdraw %s=%s: the successor must be served and signed: %w", w.Version, w.Successor, err)
		}
	}
	ix, err := dist.UpdateIndex(prev, prevDigest, ch, time.Now())
	if err != nil {
		return err
	}
	if err := dist.WriteIndex(*site, ix, k); err != nil {
		return err
	}
	fmt.Printf("signed the release index with %s:\n%s", dist.PublicKey(k), ix.Bytes())
	return nil
}

func cmdVerify(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	site := fs.String("site", release.DefaultBase, "the site, a URL or a directory")
	version := fs.String("version", "", "the version to check (default LATEST's)")
	keys := fs.String("keys", os.Getenv("JK_RELEASE_KEYS"), "trusted public keys, base64, comma separated")
	pointers := fs.Bool("pointers", false, "check only LATEST and the release index (their signatures, and that the index does not withdraw LATEST's version)")
	served := fs.String("served", "", "with -pointers: the site serving now (a URL or a directory), whose index this one must be made from (its previous line) and newer than, or be")
	repair := fs.String("repair-from", "", "with -served: the kept copy of the last served INDEX that verified (INDEX.sig beside it), which this index must be made from, when the served pair does not verify (a half-finished upload)")
	var plats list
	fs.Var(&plats, "platform", "OS/ARCH that must have an archive (repeatable; default every release platform)")
	_ = fs.Parse(args)
	ks, err := release.ParseKeys(*keys)
	if err != nil {
		return err
	}
	if *pointers {
		l, ix, err := dist.VerifyPointers(ctx, dist.SiteFetcher(*site, nil), ks)
		if err != nil {
			return err
		}
		if ix == nil {
			return fmt.Errorf("%s serves no release index", *site)
		}
		if *served != "" {
			if err := followsServed(ctx, *served, *repair, ks, ix); err != nil {
				return fmt.Errorf("%s: %w", *site, err)
			}
		} else if *repair != "" {
			return errors.New("-repair-from needs -served")
		}
		fmt.Printf("verified LATEST (%s) and INDEX (issued %s), both signed\n", l.Version, ix.Issued.UTC().Format(time.RFC3339))
		return nil
	}
	ps, err := platforms(plats)
	if err != nil {
		return err
	}
	c, err := dist.Verify(ctx, dist.SiteFetcher(*site, nil), *version, ks, ps)
	if err != nil {
		return err
	}
	what := c.Version
	if c.Latest {
		what += " (LATEST)"
	}
	if c.Index != nil {
		what += ", INDEX signed"
	}
	fmt.Printf("verified %s: SHA256SUMS signed, %d archives match\n", what, len(c.Archives))
	return nil
}

func cmdManifests(args []string) error {
	fs := flag.NewFlagSet("manifests", flag.ExitOnError)
	site := fs.String("site", "", "the site directory holding <version>/SHA256SUMS")
	version := fs.String("version", "", "the version")
	base := fs.String("base", release.DefaultBase, "the public URL of the site")
	out := fs.String("out", "", "where jk.rb and jk.json are written")
	_ = fs.Parse(args)
	if *site == "" || *version == "" || *out == "" {
		return errors.New("manifests needs -site, -version and -out")
	}
	b, err := os.ReadFile(filepath.Join(*site, *version, "SHA256SUMS"))
	if err != nil {
		return err
	}
	sums, err := release.ParseSums(b)
	if err != nil {
		return err
	}
	rb, err := dist.Homebrew(*base, *version, sums)
	if err != nil {
		return err
	}
	js, err := dist.Scoop(*base, *version, sums)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*out, "jk.rb"), []byte(rb), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(*out, "jk.json"), []byte(js), 0o644)
}

// NoticesFile is the repository's third-party notices, the file every archive carries.
const NoticesFile = "THIRD_PARTY_NOTICES.md"

func cmdNotices(args []string) error {
	fs := flag.NewFlagSet("notices", flag.ExitOnError)
	check := fs.Bool("check", false, "fail when the file is not what it would be regenerated as")
	out := fs.String("out", NoticesFile, "the file")
	_ = fs.Parse(args)
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	if !*check {
		if err := notices.SyncNpmTexts(filepath.Join(root, "web")); err != nil {
			return err
		}
	}
	b, err := RootNotices(root)
	if err != nil {
		return err
	}
	if *check {
		old, _ := os.ReadFile(*out)
		if !bytes.Equal(old, b) {
			return fmt.Errorf("%s is out of date: run go run ./internal/release/cmd/jk-dist notices", *out)
		}
		return nil
	}
	return os.WriteFile(*out, b, 0o644)
}

// Commands are the repository's shipped Go commands: jk, the one executable.
var Commands = []string{"./cmd/jk"}

// RootNotices renders the repository's notices: every Go module the shipped binary links (the
// client, the daemon and the cache helper in one), every vendored dashboard asset, every npm package
// the dashboard's build ships and the
// components of the WebAssembly modules jkd embeds. A pack's
// other components are in the pack's own notices file, beside it in the archive.
func RootNotices(root string) ([]byte, error) {
	mods, err := notices.GoModules(root, Commands)
	if err != nil {
		return nil, err
	}
	web, err := notices.Vendored(filepath.Join(root, "web", "static", "vendor"), "web/static/vendor (see its README.md)")
	if err != nil {
		return nil, err
	}
	app, err := notices.Npm(filepath.Join(root, "web"))
	if err != nil {
		return nil, fmt.Errorf("%w\nrun npm ci in web/, then go run ./internal/release/cmd/jk-dist notices", err)
	}
	wasm, err := notices.Vendored(filepath.Join(root, "packs", "sql", "pgwasm", "licenses"), "packs/sql/pgwasm (built by build/build.sh; see licenses/README.md)")
	if err != nil {
		return nil, err
	}
	if err := notices.Check(slices.Concat(mods, web, app, wasm)); err != nil {
		return nil, err
	}
	return notices.Render("Third-party notices",
		"jk is Apache-2.0 (LICENSE, NOTICE). It includes the components below, each under its own "+
			"licence, reproduced here. Generated by `go run ./internal/release/cmd/jk-dist notices` from the module graph of the shipped "+
			"commands on every release platform, from `web/static/vendor`, from `web/package-lock.json` with `web/licenses`, and from `packs/sql/pgwasm/licenses`; do not edit by hand. Each pack shipped in `packs/` carries "+
			"its own notices file for what it adds.",
		[]notices.Section{
			{Title: "Go modules linked into the binary", Components: mods},
			{Title: "Dashboard assets embedded in jkd", Intro: "Served by jkd's dashboard from its own binary (no CDN).", Components: web},
			{Title: "npm packages in the dashboard's build", Intro: "The packages that code of the dashboard at `/next/` (`web/src`) comes from, with those they depend on.", Components: app},
			{Title: "WebAssembly modules embedded in jkd", Intro: "PostgreSQL's parser, compiled to WebAssembly and run by wazero inside jkd (the SQL harness).", Components: wasm},
		}), nil
}

func cmdKeygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)
	out := fs.String("out", "", "the file the private key (base64 seed) is written to, mode 0600")
	pub := fs.String("pub", "", "the file the public key is written to (then nothing is printed)")
	_ = fs.Parse(args)
	if *out == "" {
		return errors.New("keygen needs -out")
	}
	for _, f := range []string{*out, *pub} {
		if _, err := os.Stat(f); f != "" && err == nil {
			return fmt.Errorf("%s exists: a key file is never overwritten", f)
		}
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	// O_EXCL: two keygens racing for one file never both write it.
	f, err := os.OpenFile(*out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(base64.StdEncoding.EncodeToString(priv.Seed()) + "\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if *pub != "" {
		return os.WriteFile(*pub, []byte(dist.PublicKey(priv)+"\n"), 0o644)
	}
	fmt.Println(dist.PublicKey(priv))
	return nil
}

func cmdWindowsExes(args []string) error {
	fs := flag.NewFlagSet("windows-exes", flag.ExitOnError)
	site := fs.String("site", "", "the site directory")
	version := fs.String("version", "", "the version")
	out := fs.String("out", "", "where the executables are written, as <os>-<arch>/<path in the archive>")
	_ = fs.Parse(args)
	if *site == "" || *version == "" || *out == "" {
		return errors.New("windows-exes needs -site, -version and -out")
	}
	exes, err := dist.WindowsExecutables(*site, *version, *out)
	if err != nil {
		return err
	}
	for _, e := range exes {
		fmt.Println(e)
	}
	return nil
}

func cmdSwapSigned(args []string) error {
	fs := flag.NewFlagSet("swap-signed", flag.ExitOnError)
	site := fs.String("site", "", "the site directory")
	version := fs.String("version", "", "the version")
	from := fs.String("from", "", "the signed executables, laid out as windows-exes wrote them")
	_ = fs.Parse(args)
	if *site == "" || *version == "" || *from == "" {
		return errors.New("swap-signed needs -site, -version and -from")
	}
	swapped, err := dist.SwapSigned(*site, *version, *from)
	if err != nil {
		return err
	}
	for _, s := range swapped {
		fmt.Println("signed " + s)
	}
	return nil
}

// cmdSDK stages the plugin SDK the Java tree built into a Maven repository directory (dist.StageSDK)
// and writes jk-repo-<v>.sha256, which build -extra publishes with the release.
func cmdSDK(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("sdk", flag.ExitOnError)
	version := fs.String("version", "", "the release version")
	out := fs.String("out", "", "the repository directory the files are laid into")
	manifest := fs.String("manifest", "", "where jk-repo-<version>.sha256 is written")
	tree := fs.String("tree", "packs/java/jvm", "the Java tree whose modules built the SDK")
	existing := fs.String("existing", "", "the published repository (a URL or a directory) whose maven-metadata.xml versions are kept")
	snapshot := fs.Bool("allow-snapshot", false, "publish a snapshot build as the version (a rehearsal)")
	_ = fs.Parse(args)
	if *version == "" || *out == "" || *manifest == "" {
		return errors.New("sdk needs -version, -out and -manifest")
	}
	o := dist.SDKOptions{Version: *version, Out: *out, AllowSnapshot: *snapshot, Modules: map[string]string{
		"jk-host": filepath.Join(*tree, "target", "shared", "host"), "jk-plugin-sdk": filepath.Join(*tree, "target", "shared", "plugin-sdk")}}
	if *existing != "" {
		get := dist.SiteFetcher(*existing, nil)
		o.Existing = func(ctx context.Context, rel string) ([]byte, error) { return get(ctx, rel) }
	}
	files, err := dist.StageSDK(ctx, o)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*manifest, dist.RepoManifest(files), 0o644); err != nil {
		return err
	}
	fmt.Printf("staged %d files of the plugin SDK %s in %s; %s lists them\n", len(files), *version, *out, *manifest)
	return nil
}

// followsServed is dist.FollowsServed, or with repair (the kept copy of the last served index
// that verified) dist.FollowsKept, which is accepted only while the served pair does not verify.
func followsServed(ctx context.Context, served, repair string, ks release.Keys, ix *release.Index) error {
	err := dist.FollowsServed(ctx, dist.SiteFetcher(served, nil), ks, ix)
	switch {
	case repair == "" && errors.Is(err, dist.ErrServedUnverified):
		return fmt.Errorf("%w; repair it with upload-site.sh --index DIR --repair <scratch>/served/INDEX (the kept copy of the last served index that verified)", err)
	case repair == "":
		return err
	case err == nil:
		return errors.New("-repair-from: the served INDEX and INDEX.sig verify: there is nothing to repair")
	case !errors.Is(err, dist.ErrServedUnverified):
		return err
	}
	kept, rerr := os.ReadFile(repair)
	if rerr != nil {
		return fmt.Errorf("-repair-from: %w", rerr)
	}
	keptSig, rerr := os.ReadFile(repair + ".sig")
	if rerr != nil {
		return fmt.Errorf("-repair-from: the kept index's signature: %w", rerr)
	}
	return dist.FollowsKept(kept, keptSig, ks, ix)
}
