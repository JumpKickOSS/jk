package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol/validate"
)

// sharedValidator is the package's one validator: loading every schema is the costly part, and a
// Validator only memoizes what it compiled.
var sharedValidator = sync.OnceValues(validate.New)

func newValidator(t *testing.T) *validate.Validator {
	t.Helper()
	v, err := sharedValidator()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func loadSchemaDocs(t *testing.T) map[string]map[string]any {
	t.Helper()
	docs := map[string]map[string]any{}
	for _, name := range SchemaFiles() {
		b, err := fs.ReadFile(SchemaFS(), name)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		docs[name] = doc
	}
	return docs
}

func TestSchemasCompile(t *testing.T) {
	v := newValidator(t)
	docs := loadSchemaDocs(t)
	if len(docs) < 10 {
		t.Fatalf("only %d schema files", len(docs))
	}
	for name, doc := range docs {
		if doc["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
			t.Errorf("%s: $schema is %v", name, doc["$schema"])
		}
		if doc["$id"] != SchemaBase+name {
			t.Errorf("%s: $id is %v", name, doc["$id"])
		}
		if _, err := v.Schema(name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		defs, _ := doc["$defs"].(map[string]any)
		for d := range defs {
			if _, err := v.Schema(name + "#/$defs/" + d); err != nil {
				t.Errorf("%s#/$defs/%s: %v", name, d, err)
			}
		}
	}
}

var methodName = regexp.MustCompile(`^(\$/)?[a-z][A-Za-z0-9]*(/[a-z][A-Za-z0-9]*)*$`)

func TestMethodRegistry(t *testing.T) {
	v := newValidator(t)
	seen := map[string]bool{}
	for _, m := range Methods {
		key := string(m.Contract) + " " + m.Name
		if seen[key] {
			t.Errorf("%s registered twice", key)
		}
		seen[key] = true
		if !methodName.MatchString(m.Name) {
			t.Errorf("%s: bad method name", key)
		}
		if len(m.From) == 0 || m.Summary == "" || m.NewParams == nil {
			t.Errorf("%s: incomplete", key)
		}
		if _, err := v.Schema(m.Params); err != nil {
			t.Errorf("%s params: %v", key, err)
		}
		if m.Notification != (m.Result == "") || m.Notification != (m.NewResult == nil) {
			t.Errorf("%s: notification %v but result %q", key, m.Notification, m.Result)
		}
		if m.Result != "" {
			if _, err := v.Schema(m.Result); err != nil {
				t.Errorf("%s result: %v", key, err)
			}
		}
		for _, p := range m.From {
			if p != PartyJkd && p != m.Contract.Peer(PartyJkd) {
				t.Errorf("%s: sender %s is not on this contract", key, p)
			}
		}
	}
	for _, c := range []Contract{ContractClient, ContractPack, ContractWorker} {
		if _, ok := Lookup(c, "$/cancel"); !ok {
			t.Errorf("%s has no $/cancel", c)
		}
	}
}

// jsonEqual compares two JSON texts as values.
func jsonEqual(t *testing.T, a, b []byte) bool {
	t.Helper()
	var va, vb any
	if err := json.Unmarshal(a, &va); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &vb); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(va, vb)
}

func checkExample(t *testing.T, v *validate.Validator, what, ref string, value any, fresh func() any) {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Errorf("%s: marshal: %v", what, err)
		return
	}
	if err := v.ValidateJSON(ref, b); err != nil {
		t.Errorf("%s does not satisfy %s:\n%s\n%v", what, ref, b, err)
		return
	}
	if fresh == nil {
		return
	}
	back := fresh()
	if err := json.Unmarshal(b, back); err != nil {
		t.Errorf("%s: unmarshal into %T: %v", what, back, err)
		return
	}
	again, err := json.Marshal(back)
	if err != nil {
		t.Errorf("%s: re-marshal: %v", what, err)
		return
	}
	if !jsonEqual(t, b, again) {
		t.Errorf("%s does not round-trip through %T:\n%s\n%s", what, back, b, again)
	}
}

func TestEveryMethodExampleSatisfiesItsSchema(t *testing.T) {
	v := newValidator(t)
	for _, m := range Methods {
		ps := exampleParams[m.Name]
		if m.Name == MethodJobEvent {
			for i, e := range exampleEvents {
				ps = append(ps, Stamp(e, 7, int64(i+1)))
			}
		}
		if len(ps) == 0 {
			t.Errorf("%s: no params example", m.Name)
		}
		for i, p := range ps {
			if reflect.TypeOf(p) != reflect.TypeOf(m.NewParams()) && m.Name != MethodJobEvent {
				t.Errorf("%s params example %d is %T, registry says %T", m.Name, i, p, m.NewParams())
			}
			checkExample(t, v, m.Name+" params", m.Params, p, m.NewParams)
		}
		if m.Notification {
			continue
		}
		rs := exampleResults[m.Name]
		if len(rs) == 0 {
			t.Errorf("%s: no result example", m.Name)
		}
		for i, r := range rs {
			if reflect.TypeOf(r) != reflect.TypeOf(m.NewResult()) {
				t.Errorf("%s result example %d is %T, registry says %T", m.Name, i, r, m.NewResult())
			}
			checkExample(t, v, m.Name+" result", m.Result, r, m.NewResult)
		}
	}
}

func TestEveryJobEventSatisfiesItsSchema(t *testing.T) {
	v := newValidator(t)
	covered := map[string]bool{}
	for i, e := range exampleEvents {
		Stamp(e, 7, int64(i+1))
		e.Header().T = int64(i * 10)
		typ := e.EventType()
		covered[typ] = true
		name := reflect.TypeOf(e).Elem().Name()
		checkExample(t, v, typ, def(sEvents, name), e, func() any { return NewJobEvent(typ) })
		checkExample(t, v, typ+" as job/event", def(sEvents, "JobEvent"), e, nil)
		b, _ := json.Marshal(e)
		got, err := DecodeJobEvent(b)
		if err != nil {
			t.Errorf("%s: %v", typ, err)
			continue
		}
		if reflect.TypeOf(got) != reflect.TypeOf(e) {
			t.Errorf("%s decodes to %T", typ, got)
		}
	}
	for _, typ := range JobEventTypes() {
		if !covered[typ] {
			t.Errorf("event %s has no example", typ)
		}
	}
	// The schema's union and the Go registry name the same types.
	docs := loadSchemaDocs(t)
	defs := docs[sEvents]["$defs"].(map[string]any)
	union := defs["JobEvent"].(map[string]any)["oneOf"].([]any)
	if len(union) != len(JobEventTypes()) {
		t.Errorf("schema union has %d events, Go has %d", len(union), len(JobEventTypes()))
	}
}

func TestUnknownJobEventIsKept(t *testing.T) {
	in := []byte(`{"job":3,"seq":9,"type":"rocket-launched","altitudeM":1200}`)
	e, err := DecodeJobEvent(in)
	if err != nil {
		t.Fatal(err)
	}
	u, ok := e.(*UnknownEvent)
	if !ok || u.Job != 3 || u.Seq != 9 || u.EventType() != "rocket-launched" {
		t.Fatalf("got %#v", e)
	}
	out, _ := json.Marshal(u)
	if !bytes.Equal(out, in) {
		t.Fatalf("re-marshal = %s", out)
	}
	for _, bad := range []string{`{"job":1}`, `not json`} {
		if _, err := DecodeJobEvent([]byte(bad)); err == nil {
			t.Errorf("%s: want error", bad)
		}
	}
}

// TestNamesInputIsValid: a names input takes a path and drops what its exclude patterns match.
func TestNamesInputIsValid(t *testing.T) {
	v := newValidator(t)
	in := `{"role":"names","path":".","names":true,"exclude":["**/target/**"]}`
	if err := v.ValidateJSON(def(sPlan, "Input"), []byte(in)); err != nil {
		t.Errorf("refused %s: %v", in, err)
	}
}

// A selection's action carries the action of its whole suite.
func TestTestsWholeIsValid(t *testing.T) {
	v := newValidator(t)
	whole := `{"id":"m:t:test","member":"m","kind":"t:test","key":{"version":"1"},"run":{"exec":{"argv":["x"]}},"tests":{"results":"neutral"}}`
	sel := `{"id":"m:t:test","member":"m","kind":"t:test","key":{"version":"1"},"run":{"exec":{"argv":["x","-run","A"]}},"tests":{"results":"neutral","whole":` + whole + `}}`
	if err := v.ValidateJSON(def(sPlan, "Action"), []byte(sel)); err != nil {
		t.Errorf("refused %s: %v", sel, err)
	}
}

func TestInvalidInstancesAreRefused(t *testing.T) {
	v := newValidator(t)
	tests := []struct {
		name, ref, json string
	}{
		{"unknown field", def(sJob, "ControlParams"), `{"job":1,"jid":1}`},
		{"java at top level", def(sJob, "BuildRequest"), `{"jdksDir":"/opt"}`},
		{"bad toolchain token", def(sPlan, "Action"), `{"id":"a","member":"app","kind":"java:compile","toolchain":"jdk-25","key":{"version":"1"},"run":{"exec":{"argv":["x"]}}}`},
		{"step kind without namespace", def(sEvents, "StepStarted"), `{"job":1,"seq":1,"type":"step-started","member":"app","step":"c","kind":"compile"}`},
		{"empty member", def(sEvents, "MemberStarted"), `{"job":1,"seq":1,"type":"member-started","member":""}`},
		{"input with two sources", def(sPlan, "Input"), `{"role":"source","path":"a","glob":"*.java"}`},
		{"exclude without glob or names", def(sPlan, "Input"), `{"role":"source","path":"a","exclude":["b"]}`},
		{"names without path", def(sPlan, "Input"), `{"role":"names","glob":"*","names":true}`},
		{"names and tree", def(sPlan, "Input"), `{"role":"names","path":".","names":true,"tree":true}`},
		{"tests.whole not an action", def(sPlan, "TestReporting"), `{"results":"neutral","whole":{"id":"a"}}`},
		{"run with both", def(sPlan, "Run"), `{"worker":{"pool":"p","spec":{}},"exec":{"argv":["x"]}}`},
		{"cancel by nothing", def(sJob, "CancelParams"), `{}`},
		{"env ask both", def(sPrompt, "EnvAskParams"), `{"job":1,"names":["A"],"what":"all"}`},
		{"test without container", def("common.schema.json", "TestId"), `{"container":[],"case":"x"}`},
		{"response with both", def(sEnv, "Response"), `{"jsonrpc":"2.0","id":1,"result":1,"error":{"code":-32603,"message":"x"}}`},
		{"unknown error code", def(sEnv, "Error"), `{"code":-31000,"message":"x"}`},
		{"job event mismatched type", def(sEvents, "JobEvent"), `{"job":1,"seq":1,"type":"step-started","text":"x"}`},
		{"worker event bad", def(sWorker, "WorkerEvent"), `{"exec":"e","type":"label"}`},
		{"select both", def(sTool, "SelectResult"), `{"toolchain":"toolchain:jdk:x","home":"/a","download":{"url":"u","digest":"sha256:0123456789abcdef","archive":"zip"}}`},
		{"download unverifiable", def(sTool, "Download"), `{"url":"u","archive":"tar"}`},
		{"download signature without checksum file", def(sTool, "Download"), `{"url":"u","digest":"sha256:0123456789abcdef","archive":"zip","signature":{"alg":"ed25519","url":"s","publicKey":"k"}}`},
		{"signature not ed25519", def(sTool, "Signature"), `{"alg":"rsa","url":"s","publicKey":"k"}`},
		{"pin digest not hex", def(sTool, "ToolchainPin"), `{"kind":"go","identity":"1.27.3-linux-amd64","version":"1.27.3","sha256":{"linux-amd64":"xyz"}}`},
		{"pin identity with separator", def(sTool, "ToolchainPin"), `{"kind":"go","identity":"a/b","version":"1"}`},
		{"select pinned token", def(sTool, "SelectParams"), `{"kind":"go","pinned":"toolchain:go:1.27.3","platform":{"os":"linux","arch":"amd64"},"offline":false}`},
		{"toolchain marker outside home", def(sPack, "ToolchainKindDecl"), `{"kind":"go","inspect":{"markers":["/usr/bin/go"]}}`},
		{"toolchain level compat", def(sPack, "ToolchainKindDecl"), `{"kind":"go","level":{"compat":"newer"}}`},
		{"probe without argv", def(sPack, "ToolchainProbe"), `{"argv":[]}`},
		{"catalog entry without platform", def(sPack, "ToolchainCatalogEntry"), `{"version":"1","url":"u","archive":"zip"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := v.ValidateJSON(tt.ref, []byte(tt.json)); err == nil {
				t.Errorf("%s accepted %s", tt.ref, tt.json)
			}
		})
	}
}

// schemaShape collects the property names and required names a schema object allows, following
// $ref and allOf.
func schemaShape(t *testing.T, docs map[string]map[string]any, file string, node map[string]any, props, required map[string]bool) {
	t.Helper()
	if ref, ok := node["$ref"].(string); ok {
		f, n := resolveRef(t, docs, file, ref)
		schemaShape(t, docs, f, n, props, required)
	}
	if all, ok := node["allOf"].([]any); ok {
		for _, s := range all {
			schemaShape(t, docs, file, s.(map[string]any), props, required)
		}
	}
	if p, ok := node["properties"].(map[string]any); ok {
		for k := range p {
			props[k] = true
		}
	}
	if r, ok := node["required"].([]any); ok {
		for _, k := range r {
			required[k.(string)] = true
		}
	}
}

func resolveRef(t *testing.T, docs map[string]map[string]any, file, ref string) (string, map[string]any) {
	t.Helper()
	f, frag, _ := strings.Cut(ref, "#")
	if f == "" {
		f = file
	}
	var node any = docs[f]
	if node == nil {
		t.Fatalf("ref %s from %s: no file %s", ref, file, f)
	}
	for _, tok := range strings.Split(strings.TrimPrefix(frag, "/"), "/") {
		if tok == "" {
			continue
		}
		node = node.(map[string]any)[tok]
	}
	m, ok := node.(map[string]any)
	if !ok {
		t.Fatalf("ref %s from %s does not resolve", ref, file)
	}
	return f, m
}

// goFields returns a struct's JSON field names and which are omitempty, flattening embedded
// structs as encoding/json does.
func goFields(rt reflect.Type, out map[string]bool) {
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" || (!f.IsExported() && !f.Anonymous) {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			goFields(f.Type, out)
			continue
		}
		if name == "" {
			name = f.Name
		}
		out[name] = strings.Contains(opts, "omitempty")
	}
}

// typeSchemas maps each Go message type to the schema definition it must match field for field.
var typeSchemas = map[reflect.Type]string{}

func register(file string, pairs ...any) {
	for i := 0; i < len(pairs); i += 2 {
		typeSchemas[reflect.TypeOf(pairs[i]).Elem()] = def(file, pairs[i+1].(string))
	}
}

func init() {
	c := "common.schema.json"
	register(c, (*Platform)(nil), "Platform", (*HostTraffic)(nil), "HostTraffic", (*Location)(nil), "Location", (*Snippet)(nil), "Snippet",
		(*Diagnostic)(nil), "Diagnostic", (*OutOfMemory)(nil), "OutOfMemory", (*MemoryLimit)(nil), "MemoryLimit", (*TestID)(nil), "TestId", (*TestResult)(nil), "TestResult", (*TestSelector)(nil), "TestSelector", (*TestCut)(nil), "TestCut",
		(*SlowCase)(nil), "SlowCase", (*TestContainerResult)(nil), "TestContainerResult", (*Finding)(nil), "Finding")
	register(sEnv, (*ErrorObject)(nil), "Error", (*cancelParams)(nil), "CancelParams")
	register(sSession, (*HelloParams)(nil), "HelloParams", (*ClientInfo)(nil), "ClientInfo",
		(*ClientCapabilities)(nil), "ClientCapabilities", (*HelloResult)(nil), "HelloResult",
		(*PingParams)(nil), "PingParams", (*PingResult)(nil), "PingResult", (*ProgressParams)(nil), "ProgressParams", (*StatusParams)(nil), "StatusParams",
		(*StatusResult)(nil), "StatusResult", (*DaemonIdentity)(nil), "DaemonIdentity", (*JobSummary)(nil), "JobSummary",
		(*DaemonMemory)(nil), "DaemonMemory", (*HostVitals)(nil), "HostVitals", (*LogState)(nil), "LogState",
		(*Endpoint)(nil), "Endpoint", (*PackHostState)(nil), "PackHostState", (*WorkerCounts)(nil), "WorkerCounts",
		(*BackgroundWork)(nil), "BackgroundWork", (*GraphsMemory)(nil), "GraphsMemory", (*GraphMemory)(nil), "GraphMemory", (*ShutdownParams)(nil), "ShutdownParams", (*ShutdownResult)(nil), "ShutdownResult",
		(*UpdateParams)(nil), "UpdateParams", (*UpdateResult)(nil), "UpdateResult")
	register(sJob, (*SubmitParams)(nil), "SubmitParams", (*BuildRequest)(nil), "BuildRequest",
		(*TestSelection)(nil), "TestSelection", (*PublishRequest)(nil), "PublishRequest",
		(*AuditRequest)(nil), "AuditRequest", (*GuardRequest)(nil), "GuardRequest", (*FormatRequest)(nil), "FormatRequest", (*AssembleRequest)(nil), "AssembleRequest", (*ImageRequest)(nil), "ImageRequest", (*JobOutcome)(nil), "JobOutcome", (*RunCommand)(nil), "RunCommand", (*Rerun)(nil), "Rerun", (*FileWrite)(nil), "FileWrite", (*SuiteLeft)(nil), "SuiteLeft", (*AttachParams)(nil), "AttachParams",
		(*CancelParams)(nil), "CancelParams", (*CancelResult)(nil), "CancelResult",
		(*ControlParams)(nil), "ControlParams", (*ControlResult)(nil), "ControlResult")
	register(sProject, (*ProjectInfoParams)(nil), "ProjectInfoParams", (*ProjectInfo)(nil), "ProjectInfo",
		(*MemberInfo)(nil), "MemberInfo", (*MemberToolchain)(nil), "MemberToolchain", (*ProjectOutput)(nil), "Output",
		(*PublishInfo)(nil), "Publish", (*ReleaseInfo)(nil), "Release")
	register(sPrompt, (*EnvAskParams)(nil), "EnvAskParams", (*EnvAskResult)(nil), "EnvAskResult")
	register(sHistory, (*HistoryListParams)(nil), "HistoryListParams", (*HistoryListResult)(nil), "HistoryListResult",
		(*RunSummary)(nil), "RunSummary", (*TestTotals)(nil), "TestTotals", (*HistoryGetParams)(nil), "HistoryGetParams",
		(*HistoryDetailsParams)(nil), "HistoryDetailsParams", (*HistoryDetailsResult)(nil), "HistoryDetailsResult",
		(*HistoryLastParams)(nil), "HistoryLastParams", (*HistoryLastResult)(nil), "HistoryLastResult",
		(*RunOwner)(nil), "RunOwner", (*PhaseRecord)(nil), "PhaseRecord", (*StepRecord)(nil), "StepRecord",
		(*MemberRecord)(nil), "MemberRecord", (*DiagRecord)(nil), "DiagRecord", (*RunRecord)(nil), "RunRecord",
		(*TestsFlakyParams)(nil), "TestsFlakyParams", (*FlakyTest)(nil), "FlakyTest", (*TestsFlakyResult)(nil), "TestsFlakyResult", (*QuarantinedTest)(nil), "QuarantinedTest", (*QuarantinePolicy)(nil), "QuarantinePolicy", (*TestsQuarantineParams)(nil), "TestsQuarantineParams", (*TestsQuarantineResult)(nil), "TestsQuarantineResult",
		(*TestsSlowestParams)(nil), "TestsSlowestParams", (*SlowTest)(nil), "SlowTest", (*TestsSlowestResult)(nil), "TestsSlowestResult",
		(*StepsSlowestParams)(nil), "StepsSlowestParams", (*SlowStep)(nil), "SlowStep", (*StepsSlowestResult)(nil), "StepsSlowestResult")
	register(sCode, (*GraphSymbol)(nil), "GraphSymbol", (*GraphSite)(nil), "GraphSite", (*GraphStringUse)(nil), "GraphStringUse", (*GraphPlace)(nil), "GraphPlace", (*GraphCoverage)(nil), "GraphCoverage",
		(*GraphTally)(nil), "GraphTally", (*GraphPass)(nil), "GraphPass", (*GraphUsagesParams)(nil), "GraphUsagesParams", (*GraphUsagesResult)(nil), "GraphUsagesResult",
		(*GraphFindParams)(nil), "GraphFindParams", (*GraphFindResult)(nil), "GraphFindResult",
		(*GraphOutlineParams)(nil), "GraphOutlineParams", (*GraphOutlineRow)(nil), "GraphOutlineRow", (*GraphOutlineResult)(nil), "GraphOutlineResult",
		(*GraphImpactParams)(nil), "GraphImpactParams", (*GraphDependent)(nil), "GraphDependent", (*GraphImpactResult)(nil), "GraphImpactResult",
		(*GraphStatusParams)(nil), "GraphStatusParams", (*GraphMemberStatus)(nil), "GraphMemberStatus", (*GraphStatusResult)(nil), "GraphStatusResult")
	register(sEvents, (*EventHeader)(nil), "EventBase", (*StepRef)(nil), "StepRef", (*StepPhase)(nil), "StepPhase", (*Holder)(nil), "Holder",
		(*PlanMember)(nil), "PlanMember", (*PlanStep)(nil), "PlanStep", (*DownloadRow)(nil), "DownloadRow")
	for _, typ := range JobEventTypes() {
		e := NewJobEvent(typ)
		rt := reflect.TypeOf(e).Elem()
		typeSchemas[rt] = def(sEvents, rt.Name())
	}
	register(sPack, (*DescribeParams)(nil), "DescribeParams", (*Descriptor)(nil), "Descriptor", (*VerbAlias)(nil), "VerbAlias", (*PackCache)(nil), "PackCache",
		(*ManifestUse)(nil), "ManifestUse", (*NativeFile)(nil), "NativeFile", (*ToolchainKindDecl)(nil), "ToolchainKindDecl",
		(*StepKindDecl)(nil), "StepKindDecl", (*GraphSupport)(nil), "GraphSupport", (*GraphWorker)(nil), "GraphWorker", (*RefactorRules)(nil), "RefactorRules", (*RefactorCompanion)(nil), "RefactorCompanion", (*RefactorMoves)(nil), "RefactorMoves", (*RefactorFileMoves)(nil), "RefactorFileMoves", (*RefactorFileName)(nil), "RefactorFileName", (*RefactorManifest)(nil), "RefactorManifest", (*RefactorTypeName)(nil), "RefactorTypeName", (*RefactorFileType)(nil), "RefactorFileType", (*RefactorPlaceholder)(nil), "RefactorPlaceholder", (*UnextractedSources)(nil), "UnextractedSources", (*EmbeddedSources)(nil), "EmbeddedSources", (*PackEventParams)(nil), "PackEventParams",
		(*WorkspaceHoldParams)(nil), "WorkspaceHoldParams", (*PackShutdownParams)(nil), "ShutdownParams", (*PackShutdownResult)(nil), "ShutdownResult",
		(*ToolchainLevel)(nil), "ToolchainLevel", (*ToolchainVendors)(nil), "ToolchainVendors",
		(*ToolchainDiscovery)(nil), "ToolchainDiscovery", (*PathProbe)(nil), "PathProbe",
		(*ToolchainInspection)(nil), "ToolchainInspection", (*ToolchainVersionFile)(nil), "ToolchainVersionFile",
		(*JSONPaths)(nil), "JSONPaths", (*ToolchainProbe)(nil), "ToolchainProbe", (*ToolchainFeature)(nil), "ToolchainFeature",
		(*ToolchainActivation)(nil), "ToolchainActivation", (*ToolchainCatalog)(nil), "ToolchainCatalog",
		(*ToolchainCatalogEntry)(nil), "ToolchainCatalogEntry",
		(*PlanCacheDecl)(nil), "PlanCacheDecl", (*PlanPath)(nil), "PlanPath", (*PlanHolders)(nil), "PlanHolders", (*PlanReads)(nil), "PlanReads")
	register(sTool, (*DiscoverParams)(nil), "DiscoverParams", (*DiscoverResult)(nil), "DiscoverResult",
		(*InspectParams)(nil), "InspectParams", (*InspectResult)(nil), "InspectResult", (*Install)(nil), "Install",
		(*SelectParams)(nil), "SelectParams", (*SelectResult)(nil), "SelectResult", (*Download)(nil), "Download",
		(*Signature)(nil), "Signature", (*ToolchainPin)(nil), "ToolchainPin",
		(*CatalogParams)(nil), "CatalogParams", (*CatalogResult)(nil), "CatalogResult")
	register(sResolve, (*MemberReadParams)(nil), "MemberReadParams", (*MemberReadResult)(nil), "MemberReadResult",
		(*WorkspaceMember)(nil), "WorkspaceMember", (*Include)(nil), "Include",
		(*WorkspaceMembersParams)(nil), "WorkspaceMembersParams", (*WorkspaceMembersResult)(nil), "WorkspaceMembersResult",
		(*ToolResolveParams)(nil), "ToolResolveParams", (*ToolResolveResult)(nil), "ToolResolveResult",
		(*ToolchainRequest)(nil), "ToolchainRequest", (*SourceFilter)(nil), "SourceFilter", (*BuiltDir)(nil), "BuiltDir",
		(*ResolveParams)(nil), "ResolveParams", (*ResolveResult)(nil), "ResolveResult",
		(*FetchParams)(nil), "FetchParams", (*FetchResult)(nil), "FetchResult",
		(*CredsLookupParams)(nil), "CredsLookupParams", (*CredsLookupResult)(nil), "CredsLookupResult",
		(*CredsLoginParams)(nil), "CredsLoginParams", (*CredsForgeParams)(nil), "CredsForgeParams", (*JobEnvParams)(nil), "JobEnvParams", (*JobEnvResult)(nil), "JobEnvResult", (*FetchErrorData)(nil), "FetchErrorData",
		(*PutParams)(nil), "PutParams", (*PutResult)(nil), "PutResult",
		(*TrustPluginsParams)(nil), "TrustPluginsParams", (*TrustPluginsResult)(nil), "TrustPluginsResult",
		(*ResolvedPackage)(nil), "ResolvedPackage", (*PackageFile)(nil), "PackageFile", (*LockChange)(nil), "LockChange")
	register(sPlan, (*PlanParams)(nil), "PlanParams", (*PlanInput)(nil), "PlanMember", (*ImageSettings)(nil), "ImageSettings", (*ImagePlan)(nil), "ImagePlan",
		(*ImageLayer)(nil), "ImageLayer", (*ImageEntry)(nil), "ImageEntry", (*ImageBaseUse)(nil), "ImageBaseUse", (*ImageDocument)(nil), "ImageDocument", (*BoundToolchain)(nil), "BoundToolchain", (*ToolchainNeed)(nil), "ToolchainNeed",
		(*UpstreamOutput)(nil), "UpstreamOutput", (*PlanResult)(nil), "PlanResult", (*Action)(nil), "Action", (*Program)(nil), "Program",
		(*Input)(nil), "Input", (*OutputDecl)(nil), "OutputDecl", (*InterfaceDecl)(nil), "InterfaceDecl",
		(*KeyMaterial)(nil), "KeyMaterial", (*KeyItem)(nil), "KeyItem", (*Run)(nil), "Run", (*Exec)(nil), "Exec", (*ProblemPattern)(nil), "ProblemPattern",
		(*Cost)(nil), "Cost", (*Report)(nil), "Report", (*KeptReport)(nil), "KeptReport", (*TestReporting)(nil), "TestReporting", (*LoginRef)(nil), "LoginRef",
		(*TestTimes)(nil), "TestTimes", (*ContainerTimes)(nil), "ContainerTimes")
	typeSchemas[reflect.TypeOf(WorkerRun{})] = sPlan + "#/$defs/Run/properties/worker"
	register(sTest, (*CollectParams)(nil), "CollectParams", (*CollectResult)(nil), "CollectResult")
	register(sDeps, (*DepsParams)(nil), "DepsParams", (*DepsResult)(nil), "DepsResult", (*MemberDeps)(nil), "MemberDeps",
		(*DepNode)(nil), "DepNode", (*DepPath)(nil), "DepPath", (*DepUpdate)(nil), "DepUpdate",
		(*DepsEditParams)(nil), "DepsEditParams", (*DepChange)(nil), "DepChange", (*MemberChange)(nil), "MemberChange", (*MemberDeclared)(nil), "MemberDeclared", (*DepsEditResult)(nil), "DepsEditResult",
		(*FileEdit)(nil), "FileEdit")
	register(sOps, (*GroupParams)(nil), "GroupParams", (*GroupResult)(nil), "GroupResult", (*GroupMember)(nil), "GroupMember",
		(*CleanParams)(nil), "CleanParams", (*CleanResult)(nil), "CleanResult", (*CleanedPath)(nil), "CleanedPath",
		(*StorageParams)(nil), "StorageParams", (*StorageResult)(nil), "StorageResult", (*StoragePart)(nil), "StoragePart",
		(*CacheAccount)(nil), "CacheAccount", (*CachePass)(nil), "CachePass", (*CacheTier)(nil), "CacheTier",
		(*StorageCleanParams)(nil), "StorageCleanParams", (*StorageCleanResult)(nil), "StorageCleanResult",
		(*ToolchainsParams)(nil), "ToolchainsParams", (*ToolchainsResult)(nil), "ToolchainsResult",
		(*ToolchainInstall)(nil), "ToolchainInstall", (*ToolchainPinRow)(nil), "ToolchainPinRow",
		(*ToolchainRefused)(nil), "ToolchainRefused",
		(*ExplainParams)(nil), "ExplainParams", (*ExplainResult)(nil), "ExplainResult", (*ExplainedRun)(nil), "ExplainedRun", (*StepOutput)(nil), "StepOutput",
		(*KeyChange)(nil), "KeyChange", (*AffectedParams)(nil), "AffectedParams", (*AffectedResult)(nil), "AffectedResult",
		(*AffectedMember)(nil), "AffectedMember", (*AffectedTest)(nil), "AffectedTest", (*ToolchainEnv)(nil), "ToolchainEnv")
	register(sLife, (*TemplatesParams)(nil), "TemplatesParams", (*TemplatesResult)(nil), "TemplatesResult", (*TemplateInfo)(nil), "TemplateInfo",
		(*NewProjectParams)(nil), "NewProjectParams", (*NewProjectResult)(nil), "NewProjectResult",
		(*TemplateLintParams)(nil), "TemplateLintParams", (*TemplateLintResult)(nil), "TemplateLintResult",
		(*ImportParams)(nil), "ImportParams", (*ImportResult)(nil), "ImportResult")
	register(sIde, (*IdeModelParams)(nil), "IdeModelParams", (*IdeModelResult)(nil), "IdeModelResult", (*IdeModel)(nil), "IdeModel",
		(*SyncParams)(nil), "SyncParams", (*SyncResult)(nil), "SyncResult", (*SyncCounts)(nil), "SyncCounts")
	register(sExport, (*ExportParams)(nil), "ExportParams", (*ExportResult)(nil), "ExportResult")
	register(sGraph, (*ExtractParams)(nil), "ExtractParams", (*ExtractResult)(nil), "ExtractResult", (*PathMove)(nil), "PathMove", (*TypeMove)(nil), "TypeMove", (*NewFile)(nil), "NewFile", (*Spelling)(nil), "Spelling", (*SpanEdit)(nil), "SpanEdit", (*Change)(nil), "Change", (*Proof)(nil), "Proof", (*FactBasis)(nil), "FactBasis", (*HeldBasis)(nil), "HeldBasis")
	register(sAgents, (*AgentsSetupParams)(nil), "AgentsSetupParams", (*AgentsSetupResult)(nil), "AgentsSetupResult",
		(*AgentsFileChange)(nil), "AgentsFileChange", (*AgentsSkillParams)(nil), "AgentsSkillParams", (*AgentsSkillResult)(nil), "AgentsSkillResult",
		(*AgentsVerdictParams)(nil), "AgentsVerdictParams", (*AgentsVerdictResult)(nil), "AgentsVerdictResult")
	register(sWorker, (*WorkerLaunch)(nil), "WorkerLaunch", (*MemorySpec)(nil), "MemorySpec",
		(*WorkerHelloParams)(nil), "HelloParams", (*WorkerHelloResult)(nil), "HelloResult",
		(*ExecuteParams)(nil), "ExecuteParams", (*EnvActivation)(nil), "EnvActivation", (*MaterialInput)(nil), "MaterialInput", (*MaterialOutput)(nil), "MaterialOutput",
		(*ExecuteResult)(nil), "ExecuteResult", (*ExecReads)(nil), "ExecReads", (*ReadDir)(nil), "ReadDir", (*ProducedOutput)(nil), "ProducedOutput", (*WorkerReport)(nil), "Report",
		(*TrimParams)(nil), "TrimParams", (*WorkerExtractParams)(nil), "ExtractParams", (*WorkerLeaseParams)(nil), "LeaseParams", (*WorkerLeaseResult)(nil), "LeaseResult",
		(*WorkerLoginsParams)(nil), "LoginsParams", (*WorkerLoginsResult)(nil), "LoginsResult", (*RegistryLogin)(nil), "RegistryLogin", (*WorkerShutdownParams)(nil), "ShutdownParams", (*WorkerShutdownResult)(nil), "ShutdownResult")
}

// Go fields and schema properties match one for one, and a required property is never
// omitempty in Go (its zero value would vanish from the wire).
func TestGoTypesMatchSchemaFields(t *testing.T) {
	docs := loadSchemaDocs(t)
	for rt, ref := range typeSchemas {
		f, node := resolveRef(t, docs, "", ref)
		props, required := map[string]bool{}, map[string]bool{}
		schemaShape(t, docs, f, node, props, required)
		fields := map[string]bool{}
		goFields(rt, fields)
		for name := range fields {
			if !props[name] {
				t.Errorf("%s.%s: no property %q in %s", rt.Name(), name, name, ref)
			}
		}
		for name := range props {
			if _, ok := fields[name]; !ok {
				t.Errorf("%s: schema %s has %q, the Go type does not", rt.Name(), ref, name)
			}
		}
		for name := range required {
			if fields[name] {
				t.Errorf("%s.%s is required by %s but omitempty in Go", rt.Name(), name, ref)
			}
		}
	}
}

// Every exported struct type in the package is matched against a schema and reached by an example.
func TestEveryTypeIsCovered(t *testing.T) {
	declared := exportedStructs(t)
	reached := map[reflect.Type]bool{}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer, reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Struct:
			reached[v.Type()] = true
			for i := 0; i < v.NumField(); i++ {
				walk(v.Field(i))
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		case reflect.Map:
			for _, k := range v.MapKeys() {
				walk(v.MapIndex(k))
			}
		}
	}
	for _, xs := range exampleParams {
		for _, x := range xs {
			walk(reflect.ValueOf(x))
		}
	}
	for _, xs := range exampleResults {
		for _, x := range xs {
			walk(reflect.ValueOf(x))
		}
	}
	for _, e := range exampleEvents {
		walk(reflect.ValueOf(e))
	}
	walk(reflect.ValueOf(exLaunch))
	walk(reflect.ValueOf(exTestTimes))
	walk(reflect.ValueOf(FetchErrorData{Status: 403, Login: "sent the basic login jkd holds for it"})) // an error's data, which no result holds
	byName := map[string]reflect.Type{}
	for rt := range typeSchemas {
		byName[rt.Name()] = rt
	}
	exempt := map[string]string{
		"UnknownEvent":    "an event this build does not know, kept raw",
		"Method":          "the registry, not a message",
		"WorkerEvent":     "one Go type over a schema union, checked per type by example",
		"GraphAnswerTier": "fields embedded in each graph answer, checked through those answers' schemas",
		"Finding":         "the shape of a diagnostic's data a quality lane writes, checked by TestFindingExamples",
	}
	var missing []string
	for _, name := range declared {
		if _, ok := exempt[name]; ok {
			continue
		}
		rt, ok := byName[name]
		if !ok {
			missing = append(missing, name+" (no schema mapping)")
			continue
		}
		if !reached[rt] {
			missing = append(missing, name+" (no example reaches it)")
		}
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Error(m)
	}
}

func exportedStructs(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range af.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, s := range gd.Specs {
				ts := s.(*ast.TypeSpec)
				if _, ok := ts.Type.(*ast.StructType); ok && ts.Name.IsExported() {
					out = append(out, ts.Name.Name)
				}
			}
		}
	}
	return out
}

// The envelope schema lists exactly the codes internal/rpc defines.
func TestErrorCodesMatchRuntime(t *testing.T) {
	docs := loadSchemaDocs(t)
	codes := docs[sEnv]["$defs"].(map[string]any)["ErrorCode"].(map[string]any)["oneOf"].([]any)
	inSchema := map[int64]string{}
	for _, c := range codes {
		m := c.(map[string]any)
		if v, ok := m["const"]; ok {
			inSchema[int64(v.(float64))] = m["title"].(string)
		}
	}
	for _, c := range rpc.Codes() {
		title, ok := inSchema[int64(c)]
		if !ok {
			t.Errorf("rpc code %d (%s) missing from the envelope schema", c, rpc.CodeName(c))
			continue
		}
		if title != rpc.CodeName(c) {
			t.Errorf("code %d: schema says %q, rpc says %q", c, title, rpc.CodeName(c))
		}
		delete(inSchema, int64(c))
	}
	for c, title := range inSchema {
		t.Errorf("schema code %d (%s) unknown to internal/rpc", c, title)
	}
}

// The file ${testTimes} names satisfies its schema.
func TestTestTimesExample(t *testing.T) {
	checkExample(t, newValidator(t), "test times", def(sPlan, "TestTimes"), exTestTimes, func() any { return new(TestTimes) })
}

func TestFindingExamples(t *testing.T) {
	v := newValidator(t)
	for i, f := range []Finding{
		{Kind: "advisory", ID: "GHSA-78wr-2p64-hpwj", Package: "commons-io:commons-io", Version: "2.13.0", Severity: "medium",
			Summary: "XmlStreamReader loops", FixedIn: "2.14.0", Aliases: []string{"CVE-2024-47554"}, Ignored: true,
			Reason: "test-only", Until: "2027-03-31"},
		{Kind: "policy", Package: "org.acme:lib", Version: "1.0", Summary: "licensed GPL-3.0"},
		{Kind: "rule", ID: "no-soft-reference", Summary: "java.lang.ref.SoftReference", Baselined: true},
		{Kind: "coverage", Covered: 80, Missed: 20, BranchesCovered: 3, BranchesMissed: 1, Report: "target/site/jacoco/jacoco.xml"},
	} {
		checkExample(t, v, fmt.Sprintf("finding %d", i), def("common.schema.json", "Finding"), f, func() any { return new(Finding) })
	}
}

// A refusal's code is <namespace>:unsupported; any other kind, or none, is not one.
func TestIsRefusal(t *testing.T) {
	for code, want := range map[string]bool{"java:unsupported": true, "core:unsupported": true, "unsupported": false, "java:resolve": false, "": false} {
		if IsRefusal(code) != want {
			t.Errorf("IsRefusal(%q) = %v", code, !want)
		}
	}
}
