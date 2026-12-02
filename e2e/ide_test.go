package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ideModel is the part of the Java pack's IDE model (jk's IdeWireModel) the tests read.
type ideModel struct {
	Error           *string  `json:"error"`
	WsRoot          string   `json:"wsRoot"`
	RootName        string   `json:"rootName"`
	Workspace       bool     `json:"workspace"`
	ModuleDirs      []string `json:"moduleDirs"`
	Names           []string `json:"names"`
	JavaReleases    []string `json:"javaReleases"`
	ClassesDirs     []string `json:"classesDirs"`
	LibNames        []string `json:"libNames"`
	LibJars         []string `json:"libJars"`
	LibSources      []string `json:"libSources"`
	SiblingRefs     []string `json:"siblingRefs"`
	LibEntries      []string `json:"libEntries"`
	ProcessorJars   []string `json:"processorJars"`
	SdkHomes        []string `json:"sdkHomes"`
	SdkNames        []string `json:"sdkNames"`
	SdkEntries      []string `json:"sdkEntries"`
	Languages       []string `json:"languages"`
	DefSdkName      string   `json:"defSdkName"`
	TestClassesDirs []string `json:"testClassesDirs"`
}

// TestJavaIde: jk ide --print-model prints the model the IntelliJ plugin reads, its jars real
// named files jkd laid down, its JDK the one jkd bound; jk ide writes jk's IntelliJ and VS Code
// files and .bsp/jk.json; jk sync lays the packages down; jk bsp serves a BSP client.
func TestJavaIde(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	copyTree(t, fixture(t, "javatrio"), dir)

	r := e.jk(dir, "sync")
	if r.code != 0 || !strings.Contains(r.stdout, "Synced") {
		t.Fatalf("jk sync: %s", r)
	}
	if _, err := os.Stat(filepath.Join(dir, "jk-lock.toml")); err != nil {
		t.Fatalf("jk sync wrote no lock: %v", err)
	}
	if r := e.jk(dir, "sync"); r.code != 0 || !strings.Contains(r.stdout, "up to date") {
		t.Fatalf("jk sync again: %s", r)
	}

	r = e.jk(dir, "ide", "--print-model", "--offline")
	if r.code != 0 {
		t.Fatalf("jk ide --print-model: %s", r)
	}
	var m ideModel
	if err := json.Unmarshal([]byte(r.stdout), &m); err != nil {
		t.Fatalf("jk ide --print-model printed no JSON (%v):\n%s", err, r.stdout)
	}
	if m.Error != nil {
		t.Fatalf("model error: %s", *m.Error)
	}
	if want := []string{"lib", "service", "app"}; !slices.Equal(m.Names, want) || !m.Workspace || m.RootName != "trio" {
		t.Errorf("modules %v (want %v), workspace %v, root %q", m.Names, want, m.Workspace, m.RootName)
	}
	real, _ := filepath.EvalSymlinks(dir)
	if m.WsRoot != dir && m.WsRoot != real {
		t.Errorf("wsRoot %q, want %q", m.WsRoot, dir)
	}
	if len(m.LibJars) == 0 {
		t.Fatalf("no libraries: %s", r.stdout)
	}
	for _, j := range m.LibJars {
		if !strings.HasSuffix(j, ".jar") || !strings.HasPrefix(j, e.home) {
			t.Errorf("library %s is not a named jar under jkd's home", j)
		}
		if _, err := os.Stat(j); err != nil {
			t.Errorf("library %s: %v", j, err)
		}
	}
	if !slices.ContainsFunc(m.LibNames, func(n string) bool { return strings.Contains(n, "lombok") }) ||
		!slices.ContainsFunc(m.LibNames, func(n string) bool { return strings.Contains(n, "junit-jupiter-api") }) {
		t.Errorf("libraries %v lack lombok or junit-jupiter-api", m.LibNames)
	}
	if !slices.Contains(m.SiblingRefs, "1|lib|COMPILE") || !slices.Contains(m.SiblingRefs, "2|service|COMPILE") {
		t.Errorf("sibling refs %v: want 1|lib|COMPILE and 2|service|COMPILE", m.SiblingRefs)
	}
	if len(m.SdkHomes) != 3 || m.SdkHomes[0] == "" {
		t.Errorf("SDK homes %v", m.SdkHomes)
	} else if _, err := os.Stat(filepath.Join(m.SdkHomes[0], "bin", exe("javac"))); err != nil {
		t.Errorf("SDK home %s has no javac: %v", m.SdkHomes[0], err)
	}
	if !slices.Equal(m.JavaReleases, []string{"25", "25", "25"}) {
		t.Errorf("releases %v", m.JavaReleases)
	}

	// The files jk's generators write, and the BSP connection.
	cfg := t.TempDir()
	r = e.jk(dir, "ide", "--offline", "--ide-config-dir", cfg)
	if r.code != 0 {
		t.Fatalf("jk ide: %s", r)
	}
	for _, f := range []string{".idea/modules.xml", "lib/lib.iml", "service/service.iml", ".vscode/settings.json", "service/.classpath", ".bsp/jk.json"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("jk ide wrote no %s: %v\n%s", f, err, r)
		}
	}
	iml := read(t, filepath.Join(dir, "service", "service.iml"))
	if !strings.Contains(iml, "module-name=\"lib\"") && !strings.Contains(iml, "module-name='lib'") {
		t.Errorf("service.iml does not depend on the lib module:\n%s", iml)
	}
	var conn struct {
		Name      string   `json:"name"`
		Argv      []string `json:"argv"`
		Languages []string `json:"languages"`
	}
	if err := json.Unmarshal([]byte(read(t, filepath.Join(dir, ".bsp", "jk.json"))), &conn); err != nil || conn.Name != "jk" ||
		len(conn.Argv) != 3 || conn.Argv[1] != "bsp" || !slices.Equal(conn.Languages, []string{"java"}) {
		t.Errorf(".bsp/jk.json: %+v %v", conn, err)
	}

	// The VS Code extension's route: the model as one Eclipse project per member.
	h := e.httpClient(e.status())
	resp, body := h.do("GET", "/api/project/model?dir="+url.QueryEscape(dir)+"&view=jdt", nil, true)
	var jdt struct {
		Root     string `json:"root"`
		Projects []struct {
			Name    string `json:"name"`
			JdkHome string `json:"jdkHome"`
			Entries []struct {
				Kind, Path, Name string
			} `json:"entries"`
		} `json:"projects"`
	}
	if resp.StatusCode != 200 || json.Unmarshal(body, &jdt) != nil || len(jdt.Projects) != 3 || jdt.Projects[1].Name != "service" {
		t.Errorf("GET /api/project/model: %d %s", resp.StatusCode, body)
	} else if !strings.Contains(string(body), `"kind":"project","name":"lib"`) || !strings.Contains(string(body), "lombok-1.18.48.jar") {
		t.Errorf("the service project lacks the lib project or lombok: %s", body)
	}
	if resp, body := h.do("GET", "/api/project/model?dir="+url.QueryEscape(dir)+"&view=nope", nil, true); resp.StatusCode == 200 {
		t.Errorf("an unknown view: %d %s", resp.StatusCode, body)
	}

	// The MCP ide tool: the same generators, a preview that writes nothing.
	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	if err := os.RemoveAll(filepath.Join(dir, ".vscode")); err != nil {
		t.Fatal(err)
	}
	text, isErr := c.tool("ide", map[string]any{"dir": dir, "kind": "vscode", "preview": true})
	// jkd names a workspace by its real path (macOS's temporary directory is under the /var link).
	if isErr || (!strings.Contains(text, "would write "+filepath.Join(dir, ".vscode", "settings.json")) &&
		!strings.Contains(text, "would write "+filepath.Join(real, ".vscode", "settings.json"))) {
		t.Errorf("ide(preview) over MCP: %v %s", isErr, text)
	}
	if _, err := os.Stat(filepath.Join(dir, ".vscode")); err == nil {
		t.Error("ide(preview) over MCP wrote .vscode")
	}
	if text, isErr := c.tool("ide", map[string]any{"dir": dir, "kind": "vscode"}); isErr || !strings.Contains(text, "IDE files for") {
		t.Errorf("ide over MCP: %v %s", isErr, text)
	}
	if _, err := os.Stat(filepath.Join(dir, ".vscode", "settings.json")); err != nil {
		t.Errorf("ide over MCP wrote no .vscode/settings.json: %v", err)
	}

	t.Run("bsp", func(t *testing.T) { bspSession(t, e, dir) })
}

// bspClient speaks BSP to a jk bsp process.
type bspClient struct {
	t     *testing.T
	in    io.WriteCloser
	out   *bufio.Reader
	id    int
	notes []map[string]any
}

func (c *bspClient) send(v any) {
	b, _ := json.Marshal(v)
	if _, err := fmt.Fprintf(c.in, "Content-Length: %d\r\n\r\n%s", len(b), b); err != nil {
		c.t.Fatalf("bsp send: %v", err)
	}
}

func (c *bspClient) read() map[string]any {
	n := -1
	for {
		line, err := c.out.ReadString('\n')
		if err != nil {
			c.t.Fatalf("bsp read: %v", err)
		}
		line = strings.TrimSpace(line)
		if line == "" && n >= 0 {
			break
		}
		if v, ok := strings.CutPrefix(line, "Content-Length:"); ok {
			n, _ = strconv.Atoi(strings.TrimSpace(v))
		}
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(c.out, b); err != nil {
		c.t.Fatalf("bsp read body: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		c.t.Fatalf("bsp body %s: %v", b, err)
	}
	return m
}

// call sends a request and reads to its answer, keeping the notifications that come first.
func (c *bspClient) call(method string, params any) map[string]any {
	c.id++
	c.send(map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params})
	for {
		m := c.read()
		if _, ok := m["method"]; ok {
			c.notes = append(c.notes, m)
			continue
		}
		if id, _ := m["id"].(float64); int(id) == c.id {
			if e, ok := m["error"]; ok {
				c.t.Fatalf("%s: error %v", method, e)
			}
			res, _ := m["result"].(map[string]any)
			return res
		}
	}
}

func items(res map[string]any, key string) []any {
	v, _ := res[key].([]any)
	return v
}

func bspSession(t *testing.T, e *env, dir string) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(bin, exe("jk")), "bsp")
	cmd.Dir = dir
	cmd.Env = append([]string{}, e.vars...)
	if err := e.checkEnv(cmd.Env); err != nil {
		t.Fatal(err)
	}
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	var errb strings.Builder
	cmd.Stderr = &errb
	unlock := dieWithTest(cmd)
	defer unlock()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := &bspClient{t: t, in: stdin, out: bufio.NewReader(stdout)}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("jk bsp stderr:\n%s", errb.String())
		}
	}()
	root := "file://" + dir
	init := c.call("build/initialize", map[string]any{"displayName": "e2e", "version": "1", "bspVersion": "2.1.0",
		"rootUri": root, "capabilities": map[string]any{"languageIds": []string{"java"}}})
	caps, _ := init["capabilities"].(map[string]any)
	if init["displayName"] != "jk" || caps["compileProvider"] == nil || caps["runProvider"] != nil {
		t.Errorf("initialize: %v", init)
	}
	c.send(map[string]any{"jsonrpc": "2.0", "method": "build/initialized", "params": map[string]any{}})

	targets := items(c.call("workspace/buildTargets", map[string]any{}), "targets")
	ids := map[string]string{}
	for _, tg := range targets {
		m := tg.(map[string]any)
		ids[m["displayName"].(string)] = m["id"].(map[string]any)["uri"].(string)
	}
	if ids["lib"] == "" || ids["service"] == "" || ids["app"] == "" {
		t.Fatalf("targets: %v", targets)
	}
	svc := []map[string]string{{"uri": ids["service"]}}
	src := items(c.call("buildTarget/sources", map[string]any{"targets": svc}), "items")
	if len(src) != 1 || !strings.Contains(fmt.Sprint(src), "service/src/main/java") {
		t.Errorf("sources: %v", src)
	}
	opts := items(c.call("buildTarget/javacOptions", map[string]any{"targets": svc}), "items")
	if len(opts) != 1 || !strings.Contains(fmt.Sprint(opts), "lombok") {
		t.Errorf("javacOptions: %v", opts)
	}
	inv := items(c.call("buildTarget/inverseSources", map[string]any{"textDocument": map[string]string{
		"uri": fileURL(filepath.Join(dir, "service", "src", "main", "java", "trio", "service", "Greeting.java"))}}), "targets")
	if len(inv) != 1 || !strings.Contains(fmt.Sprint(inv), ids["service"]) {
		t.Errorf("inverseSources: %v", inv)
	}

	// A compile error is published on its file; the next green compile clears it.
	greeting := filepath.Join(dir, "service/src/main/java/trio/service/Greeting.java")
	good := read(t, greeting)
	write(t, greeting, strings.Replace(good, "{", "{ int broken = ;", 1))
	res := c.call("buildTarget/compile", map[string]any{"targets": svc, "originId": "o1"})
	if res["statusCode"] != float64(2) {
		t.Errorf("compile of a broken file: %v", res)
	}
	pub := func() []map[string]any {
		var out []map[string]any
		for _, n := range c.notes {
			if n["method"] == "build/publishDiagnostics" {
				out = append(out, n["params"].(map[string]any))
			}
		}
		c.notes = nil
		return out
	}
	d := pub()
	if len(d) == 0 || !strings.Contains(fmt.Sprint(d), "Greeting.java") || len(items(d[0], "diagnostics")) == 0 {
		t.Errorf("no diagnostics published for the broken file: %v", d)
	}
	write(t, greeting, good)
	if res := c.call("buildTarget/compile", map[string]any{"targets": svc}); res["statusCode"] != float64(1) {
		t.Errorf("compile: %v", res)
	}
	if d := pub(); len(d) != 1 || len(items(d[0], "diagnostics")) != 0 {
		t.Errorf("the fixed file's diagnostics were not cleared: %v", d)
	}
	if res := c.call("buildTarget/test", map[string]any{"targets": []map[string]string{{"uri": ids["lib"]}}}); res["statusCode"] != float64(1) {
		t.Errorf("test: %v", res)
	}
	c.id++
	c.send(map[string]any{"jsonrpc": "2.0", "id": c.id, "method": "buildTarget/run", "params": map[string]any{"target": map[string]string{"uri": ids["app"]}}})
	if m := c.read(); m["error"] == nil {
		t.Errorf("buildTarget/run answered without an error: %v", m)
	}
	c.call("build/shutdown", nil)
	c.send(map[string]any{"jsonrpc": "2.0", "method": "build/exit"})
}

// TestJavaIdeMatchesOldModel compares jkd's model of the javatrio fixture with the Java-only jk's
// of the same project in its flat format, field by field: testdata/javatrio.old-ide-model.json is
// what the installed jk 0.61 printed for `jk ide --print-model` on that copy (2026-11-28, a private
// home; its root, store and JDK directory replaced by @ROOT@, @STORE@ and @JDKS@), and
// JK_E2E_IDE_OLD_MODEL names another such file (its "wsRoot" replaced by this run's root). Jars
// compare by file name (each system keeps them in its own store), SDK homes by their pointer's
// name, sources jars are left out (what each store holds of them differs).
func TestJavaIdeMatchesOldModel(t *testing.T) {
	oldFile := os.Getenv("JK_E2E_IDE_OLD_MODEL")
	if oldFile == "" {
		if runtime.GOOS != "linux" {
			// The recording names its host's JDK (Temurin) and its paths' separators.
			t.Skip("the recorded old model is Linux's; JK_E2E_IDE_OLD_MODEL names one recorded on this host")
		}
		oldFile = filepath.Join("testdata", "javatrio.old-ide-model.json")
	}
	e := javaEnv(t)
	dir := t.TempDir()
	copyTree(t, fixture(t, "javatrio"), dir)
	r := e.jk(dir, "ide", "--print-model", "--no-sources")
	if r.code != 0 {
		t.Fatalf("jk ide --print-model: %s", r)
	}
	if out := os.Getenv("JK_E2E_IDE_MODEL_OUT"); out != "" {
		// For a consumer run outside the test (the IntelliJ plugin's JkProjectGraph): the model
		// with this run's root as @ROOT@.
		if err := os.WriteFile(out, []byte(strings.ReplaceAll(r.stdout, dir, "@ROOT@")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var old, now map[string]any
	if err := json.Unmarshal([]byte(read(t, oldFile)), &old); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(r.stdout), &now); err != nil {
		t.Fatal(err)
	}
	oldRoot, _ := old["wsRoot"].(string)
	// The old model was recorded on a machine with one JDK release (defSdkVersion); this one may
	// have a later update of the same feature release, which both jks report as found. Its full
	// version is read as the recorded one, so the comparison is of the model, not of the machine.
	oldJDK, _ := old["defSdkVersion"].(string)
	nowJDK, _ := now["defSdkVersion"].(string)
	sameFeature := oldJDK != "" && nowJDK != "" && strings.Split(oldJDK, ".")[0] == strings.Split(nowJDK, ".")[0]
	if sameFeature && oldJDK != nowJDK {
		t.Logf("the old model was recorded with JDK %s, this machine has %s: read as the same", oldJDK, nowJDK)
	}
	norm := func(key string, v any) string {
		b, _ := json.Marshal(v)
		s := string(b)
		if sameFeature && (key == "defSdkVersion" || key == "sdkVersions" || key == "sdkEntries") {
			s = strings.ReplaceAll(s, nowJDK, oldJDK)
			b = []byte(s)
		}
		switch key {
		case "libJars", "sdkHomes", "defSdkHome", "processorJars":
			var xs []string
			if json.Unmarshal(b, &xs) != nil {
				var one string
				_ = json.Unmarshal(b, &one)
				xs = []string{one}
			}
			for i, x := range xs {
				xs[i] = filepath.Base(x)
			}
			b, _ = json.Marshal(xs)
			return string(b)
		case "sdkEntries":
			var xs []string
			_ = json.Unmarshal(b, &xs)
			for i, x := range xs {
				if p := strings.Split(x, "|"); len(p) == 3 {
					xs[i] = p[0] + "|" + filepath.Base(p[1]) + "|" + p[2]
				}
			}
			b, _ = json.Marshal(xs)
			return string(b)
		}
		return strings.ReplaceAll(s, oldRoot, dir)
	}
	same := 0
	for k, ov := range old {
		if k == "libSources" {
			continue
		}
		nv, ok := now[k]
		if !ok {
			t.Errorf("%s: absent from jkd's model", k)
			continue
		}
		if k == "libEntries" {
			// The old jk reads one lock for the whole workspace, so every module gets every row
			// a module of it declares (lombok, provided, in lib and app too); jkd's lock is per
			// member. jkd's rows must be the old ones, each module's a subset.
			oldRows, newRows := map[string]bool{}, map[string]bool{}
			for _, x := range ov.([]any) {
				oldRows[x.(string)] = true
			}
			for _, x := range nv.([]any) {
				newRows[x.(string)] = true
				if !oldRows[x.(string)] {
					t.Errorf("libEntries: %s is not in the old model", x)
				}
			}
			var onlyOld []string
			for x := range oldRows {
				if !newRows[x] {
					onlyOld = append(onlyOld, x)
				}
			}
			slices.Sort(onlyOld)
			t.Logf("libEntries: the old model's rows jkd's has not (modules that do not declare them): %v", onlyOld)
			same++
			continue
		}
		if a, b := norm(k, ov), norm(k, nv); a != b {
			t.Errorf("%s differs:\n  old %s\n  new %s", k, a, b)
			continue
		}
		same++
	}
	for k := range now {
		if _, ok := old[k]; !ok {
			t.Errorf("%s: only in jkd's model", k)
		}
	}
	t.Logf("%d fields match the old model (libSources not compared)", same)
}

// TestJavaIdeIntellijGraph feeds both models (jkd's of javatrio, and the old jk's) to the IntelliJ
// plugin's own model code (clients/intellij in the jk tree: JkWireModel.parse, JkProjectGraph.build
// and JkSourceRoots, compiled here against an IntelliJ distribution) and compares the project
// structure the plugin would apply: modules, content roots, libraries, module and library
// dependencies with their scopes, SDKs. JK_E2E_INTELLIJ_HOME is an unpacked IntelliJ IDEA (the
// one jk's intellij battery unpacks under a jk home's state/tmp/unpacked); JK_E2E_INTELLIJ_PLUGIN
// the plugin's source tree (default ~/src/oss/jk-java/clients/intellij: the plugin stayed with the
// frozen Java-only jk and is not in this repository).
func TestJavaIdeIntellijGraph(t *testing.T) {
	ij := os.Getenv("JK_E2E_INTELLIJ_HOME")
	if ij == "" {
		t.Skip("set JK_E2E_INTELLIJ_HOME to an unpacked IntelliJ IDEA to run the plugin's model code")
	}
	plugin := os.Getenv("JK_E2E_INTELLIJ_PLUGIN")
	if plugin == "" {
		home, _ := os.UserHomeDir()
		plugin = filepath.Join(home, "src", "oss", "jk-java", "clients", "intellij")
	}
	if _, err := os.Stat(filepath.Join(plugin, "src", "main", "java", "cc", "jumpkick", "idea")); err != nil {
		t.Skipf("the IntelliJ plugin's source is not in this repository and %s holds none (a checkout of the frozen jk-java, or JK_E2E_INTELLIJ_PLUGIN): %v", plugin, err)
	}
	e := javaEnv(t)
	jdk := jdkHome()
	work := t.TempDir()
	src := filepath.Join(work, "src", "cc", "jumpkick", "idea")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"JkWireModel.java", "JkJson.java", "JkProjectGraph.java", "JkSourceRoots.java", "JkSystem.java"} {
		write(t, filepath.Join(src, f), read(t, filepath.Join(plugin, "src/main/java/cc/jumpkick/idea", f)))
	}
	write(t, filepath.Join(src, "GraphDump.java"), read(t, filepath.Join("testdata", "intellij", "GraphDump.java.txt")))
	jars := []string{filepath.Join(work, "out")}
	for _, g := range []string{"lib/*.jar", "lib/modules/*.jar", "plugins/java/lib/*.jar", "plugins/java/lib/modules/*.jar"} {
		m, _ := filepath.Glob(filepath.Join(ij, g))
		jars = append(jars, m...)
	}
	if len(jars) < 10 {
		t.Fatalf("%s holds no IntelliJ jars", ij)
	}
	cp := strings.Join(jars, string(os.PathListSeparator))
	files, _ := filepath.Glob(filepath.Join(src, "*.java"))
	javac := exec.Command(filepath.Join(jdk, "bin", "javac"), append([]string{"-nowarn", "-d", filepath.Join(work, "out"), "-cp", cp}, files...)...)
	if out, err := javac.CombinedOutput(); err != nil {
		t.Fatalf("javac the plugin's model code: %v\n%s", err, out)
	}
	dump := func(model, root string) string {
		f := filepath.Join(work, "model.json")
		write(t, f, model)
		cmd := exec.Command(filepath.Join(jdk, "bin", "java"), "-cp", cp, "cc.jumpkick.idea.GraphDump", f)
		var errb strings.Builder
		cmd.Stderr = &errb
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("the plugin's JkProjectGraph: %v\n%s", err, errb.String())
		}
		return strings.ReplaceAll(string(out), root, "@ROOT@")
	}

	dir := t.TempDir()
	copyTree(t, fixture(t, "javatrio"), dir)
	r := e.jk(dir, "ide", "--print-model", "--no-sources")
	if r.code != 0 {
		t.Fatalf("jk ide --print-model: %s", r)
	}
	now := dump(r.stdout, dir)
	// The old model's project, at its paths: the same sources under another root.
	oldDir := t.TempDir()
	copyTree(t, fixture(t, "javatrio"), oldDir)
	old := dump(strings.ReplaceAll(read(t, filepath.Join("testdata", "javatrio.old-ide-model.json")), "@ROOT@", oldDir), oldDir)
	oldLines, nowLines := strings.Split(strings.TrimSpace(old), "\n"), strings.Split(strings.TrimSpace(now), "\n")
	var onlyOld, onlyNew []string
	for _, l := range oldLines {
		if !slices.Contains(nowLines, l) {
			onlyOld = append(onlyOld, l)
		}
	}
	for _, l := range nowLines {
		if !slices.Contains(oldLines, l) {
			onlyNew = append(onlyNew, l)
		}
	}
	// The old jk's one workspace lock gives lombok to modules that do not declare it (see
	// TestJavaIdeMatchesOldModel); every other fact must be the same.
	for _, l := range onlyOld {
		if !strings.Contains(l, "lombok") || strings.HasPrefix(l, "libdep service") {
			t.Errorf("only in the old model's IntelliJ project: %s", l)
		}
	}
	for _, l := range onlyNew {
		t.Errorf("only in jkd's model's IntelliJ project: %s", l)
	}
	t.Logf("%d IntelliJ project facts from jkd's model, %d from the old one; only the old: %v", len(nowLines), len(oldLines), onlyOld)
}

// TestJavaIdeAfterTheHostIdledOut: a sync jkd answers from its plan cache leaves the restarted
// host knowing no member; jkd replays what it read before asking it for the model (and the
// deps family alike). It failed with "member … was not read" on jk's own tree. The deps family
// also widens to the siblings a pack names, as a build does.
func TestJavaIdeAfterTheHostIdledOut(t *testing.T) {
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_PACK_HOST_IDLE_MS=1500")
	dir := t.TempDir()
	copyTree(t, fixture(t, "javatrio"), dir)
	if r := e.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	// jk tree in a member whose sibling only its pack names (it said "lib is not in the plan").
	if r := e.jk(filepath.Join(dir, "service"), "tree"); r.code != 0 || !strings.Contains(r.stdout, "lombok") {
		t.Errorf("jk tree in service: %s", r)
	}
	for _, args := range [][]string{{"ide", "--print-model", "--no-sources"}, {"tree"}} {
		waitHostGone(t, e)
		if r := e.jk(dir, args...); r.code != 0 || !strings.Contains(r.stdout, "lib") {
			t.Errorf("jk %v after the host idled out: %s", args, r)
		}
	}
}

// fileURL is the file: URI of an absolute path (file:///C:/... on Windows).
func fileURL(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}
