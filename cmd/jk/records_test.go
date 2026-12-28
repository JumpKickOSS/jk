package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/schema"
)

// The client's own -O jsonl records, and the schema published for them
// (protocol/schema/client-output.schema.json). The schema is written from the Go types below:
//
//	go test ./cmd/jk -run TestClientOutputSchema -update-client-output
//
// Every line a test of cmd/jk or e2e reads is validated against it (validate.Line), so a record
// that says something else than its entry here fails there.
var updateClientOutput = flag.Bool("update-client-output", false, "rewrite protocol/schema/client-output.schema.json from the client's records")

const clientOutputFile = "client-output.schema.json"

// record is one type of line: what it says, and a value of the type that is encoded. open: the
// fields are an MCP tool's answer, which this schema does not name.
type record struct {
	doc  string
	v    any
	open bool
	need []string // the fields always there, when they are not the ones the type always writes
}

// Records written field by field (Printer.Emit), as the structs they are.
type (
	textRecord struct {
		Text string `json:"text"`
	}
	chipRecord struct {
		Title   string `json:"title"`
		Message string `json:"message"`
	}
	messageRecord struct {
		Stream string `json:"stream"`
		Text   string `json:"text"`
	}
	diagRecord struct {
		Diagnostic protocol.Diagnostic `json:"diagnostic"`
	}
	usedTotal struct {
		Home         string                `json:"home"`
		Bytes        int64                 `json:"bytes"`
		Cache        protocol.CacheAccount `json:"cache"`
		JournalBytes int64                 `json:"journalBytes"`
	}
	taskRecord struct {
		Member string `json:"member"`
		Step   string `json:"step"`
		Kind   string `json:"kind"`
		Stage  string `json:"stage"`
		Label  string `json:"label"`
		Status string `json:"status"`
	}
	graphAnswer struct {
		Coverage     protocol.GraphCoverage `json:"coverage"`
		Complete     bool                   `json:"complete"`
		Completeness string                 `json:"completeness"`
		Note         string                 `json:"note,omitempty"`
		protocol.GraphAnswerTier
	}
	codeTool struct{}
)

var records = map[string]record{
	// What the console says (internal/tui, Console.Machine).
	"error":      {doc: "The verb failed: why, whole, with its remedy.", v: chipRecord{}},
	"warning":    {doc: "Something the person must act on.", v: chipRecord{}},
	"hint":       {doc: "A note beside the answer.", v: textRecord{}},
	"message":    {doc: "A line of the verb's answer that has no record of its own.", v: messageRecord{}},
	"diagnostic": {doc: "A diagnostic of a verb that runs no job. A job's is its diagnostic event, which has job and seq.", v: diagRecord{}},
	"download": {doc: "A fetch that ended: phase done with dir, or failed with error.", v: struct {
		ID     string `json:"id"`
		Title  string `json:"title"`
		Phase  string `json:"phase"`
		Bytes  int64  `json:"bytes"`
		From   string `json:"from,omitempty"`
		TookMs int64  `json:"tookMs,omitempty"`
		Dir    string `json:"dir,omitempty"`
		Error  string `json:"error,omitempty"`
	}{}},
	"slowest-tests": {doc: "A run's slowest containers and cases, before its job-finished, when one took a second or more.", v: tui.Slowest{}},
	"job-finished": {doc: "The end of a job that never began (the daemon refused it, or went away): job is 0, and outcome.error says why. A job's own is its job-finished event.", v: struct {
		Job     int64 `json:"job"`
		Seq     int64 `json:"seq"`
		Outcome struct {
			Job      int64                 `json:"job"`
			Status   protocol.JobStatus    `json:"status"`
			ExitCode int                   `json:"exitCode"`
			Error    *protocol.ErrorObject `json:"error,omitempty"`
		} `json:"outcome"`
	}{}},
	// The daemon.
	"daemon-status": {doc: "jk status: the daemon's status, or running false and what is known without one.", v: statusRow{}, need: []string{"running"}},
	"daemon-service": {doc: "jk daemon install and uninstall.", v: struct {
		Installed bool   `json:"installed"`
		Removed   bool   `json:"removed,omitempty"`
		Manager   string `json:"manager"`
		Name      string `json:"name"`
		File      string `json:"file"`
		Exe       string `json:"exe,omitempty"`
		Home      string `json:"home,omitempty"`
	}{}},
	"job":    {doc: "jk jobs: a job the daemon holds.", v: protocol.JobSummary{}},
	"run":    {doc: "jk jobs: a finished run.", v: protocol.RunSummary{}},
	"cancel": {doc: "jk cancel's answer.", v: protocol.CancelResult{}},
	"web": {doc: "jk web: the dashboard's address; the signed address and the token only with -T.", v: struct {
		URL       string `json:"url"`
		SignedURL string `json:"signedUrl,omitempty"`
		Token     string `json:"token,omitempty"`
	}{}},
	// Groups of workspaces.
	"group-skip": {doc: "A member of a group root left out of the run.", v: struct {
		Member     string `json:"member"`
		Reason     string `json:"reason"`
		IncludedBy string `json:"includedBy"`
	}{}},
	"group-member": {doc: "The lines that follow are this member's.", v: struct {
		Verb   string `json:"verb"`
		Member string `json:"member"`
		Dir    string `json:"dir"`
	}{}},
	"group-finish": {doc: "A group's run settled.", v: struct {
		Verb        string            `json:"verb"`
		Success     bool              `json:"success"`
		ExitCode    int               `json:"exitCode"`
		OK          []string          `json:"ok"`
		Failed      []string          `json:"failed"`
		Interrupted []string          `json:"interrupted"`
		Skipped     map[string]string `json:"skipped"`
		DurationMs  int64             `json:"durationMs"`
	}{}},
	// Runs: the journal, the plan, what a change reaches.
	"history-entry":  {doc: "jk history: one run.", v: protocol.RunSummary{}},
	"history-record": {doc: "jk history show: a run's whole record.", v: protocol.RunRecord{}},
	"slowest":        {doc: "jk slowest: a test by its median wall.", v: protocol.SlowTest{}},
	"slowest-step":   {doc: "jk slowest --steps: a step by its median wall.", v: protocol.SlowStep{}},
	"flaky":          {doc: "jk flaky: a flaky or quarantined test.", v: flakyRow{}},
	"flaky-issue":    {doc: "jk flaky issue: the entry as it is now.", v: protocol.QuarantinedTest{}},
	"flaky-released": {doc: "jk flaky release: the entry that was released.", v: protocol.QuarantinedTest{}},
	"explain-step":   {doc: "jk explain: one step and why it ran, or did not.", v: protocol.ExplainedRun{}},
	"explain": {doc: "jk explain: the run the steps are of.", v: struct {
		Build  int64          `json:"build"`
		Verb   string         `json:"verb"`
		Counts map[string]int `json:"counts"`
		Note   string         `json:"note"`
	}{}},
	"affected": {doc: "jk selective resolve: what a change reaches.", v: protocol.AffectedResult{}},
	"task":     {doc: "jk tasks: a step of the last run's plan.", v: taskRecord{}},
	"task-inspect": {doc: "jk tasks inspect: one step, its last run and why it ran.", v: struct {
		taskRecord
		DurationMs int64  `json:"durationMs"`
		Build      int64  `json:"build"`
		Why        string `json:"why"`
	}{}},
	"stats-project": {doc: "jk stats: one project's runs.", v: projectStats{}},
	"stats":         {doc: "jk stats: every project's runs together.", v: projectStats{}},
	"verify-output": {doc: "jk verify: one output, as it was and as it was built again.", v: verifyRow{}},
	"verify": {doc: "jk verify's answer.", v: struct {
		Build      int64 `json:"build"`
		Compared   int   `json:"compared"`
		Mismatches int   `json:"mismatches"`
		// NotCompared are the package steps only one of the two runs had.
		NotCompared []string `json:"notCompared"`
	}{}},
	// The project.
	"new": {doc: "jk new: what it wrote, and the agents it wired.", v: struct {
		protocol.NewProjectResult
		Agents *protocol.AgentsSetupResult `json:"agents,omitempty"`
	}{}},
	"import": {doc: "jk import: what it wrote and could not map, and the agents it wired.", v: struct {
		protocol.ImportResult
		Agents *protocol.AgentsSetupResult `json:"agents,omitempty"`
	}{}},
	"templates": {doc: "jk template list.", v: protocol.TemplatesResult{}},
	"lint":      {doc: "jk template lint.", v: protocol.TemplateLintResult{}},
	"export":    {doc: "jk export.", v: protocol.ExportResult{}},
	"ide": {doc: "jk ide: the model, and the BSP connection file.", v: struct {
		protocol.IdeModelResult
		Bsp string `json:"bsp"`
	}{}},
	"sync":    {doc: "jk sync.", v: protocol.SyncResult{}},
	"clean":   {doc: "jk clean.", v: protocol.CleanResult{}},
	"release": {doc: "jk release: what it does, or did.", v: releasePlan{}},
	"form-release": {doc: "The jk release a project's form chose.", v: struct {
		File                   string `json:"file"`
		Form                   int    `json:"form"`
		Version                string `json:"version"`
		Installed              string `json:"installed"`
		Fetched                bool   `json:"fetched"`
		WithdrawalsCheckedNow  bool   `json:"withdrawalsCheckedNow"`
		WithdrawalsLastChecked string `json:"withdrawalsLastChecked"`
	}{}},
	"form-update": {doc: "jk updated itself for a project's form.", v: struct {
		File string `json:"file"`
		Form int    `json:"form"`
		From string `json:"from"`
		To   string `json:"to"`
	}{}},
	// Dependencies.
	"deps-member": {doc: "jk deps and jk why: one member's answer.", v: protocol.MemberDeps{}},
	"deps-update": {doc: "jk outdated: a dependency with a newer version.", v: struct {
		Member string `json:"member"`
		protocol.DepUpdate
	}{}},
	"deps-edit": {doc: "jk add, remove and update.", v: protocol.DepsEditResult{}},
	// Agents and logins.
	"agents": {doc: "jk agents: the wiring written or removed.", v: protocol.AgentsSetupResult{}},
	"skill":  {doc: "jk skill: a topic's text.", v: protocol.AgentsSkillResult{}},
	"auth": {doc: "jk auth: a forge's token stored, removed, or where it comes from. Never the token.", v: struct {
		Action   string  `json:"action,omitempty"`
		Provider string  `json:"provider"`
		Host     *string `json:"host"`
		Replaced bool    `json:"replaced,omitempty"`
		Removed  bool    `json:"removed,omitempty"`
		Source   string  `json:"source,omitempty"`
		Problem  string  `json:"problem,omitempty"`
	}{}},
	"login": {doc: "A repository's or host's stored login. Never the secret.", v: creds.Stored{}},
	"logout": {doc: "jk repo logout.", v: struct {
		Name    string `json:"name"`
		Removed bool   `json:"removed"`
	}{}},
	"trust": {doc: "jk trust: a source prefix or plugin trusted, or no longer.", v: struct {
		Action  string `json:"action,omitempty"`
		Kind    string `json:"kind"`
		Value   string `json:"value"`
		Changed bool   `json:"changed,omitempty"`
	}{}},
	// This machine and jk itself.
	"config": {doc: "jk config: a setting, its value and where it is set.", v: configRow{}},
	"config-error": {doc: "A configuration file that was not read.", v: struct {
		Error string `json:"error"`
	}{}},
	"env":                 {doc: "jk env: a variable; a secret's value is a mask.", v: envRow{}},
	"doctor-check":        {doc: "jk doctor: one check.", v: doctorCheck{}},
	"cache-usage":         {doc: "jk cache: one part of the cache.", v: protocol.StoragePart{}},
	"cache-usage-total":   {doc: "jk cache: the parts' total, and the cache against its limit.", v: usedTotal{}},
	"storage-usage":       {doc: "jk storage: one part of the jk home.", v: protocol.StoragePart{}},
	"storage-usage-total": {doc: "jk storage: the parts' total, and the cache against its limit.", v: usedTotal{}},
	"cache-clean":         {doc: "jk cache clean.", v: protocol.StorageCleanResult{}},
	"cache-nuke": {doc: "jk cache nuke.", v: struct {
		Dir    string `json:"dir"`
		Files  int    `json:"files"`
		Bytes  int64  `json:"bytes"`
		DryRun bool   `json:"dryRun,omitempty"`
	}{}},
	"version-removed": {doc: "jk cache clean: an installed jk version removed.", v: struct {
		Version string `json:"version"`
		Why     string `json:"why"`
		DryRun  bool   `json:"dryRun"`
	}{}},
	"toolchain":         {doc: "jk toolchain: an installed one.", v: protocol.ToolchainInstall{}},
	"toolchain-refused": {doc: "jk toolchain: a home a variable names that is no install.", v: protocol.ToolchainRefused{}},
	"toolchain-pin":     {doc: "jk toolchain: a pin of the project's lock.", v: protocol.ToolchainPinRow{}},
	"toolchain-note":    {doc: "jk toolchain: a note beside the answer.", v: textRecord{}},
	"tool": {doc: "jk tool: an installed one (list, install), or its name and removed (uninstall).", v: struct {
		Name        string            `json:"name"`
		Spec        string            `json:"spec,omitempty"`
		Pack        string            `json:"pack,omitempty"`
		Identity    string            `json:"identity,omitempty"`
		Argv        []string          `json:"argv,omitempty"`
		Env         map[string]string `json:"env,omitempty"`
		EnvDefault  map[string]string `json:"envDefault,omitempty"`
		ArgvDefault []string          `json:"argvDefault,omitempty"`
		Launcher    string            `json:"launcher,omitempty"`
		Removed     bool              `json:"removed,omitempty"`
	}{}},
	"pack": {doc: "jk pack list.", v: struct {
		Pack  string `json:"pack"`
		Dir   string `json:"dir"`
		State string `json:"state"`
	}{}},
	"pack-install": {doc: "jk pack install.", v: struct {
		Pack    string `json:"pack"`
		Version string `json:"version"`
		Dir     string `json:"dir"`
	}{}},
	"self": {doc: "jk self status.", v: struct {
		Version         string `json:"version"`
		Form            int    `json:"form"`
		Current         string `json:"current"`
		Previous        string `json:"previous"`
		Rollback        string `json:"rollback"`
		RollbackRefused string `json:"rollbackRefused"`
		Staged          string `json:"staged"`
		AutoUpdate      string `json:"autoUpdate"`
		DaemonUpdates   string `json:"daemonUpdates"`
		LastCheck       *struct {
			At  int64  `json:"at"`
			OK  bool   `json:"ok"`
			Why string `json:"why"`
		} `json:"lastCheck"`
		Refused []struct {
			Version string `json:"version"`
			At      int64  `json:"at"`
			Why     string `json:"why"`
		} `json:"refused"`
		Versions []struct {
			Version   string `json:"version"`
			Form      int    `json:"form,omitempty"`
			LastUsed  int64  `json:"lastUsed,omitempty"`
			Selected  int64  `json:"selected,omitempty"`
			Keep      string `json:"keep,omitempty"`
			RemovedBy string `json:"removedBy,omitempty"`
		} `json:"versions"`
		Executable string `json:"executable"`
		Home       string `json:"home"`
	}{}},
	"self-check": {doc: "jk self update --check.", v: struct {
		Installed string `json:"installed"`
		Latest    string `json:"latest"`
		Newer     bool   `json:"newer"`
	}{}},
	"self-update":   {doc: "jk self update.", v: selfMoved{}},
	"self-rollback": {doc: "jk self rollback.", v: selfMoved{}},
	"self-updated":  {doc: "jk updated itself before this command.", v: fromTo{}},
	// The code graph.
	"graph-site": {doc: "jk code usages: one use.", v: protocol.GraphSite{}},
	"graph-usages": {doc: "jk code usages' answer, after its sites.", v: struct {
		Query        string                 `json:"query"`
		Targets      []protocol.GraphSymbol `json:"targets,omitempty"`
		Implements   []protocol.GraphSymbol `json:"implements,omitempty"`
		Sites        int                    `json:"sites"`
		Tally        protocol.GraphTally    `json:"tally"`
		Coverage     protocol.GraphCoverage `json:"coverage"`
		Complete     bool                   `json:"complete"`
		Completeness string                 `json:"completeness,omitempty"`
		Note         string                 `json:"note,omitempty"`
		protocol.GraphAnswerTier
	}{}},
	"graph-decl":   {doc: "jk code find: a declaration.", v: protocol.GraphSymbol{}},
	"graph-anchor": {doc: "jk code find and outline: an anchor.", v: protocol.GraphSymbol{}},
	"graph-find": {doc: "jk code find's answer, after its rows.", v: struct {
		Pattern string `json:"pattern"`
		Decls   int    `json:"decls"`
		Anchors int    `json:"anchors"`
		graphAnswer
	}{}},
	"graph-outline-row": {doc: "jk code outline: a declaration.", v: protocol.GraphOutlineRow{}},
	"graph-outline": {doc: "jk code outline's answer, after its rows.", v: struct {
		File  string `json:"file"`
		Found bool   `json:"found"`
		Rows  int    `json:"rows"`
		graphAnswer
	}{}},
	"graph-dependent": {doc: "jk code impact: what the change reaches.", v: protocol.GraphDependent{}},
	"graph-impact": {doc: "jk code impact's answer, after its rows.", v: struct {
		Seeds      []protocol.GraphSymbol `json:"seeds"`
		Dependents int                    `json:"dependents"`
		Cut        bool                   `json:"cut"`
		Tally      protocol.GraphTally    `json:"tally"`
		graphAnswer
	}{}},
	"graph-status": {doc: "jk code status.", v: protocol.GraphStatusResult{}},
	// The refactorings and questions only an MCP tool answers: its structured answer as it is, or
	// its text and isError when it has none.
	"code-usages":            {doc: "jk code usages with a flag only the tool takes.", v: codeTool{}, open: true},
	"code-find":              {doc: "jk code find with a filter only the tool takes.", v: codeTool{}, open: true},
	"code-read":              {doc: "jk code read.", v: codeTool{}, open: true},
	"code-query":             {doc: "jk code query.", v: codeTool{}, open: true},
	"code-rename":            {doc: "jk code rename.", v: codeTool{}, open: true},
	"code-delete":            {doc: "jk code delete.", v: codeTool{}, open: true},
	"code-move":              {doc: "jk code move.", v: codeTool{}, open: true},
	"code-pull-up":           {doc: "jk code pull-up.", v: codeTool{}, open: true},
	"code-signature":         {doc: "jk code signature.", v: codeTool{}, open: true},
	"code-extract-interface": {doc: "jk code extract-interface.", v: codeTool{}, open: true},
}

type fromTo struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// selfMoved is fromTo with the installed service that runs the version moved to, "" for none.
type selfMoved struct {
	fromTo
	Service string `json:"service"`
}

// The published schema is what the types say.
func TestClientOutputSchema(t *testing.T) {
	w := newSchemaWriter(t)
	defs := map[string]any{}
	lines := []any{map[string]any{"$ref": "#/$defs/JobEventLine"}}
	names := make([]string, 0, len(records))
	for typ := range records {
		names = append(names, typ)
	}
	slices.Sort(names)
	for _, typ := range names {
		r := records[typ]
		def := w.object(reflect.TypeOf(r.v))
		props := def["properties"].(map[string]any)
		props["schema"] = map[string]any{"const": output.Schema}
		props["ts"] = map[string]any{"type": "integer", "description": "When the line was written, in epoch milliseconds."}
		props["type"] = map[string]any{"const": typ}
		req, _ := def["required"].([]string)
		if r.need != nil {
			req = r.need
		}
		def["required"] = append([]string{"schema", "ts", "type"}, req...)
		def["description"] = r.doc
		if r.open {
			delete(def, "additionalProperties")
		}
		defs[typ] = def
		lines = append(lines, map[string]any{"$ref": "#/$defs/" + typ})
	}
	defs["JobEventLine"] = map[string]any{
		"description": "A line of a job: its event (client-events.schema.json, JobEvent) with schema and ts beside its own fields. Its seq and job tell it from a record of the client's own.",
		"type":        "object",
		"properties": map[string]any{"schema": map[string]any{"const": output.Schema}, "ts": map[string]any{"type": "integer"},
			"type": map[string]any{"type": "string"}, "seq": map[string]any{"type": "integer"}},
		"required": []string{"schema", "ts", "type", "seq"},
	}
	doc := map[string]any{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"$id":     schema.Base + clientOutputFile,
		"title":   "jk -O jsonl: the lines a client prints",
		"description": "Each line of `jk -O jsonl` is one JSON object with schema, ts and type first. A line of a job is the job's event as the daemon sent it (JobEventLine); every other line is a record of the client's own, defined here under its type. " +
			"Written from the client's Go types by cmd/jk's TestClientOutputSchema (-update-client-output); not a message of the protocol. A reader skips a type it does not know.",
		"anyOf": lines,
		"$defs": defs,
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("..", "..", "protocol", "schema", clientOutputFile)
	if *updateClientOutput {
		if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Skipf("wrote %s: read its diff", path)
	}
	have, err := fs.ReadFile(schema.FS(), clientOutputFile)
	if err != nil || !bytes.Equal(bytes.ReplaceAll(have, []byte("\r\n"), []byte("\n")), b.Bytes()) {
		t.Errorf("%s is not what the client's records say (%v): go test ./cmd/jk -run TestClientOutputSchema -update-client-output, and read the diff", clientOutputFile, err)
	}
}

// schemaWriter turns Go types into JSON Schema, naming what the protocol's schemas define.
type schemaWriter struct {
	t    *testing.T
	docs map[string]map[string]any // schema file → its $defs
}

func newSchemaWriter(t *testing.T) *schemaWriter {
	w := &schemaWriter{t: t, docs: map[string]map[string]any{}}
	for _, f := range schema.Files() {
		b, err := fs.ReadFile(schema.FS(), f)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Defs map[string]any `json:"$defs"`
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		if f != clientOutputFile {
			w.docs[f] = doc.Defs
		}
	}
	return w
}

// def is the reference to the protocol's definition of t, or "".
func (w *schemaWriter) def(t reflect.Type) string {
	if t.PkgPath() != reflect.TypeOf(protocol.Diagnostic{}).PkgPath() {
		return ""
	}
	for _, f := range schema.Files() {
		if _, ok := w.docs[f][t.Name()]; ok {
			return f + "#/$defs/" + t.Name()
		}
	}
	return ""
}

// property is the reference to the protocol's own words for field name of t, or "".
func (w *schemaWriter) property(t reflect.Type, name string) string {
	ref := w.def(t)
	if ref == "" {
		return ""
	}
	f, _, _ := strings.Cut(ref, "#")
	d, _ := w.docs[f][t.Name()].(map[string]any)
	props, _ := d["properties"].(map[string]any)
	if _, ok := props[name]; !ok {
		return ""
	}
	return ref + "/properties/" + name
}

func (w *schemaWriter) object(t reflect.Type) map[string]any {
	props, req := map[string]any{}, []string{}
	w.fields(t, t, props, &req)
	out := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(req) > 0 {
		out["required"] = req
	}
	return out
}

// fields adds t's fields to props; outer is the struct whose schema holds an embedded one's.
func (w *schemaWriter) fields(outer, t reflect.Type, props map[string]any, req *[]string) {
	for i := range t.NumField() {
		f := t.Field(i)
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.Anonymous && name == "" {
			in := f.Type
			o := outer
			if w.def(in) != "" {
				o = in
			}
			w.fields(o, in, props, req)
			continue
		}
		if name == "-" || !f.IsExported() {
			continue
		}
		if name == "" {
			w.t.Fatalf("%s.%s has no json name", t, f.Name)
		}
		optional := slices.Contains(strings.Split(opts, ","), "omitempty") || slices.Contains(strings.Split(opts, ","), "omitzero")
		if !optional {
			*req = append(*req, name)
		}
		switch ref := w.property(outer, name); {
		case ref != "":
			props[name] = map[string]any{"$ref": ref}
		default:
			props[name] = w.value(f.Type, !optional)
		}
	}
}

// value is the schema of a value of t; null says a nil one is written as null.
func (w *schemaWriter) value(t reflect.Type, null bool) map[string]any {
	if ref := w.def(t); ref != "" {
		return map[string]any{"$ref": ref}
	}
	if t == reflect.TypeOf(json.RawMessage(nil)) {
		return map[string]any{} // another program's, as it came
	}
	orNull := func(m map[string]any) map[string]any {
		if null {
			return map[string]any{"anyOf": []any{m, map[string]any{"type": "null"}}}
		}
		return m
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int32, reflect.Int64:
		return map[string]any{"type": "integer"}
	case reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Pointer:
		return orNull(w.value(t.Elem(), false))
	case reflect.Slice:
		return orNull(map[string]any{"type": "array", "items": w.value(t.Elem(), false)})
	case reflect.Map:
		return orNull(map[string]any{"type": "object", "additionalProperties": w.value(t.Elem(), false)})
	case reflect.Struct:
		return w.object(t)
	}
	w.t.Fatalf("no schema for a %s", t)
	return nil
}

// TestEveryRecordHasASchema fails when cmd/jk or the renderers print a type of line that no entry
// of records describes, or an entry that nothing prints.
func TestEveryRecordHasASchema(t *testing.T) {
	printed := map[string]bool{ // built from parts, where a literal does not name them
		"job-finished": true, // the renderer's, by the event's constant
		"flaky-issue":  true, "flaky-released": true, "cache-usage": true, "cache-usage-total": true, "storage-usage": true, "storage-usage-total": true,
	}
	for typ, r := range records {
		if r.open {
			printed[typ] = true
		}
	}
	files, _ := filepath.Glob("*.go")
	more, _ := filepath.Glob(filepath.Join("..", "..", "internal", "tui", "*.go"))
	for _, f := range append(files, more...) {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Emit" && sel.Sel.Name != "EmitObject" && sel.Sel.Name != "EmitRaw" {
				return true
			}
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				typ, _ := strconv.Unquote(lit.Value)
				printed[typ] = true
				if _, ok := records[typ]; !ok {
					t.Errorf("%s prints a %q line that no schema describes: add it to records (records_test.go) and rewrite %s", f, typ, clientOutputFile)
				}
			}
			return true
		})
	}
	for typ := range records {
		if !printed[typ] {
			t.Errorf("records describes %q, which nothing prints", typ)
		}
	}
}
