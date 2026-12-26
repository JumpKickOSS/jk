package protocol

import "encoding/json"

// ---- IDE models and the dependency sync (client → jkd → pack) ----
//
// An IDE opens a workspace through a model of it: the members, their source and output
// directories, the libraries each one compiles and tests against as files on this machine, and
// the toolchain each one builds with. The model's shape is the pack's (an IDE plugin of the
// language reads it); jkd keeps the neutral half. Before asking, jkd resolves every member (the
// lock is written as a build writes it), lays every resolved package file down under its own
// name (<home>/cache/packages/<sha256>/<name>) and binds each member's toolchains, then hands the
// pack the paths: a pack never fetches a package for a model, and its model names real files.
// deps/sync is the same first half on its own: the lock fresh and every package on disk.

// IdeModelParams: ide/model.
type IdeModelParams struct {
	// Dir is where the client stands (client → jkd): the workspace it is in is modelled.
	Dir string `json:"dir,omitempty"`
	// Env (client → jkd) is the asker's environment, as ImportParams.Env; where it is a CI's, the
	// sync writes no lock, as a job's.
	Env map[string]string `json:"env,omitempty"`
	// Write names IDE files the pack writes beside the model, in the pack's words (the Java
	// pack's "idea" and "vscode"); empty: the model only, nothing written.
	Write []string `json:"write,omitempty"`
	// View asks for another shape of the model the pack makes, in its words (the Java pack's "jdt":
	// one Eclipse project per member, for the VS Code extension); empty: the pack's own model.
	View string `json:"view,omitempty"`
	// DryRun writes nothing: Wrote lists the files Write would write.
	DryRun bool `json:"dryRun,omitempty"`
	// Sources asks for each library's sources too, where the pack can find or fetch them.
	Sources bool `json:"sources,omitempty"`
	// Offline: nothing is fetched; the model names what is on this machine.
	Offline bool `json:"offline,omitempty"`
	// Bsp asks for the Build Server Protocol answers too (IdeModel.Bsp), for jk bsp.
	Bsp bool `json:"bsp,omitempty"`
	// ConfigDir moves where a pack registers IDE-wide settings (an IDE's SDK table), for tests.
	ConfigDir string `json:"configDir,omitempty"`

	// Root is the workspace root (jkd → pack), Name its manifest's name.
	Root string `json:"root,omitempty"`
	Name string `json:"name,omitempty"`
	// OutputRoot is the workspace's output tree (jkd → pack): a build writes a member's outputs under
	// <outputRoot>/<member id>, the root member's at the tree itself, and the model names them there.
	OutputRoot string `json:"outputRoot,omitempty"`
	// Members are every member of the workspace that is the pack's (jkd → pack), read first.
	Members []string `json:"members,omitempty"`
	// Lock is the pack's lock section as the resolution left it (jkd → pack).
	Lock json.RawMessage `json:"lock,omitempty"`
	// Files is where jkd laid each resolved package file down (jkd → pack): the file's digest as
	// the pack's resolution gave it → its absolute path. A file that could not be had is absent.
	Files map[string]string `json:"files,omitempty"`
	// Toolchains are the members' bound toolchains (jkd → pack).
	Toolchains []BoundToolchain `json:"toolchains,omitempty"`
	// Token (jkd → pack) names the request in what the pack asks jkd while it answers.
	Token string `json:"token,omitempty"`
}

// IdeModelResult is each serving pack's model.
type IdeModelResult struct {
	Models      []IdeModel   `json:"models,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
	// Sync is what the resolution fetched (set by jkd).
	Sync *SyncCounts `json:"sync,omitempty"`
}

// IdeModel is one pack's model of its members.
type IdeModel struct {
	// Pack made it (set by jkd).
	Pack string `json:"pack,omitempty"`
	// Format names the model's shape (the pack's word, e.g. "jk-ide-wire").
	Format string `json:"format,omitempty"`
	// Model is the pack's document, which the client prints byte for byte (--print-model).
	Model json.RawMessage `json:"model"`
	// Bsp is the pack's Build Server Protocol answers about the model (Bsp asked), which jk's BSP
	// server relays without reading the language's parts: "initialize" (the build/initialize
	// result), "buildTargets" (workspace/buildTargets), "languages", "items" (request method →
	// target URI → that target's item), "modules" (target URI → the member's directory) and
	// "sourceRoots" (target URI → its source directories).
	Bsp json.RawMessage `json:"bsp,omitempty"`
	// Wrote are the files the pack wrote (Write), absolute.
	Wrote []string `json:"wrote,omitempty"`
	Notes []string `json:"notes,omitempty"`
}

// SyncParams: deps/sync.
type SyncParams struct {
	// Dir is where the client stands: its workspace is synced.
	Dir string `json:"dir,omitempty"`
	// Env is the asker's environment, as IdeModelParams.Env.
	Env map[string]string `json:"env,omitempty"`
	// Sources also fetches the libraries' sources (through the packs' ide/model).
	Sources bool `json:"sources,omitempty"`
	Offline bool `json:"offline,omitempty"`
}

// SyncResult is what a sync did.
type SyncResult struct {
	Counts SyncCounts `json:"counts"`
	// LockWritten says the lock moved and was written.
	LockWritten bool         `json:"lockWritten,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
}

// SyncCounts count the package files a resolution names: fetched now, already on disk, missing
// (offline, or the registry did not answer).
type SyncCounts struct {
	Fetched  int `json:"fetched"`
	UpToDate int `json:"upToDate"`
	Missing  int `json:"missing,omitempty"`
	// Bytes is the size of the files fetched.
	Bytes int64 `json:"bytes,omitempty"`
}
