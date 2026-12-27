package nodepack

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/packsdk"
	"jumpkick.build/jk/protocol"
)

// The bases (docs/design/images.md, "Bases").
const (
	staticBase = "docker.io/nginxinc/nginx-unprivileged:stable-alpine-slim"
	serverBase = "gcr.io/distroless/nodejs{node-major-version}-debian13:nonroot"
	// slimBase stands in for a Node line distroless has no image of.
	slimBase = "docker.io/library/node:{node-major-version}-slim"
	// serverUser is distroless's nonroot user, by number so that a cluster can tell it is not root.
	serverUser = "65532"
	serverPort = "3000"
)

// distrolessMajors are the Node lines distroless makes images of: the even, long-supported ones.
var distrolessMajors = []string{"20", "22", "24", "26"}

// siteConf is the web server's configuration for a static site: an unknown path is the client-side
// router's and answers index.html, an unknown asset is a 404 (else a missing script is a page of
// HTML), and a browser asks each time whether its copy still holds (304). A project's own settings
// are files of /etc/nginx/site.d.
const siteConf = `server {
    listen 8080;
    server_name _;
    root /usr/share/nginx/html;
    absolute_redirect off;
    gzip on;
    gzip_vary on;
    gzip_types text/css text/javascript application/javascript application/json application/manifest+json image/svg+xml;
    add_header Cache-Control no-cache;
    include /etc/nginx/site.d/*.conf;
    location / {
        try_files $uri $uri.html $uri/ @fallback;
    }
    location @fallback {
        if ($uri ~* "\.(js|mjs|css|map|json|wasm|png|jpe?g|gif|svg|ico|webp|avif|woff2?|ttf|txt|xml|webmanifest)$") {
            return 404;
        }
        rewrite ^ /index.html last;
    }
}
`

//go:embed image.js
var imageScript string

// imageOf is a member's image and the actions that lay it out for each platform (docs/design/images.md,
// "Node servers", "Static sites"), or why there is none. build is the member's build.
func imageOf(m *member, pc *planCtx, pm pmTool, build protocol.Action, set protocol.ImageSettings) ([]protocol.Action, *protocol.ImagePlan, error) {
	o := m.out
	out := protocol.Input{Role: "site", Action: build.ID, Output: o.Name()}
	if o.Static {
		img := &protocol.ImagePlan{Member: m.id, Output: &out, Rides: true}
		site := osfile.IsFile(filepath.Join(m.dir, "index.html"))
		switch o.Framework {
		case "angular", "next", "sveltekit", "astro":
			site = true
		case "plain", "tsc":
			site = site || osfile.IsFile(filepath.Join(m.dir, "public", "index.html")) || osfile.IsFile(filepath.Join(m.dir, "src", "index.html"))
		}
		if !site {
			if set.Asked {
				return nil, nil, fmt.Errorf("no image: its build writes %s, which is no site (no index.html) and no server jk knows how to start (Next.js standalone, Nuxt, SvelteKit with adapter-node)", o.Dir)
			}
			return nil, img, nil // files another image may take
		}
		img.Base, img.Ports = staticBase, []int{8080}
		img.Layers = []protocol.ImageLayer{
			{Name: "conf", Entries: []protocol.ImageEntry{{Text: siteConf, To: "/etc/nginx/conf.d/default.conf"}}},
			{Name: "site", Entries: []protocol.ImageEntry{{Input: &out, To: "/usr/share/nginx/html", Served: true}}},
		}
		return nil, img, nil
	}
	if o.Entry == "" {
		switch o.Framework {
		case "next":
			return nil, nil, fmt.Errorf(`no image: next.config writes no server to ship; set output: "standalone" (or "export" for a static site)`)
		case "sveltekit":
			return nil, nil, fmt.Errorf("no image: SvelteKit's adapter decides what runs; use @sveltejs/adapter-node for a server or @sveltejs/adapter-static for a site")
		}
		return nil, nil, fmt.Errorf("no image: jk does not know how %s's build is started", o.Framework)
	}
	return serverImage(m, pc, pm, build, set)
}

// imageSpec is what image.js is told.
type imageSpec struct {
	Framework string `json:"framework"`
	// Built is the build's output directory below the member; Rel the member below its install root
	// ("" when it is the root).
	Built string `json:"built"`
	Rel   string `json:"rel"`
	Arch  string `json:"arch"` // Node's name: x64, arm64
	Libc  string `json:"libc"` // glibc, musl
	// Cross says the image's platform is not this machine's.
	Cross bool `json:"cross"`
	// Install is the package manager's production install, nil for a server that brings its packages;
	// Files what it reads below the install root.
	Install []string `json:"-"`
	Files   []string `json:"files,omitempty"`
}

func serverImage(m *member, pc *planCtx, pm pmTool, build protocol.Action, set protocol.ImageSettings) ([]protocol.Action, *protocol.ImagePlan, error) {
	o, tok := m.out, pc.tokens[m.id]
	major := firstVersion().FindString(tok[strings.LastIndex(tok, ":")+1:])
	major, _, _ = strings.Cut(major, ".")
	base := serverBase
	if !slices.Contains(distrolessMajors, major) {
		base = slimBase
	}
	img := &protocol.ImagePlan{Member: m.id, Base: base, Vars: map[string]string{"node-major-version": major}, User: serverUser, WorkingDir: "/app", Ports: []int{3000},
		Env: map[string]string{"NODE_ENV": "production", "HOSTNAME": "0.0.0.0", "PORT": serverPort}}
	used := base
	if set.Base != "" {
		used = set.Base
	}
	node := "node"
	if strings.Contains(used, "distroless") {
		node = "/nodejs/bin/node" // not on its PATH
	}
	libc := "glibc"
	if strings.Contains(used, "alpine") {
		libc = "musl"
	}
	rel := ""
	if m.installer != m.id {
		if r, err := filepath.Rel(m.manager.Dir, m.dir); err == nil {
			rel = filepath.ToSlash(r)
		}
	}
	spec := imageSpec{Framework: o.Framework, Built: o.Dir, Rel: rel, Libc: libc}
	entry := map[string]string{"next": "server.js", "nuxt": "server/index.mjs", "sveltekit": path.Join(rel, "build/index.js")}[o.Framework]
	img.Entrypoint = []string{node, "/app/" + entry}
	npm, err := findTool(Manager{Name: "npm"}, pc.env, pc.plat, pc.homes[m.id], "", nil)
	if err != nil {
		return nil, nil, err
	}
	inputs := []protocol.Input{{Role: "built", Name: "built", Action: build.ID, Output: o.Name()}}
	if o.Framework == "next" {
		inputs = append(inputs, protocol.Input{Role: "public", Glob: "public/**"})
	}
	material := []protocol.KeyItem{packsdk.Value("npm", npm.identity)}
	if o.Framework == "sveltekit" {
		// The build holds the server's own code and what it bundled; dependencies are read at run time.
		inputs = append(inputs, protocol.Input{Role: "manifest", Path: "package.json"})
		if len(m.pj.Dependencies)+len(m.pj.OptionalDependencies) > 0 {
			if err := productionInstall(m, &spec); err != nil {
				return nil, nil, err
			}
			from := installRootInputs(m, pc)
			inputs, material = append(inputs, from.inputs...), append(material, from.material...)
			material = append(material, packsdk.Value("manager", pm.identity))
		}
	}
	var acts []protocol.Action
	for _, platform := range set.Platforms {
		arch, ok := map[string]string{"linux/amd64": "x64", "linux/arm64": "arm64"}[platform]
		if !ok {
			return nil, nil, fmt.Errorf("[image] platforms: Node.js servers are built for linux/amd64 and linux/arm64, not %s", platform)
		}
		s := spec
		s.Arch = arch
		s.Cross = platform != pc.plat.OS+"/"+pc.plat.Arch || (libc == "musl") != (pc.plat.Libc == "musl")
		if s.Install != nil {
			s.Install = append(slices.Clone(pm.argv), s.Install...)
			if s.Cross {
				s.Install = append(s.Install, crossArgs(m.manager, arch, libc)...)
			}
			words, err := spawnWords(s.Install)
			if err != nil {
				return nil, nil, err
			}
			s.Install = words
		}
		on := strings.ReplaceAll(platform, "/", "-")
		text, err := json.Marshal(s)
		if err != nil {
			return nil, nil, err
		}
		a := protocol.Action{
			ID: m.id + ":node:image:" + on, Member: m.id, Kind: KindImage, Label: "lay out the server for " + platform, Stage: "package",
			Toolchain: tok, Inputs: slices.Clone(inputs),
			Outputs: []protocol.OutputDecl{{Name: "image", Path: "image/node/" + on, Kind: "dir"}},
			Key:     protocol.KeyMaterial{Version: keyVersion, Material: append(slices.Clone(material), packsdk.Value("script", textDigest(imageScript)), packsdk.Value("spec", string(text)), packsdk.Value("install", strings.Join(s.Install, " ")))},
			Run: protocol.Run{Exec: &protocol.Exec{Env: scriptEnv(pm),
				Argv: append([]string{tool(pc.plat, "node"), "-e", imageScript, "${input:built}", "${output:image}", m.manager.Dir, string(text), "--"}, append(slices.Clone(npm.argv), append([]string{"--"}, s.Install...)...)...)}},
		}
		acts = append(acts, a)
		in := func(role string) *protocol.Input {
			return &protocol.Input{Role: role, Action: a.ID, Output: "image"}
		}
		img.Layers = append(img.Layers,
			protocol.ImageLayer{Name: "deps", Platform: platform, Entries: []protocol.ImageEntry{{Input: in("deps"), Sub: "deps", To: "/app"}}},
			protocol.ImageLayer{Name: "app", Platform: platform, Entries: []protocol.ImageEntry{{Input: in("app"), Sub: "app", To: "/app"}}})
	}
	return acts, img, nil
}

// productionInstall is the install of what the server needs at run time, from the project's lock, with
// no development dependency.
func productionInstall(m *member, spec *imageSpec) error {
	mgr := m.manager
	if mgr.Lock == "" {
		return fmt.Errorf("no image: no lock file names the packages its server needs")
	}
	spec.Files = append([]string{"package.json", mgr.Lock}, installConfig...)
	if spec.Rel != "" && mgr.Name != "npm" {
		return fmt.Errorf("no image: its packages are installed through a %s workspace, which jk cannot install for one member's image yet; bundle them (devDependencies), or give the member a lock of its own", mgr.Name)
	}
	switch {
	case mgr.Name == "npm":
		spec.Install = []string{"ci", "--omit=dev", "--no-audit", "--no-fund", "--prefer-offline"}
		if spec.Rel != "" {
			spec.Install = append(spec.Install, "--workspace", spec.Rel, "--include-workspace-root=false")
			spec.Files = append(spec.Files, "**/package.json")
		}
	case mgr.Name == "pnpm":
		spec.Install = []string{"install", "--prod", "--frozen-lockfile", "--prefer-offline", "--config.node-linker=hoisted"}
	case mgr.Name == "bun":
		spec.Install = []string{"install", "--production", "--frozen-lockfile"}
	case !mgr.Berry:
		spec.Install = []string{"install", "--production", "--frozen-lockfile", "--prefer-offline", "--non-interactive"}
	default:
		return fmt.Errorf("no image: jk cannot make a production install with Yarn %s yet; bundle the server's packages (devDependencies), or use npm, pnpm or Bun", mgr.Pin)
	}
	return nil
}

// crossArgs make an install one of another platform's packages. No package's script runs: it would
// build for this machine.
func crossArgs(mgr Manager, arch, libc string) []string {
	switch mgr.Name {
	case "npm", "pnpm":
		return []string{"--ignore-scripts", "--os=linux", "--cpu=" + arch, "--libc=" + libc}
	case "bun":
		return []string{"--ignore-scripts", "--os=linux", "--cpu=" + arch}
	}
	return []string{"--ignore-scripts"}
}

type installFrom struct {
	inputs   []protocol.Input
	material []protocol.KeyItem
}

// installRootInputs are what the production install reads: as the member's own install, the manifests
// and the lock of its install root, its settings files, the person's, and the variables that move it.
func installRootInputs(m *member, pc *planCtx) installFrom {
	var from installFrom
	if m.installer == m.id {
		from.inputs = append(from.inputs, protocol.Input{Role: "lock", Path: m.manager.Lock})
		for _, c := range installConfig {
			from.inputs = append(from.inputs, protocol.Input{Role: "config", Glob: c})
		}
	} else {
		// Its files are the workspace's: named from its root.
		rel := func(name string) string {
			if r, err := filepath.Rel(pc.root, filepath.Join(m.manager.Dir, filepath.FromSlash(name))); err == nil {
				return filepath.ToSlash(r)
			}
			return name
		}
		from.inputs = append(from.inputs, protocol.Input{Role: "lock", Base: protocol.BaseWorkspace, Path: rel(m.manager.Lock)},
			protocol.Input{Role: "manifest", Base: protocol.BaseWorkspace, Glob: rel("**/package.json"), Exclude: []string{"**/node_modules/**", "**/target/**"}})
		for _, c := range installConfig {
			from.inputs = append(from.inputs, protocol.Input{Role: "config", Base: protocol.BaseWorkspace, Glob: rel(c)})
		}
	}
	for _, k := range slices.Sorted(maps.Keys(pc.env)) {
		if installReads(m.manager, k) {
			from.inputs = append(from.inputs, protocol.Input{Role: "env", Env: k})
		}
	}
	for _, rc := range userConfigs(m.manager, pc.env, pc.plat) {
		from.material = append(from.material, packsdk.Personal("user-config "+filepath.Base(rc), packsdk.FileDigest(rc)))
	}
	return from
}

func textDigest(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
