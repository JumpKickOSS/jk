package protocol

// ---- starting and importing projects (client → jkd → pack) ----
//
// The project/* family makes projects: from a pack's templates (project/templates lists them,
// project/new renders one, project/lint checks template sources) or from another build tool's
// files (project/import). The same params and result travel on both contracts. The core knows no
// template format and no build tool: a template is the pack's (its id, its language and its
// questions are the pack's words), and the pack that imports a file is the one whose descriptor
// gives the file's name the role "import" (nativeFiles). jkd picks the pack, gives it a directory
// that need not be a workspace yet, and keeps the neutral half: a new project made inside a
// workspace is listed in the root's [workspace] members by jkd, never by the pack.

// TemplatesParams: project/templates.
type TemplatesParams struct {
	// Dir is where the client stands (templates near it are found too).
	Dir string `json:"dir,omitempty"`
	// Lang narrows the list to one language (the pack's word: java, kotlin, go).
	Lang string `json:"lang,omitempty"`
	// Offline: nothing is fetched to answer, the pack itself included.
	Offline bool `json:"offline,omitempty"`
	// Env is the asker's environment, as ImportParams.Env.
	Env map[string]string `json:"env,omitempty"`
	// Token (jkd → pack) names the request in what the pack asks jkd while it answers.
	Token string `json:"token,omitempty"`
}

// TemplatesResult lists the templates, each with the pack that renders it.
type TemplatesResult struct {
	Templates []TemplateInfo `json:"templates"`
}

// TemplateInfo is one template.
type TemplateInfo struct {
	// Pack renders it (set by jkd).
	Pack string `json:"pack,omitempty"`
	// ID is what project/new's Template takes.
	ID          string   `json:"id"`
	Name        string   `json:"name,omitempty"`
	Language    string   `json:"language,omitempty"`
	Description string   `json:"description,omitempty"`
	Layouts     []string `json:"layouts,omitempty"`
	// Source is where the pack found it (shipped, catalog, local, plugin).
	Source string `json:"source,omitempty"`
}

// NewProjectParams: project/new.
type NewProjectParams struct {
	// Dir is where the client stands: a relative template path is read against it.
	Dir string `json:"dir,omitempty"`
	// Target is the new project's directory, absolute: absent, or an empty directory.
	Target string `json:"target"`
	// Name is the project's name (default: Target's last element).
	Name string `json:"name,omitempty"`
	// Template is the pack's template: an id from project/templates, a path or a URL (default:
	// the pack's default template).
	Template string `json:"template,omitempty"`
	// Lang picks the pack (the language its templates are in) and the template's language.
	Lang string `json:"lang,omitempty"`
	// Layout is the source tree's shape, the pack's word.
	Layout string `json:"layout,omitempty"`
	// Params answer the template's questions (key = value).
	Params map[string]string `json:"params,omitempty"`
	// NoMember (client → jkd) makes a project of its own even inside a workspace.
	NoMember bool `json:"noMember,omitempty"`
	// Standalone (jkd → pack): no workspace above Target takes the project as a member.
	Standalone bool `json:"standalone,omitempty"`
	// DryRun writes nothing: the result lists the files and the manifest a create would write.
	DryRun  bool `json:"dryRun,omitempty"`
	Offline bool `json:"offline,omitempty"`
	// Env is the asker's environment, as ImportParams.Env.
	Env map[string]string `json:"env,omitempty"`
	// Token (jkd → pack) names the request in what the pack asks jkd while it answers.
	Token string `json:"token,omitempty"`
}

// NewProjectResult is what a create wrote (or, dry, would write).
type NewProjectResult struct {
	// Dir is the project's directory.
	Dir      string `json:"dir"`
	Pack     string `json:"pack,omitempty"`
	Template string `json:"template,omitempty"`
	// Files are the files written, relative to Dir, sorted.
	Files []string `json:"files,omitempty"`
	// Manifest is the dry run's jk.toml.
	Manifest string `json:"manifest,omitempty"`
	// Workspace is the root whose members now list the project (empty: a project of its own).
	Workspace string `json:"workspace,omitempty"`
	// Member is the project's path in Workspace's members.
	Member string   `json:"member,omitempty"`
	Notes  []string `json:"notes,omitempty"`
}

// TemplateLintParams: project/lint.
type TemplateLintParams struct {
	// Dir is where relative Paths are read (default: where the client stands).
	Dir string `json:"dir,omitempty"`
	// Paths are templates or trees of them (default: Dir).
	Paths []string `json:"paths,omitempty"`
	// Offline is TemplatesParams.Offline.
	Offline bool `json:"offline,omitempty"`
	// Env is the asker's environment, as ImportParams.Env.
	Env map[string]string `json:"env,omitempty"`
	// Token (jkd → pack) names the request in what the pack asks jkd while it answers.
	Token string `json:"token,omitempty"`
}

// TemplateLintResult counts the templates checked and lists every failure.
type TemplateLintResult struct {
	Checked  int      `json:"checked"`
	Failures []string `json:"failures,omitempty"`
}

// ImportParams: project/import.
type ImportParams struct {
	// Dir is where the client stands; Source is found there when not given.
	Dir string `json:"dir,omitempty"`
	// Source is the other tool's build file, absolute (jkd fills it in from Dir).
	Source string `json:"source,omitempty"`
	// Out is the jk.toml to write (default: beside Source).
	Out string `json:"out,omitempty"`
	// Report is where the import's report goes (default: the pack's scratch).
	Report string `json:"report,omitempty"`
	// Profiles are the source tool's build profiles to activate (the pack's word).
	Profiles  []string `json:"profiles,omitempty"`
	Overwrite bool     `json:"overwrite,omitempty"`
	DryRun    bool     `json:"dryRun,omitempty"`
	Offline   bool     `json:"offline,omitempty"`
	// Env (client → jkd) is the asker's environment (jk sends its own), as a job's: the pack host
	// this request starts is found on a toolchain home it names and fetched from the release site it
	// names, though jkd's own environment has neither. (jkd → pack) Its proxy variables alone
	// (HTTPS_PROXY, NO_PROXY…), for the tools the pack starts itself: the pack's own environment
	// names no proxy. A value may hold a login: it is in no message, log or answer.
	Env map[string]string `json:"env,omitempty"`
	// Token (jkd → pack) names the request in what the pack asks jkd while it answers.
	Token string `json:"token,omitempty"`
}

// ImportResult is what an import did.
type ImportResult struct {
	Pack   string `json:"pack,omitempty"`
	Source string `json:"source,omitempty"`
	// Exit is the import's exit code: 0, or why it stopped (an existing manifest without
	// Overwrite, an unreadable source).
	Exit  int    `json:"exit"`
	Error string `json:"error,omitempty"`
	// Wrote are the files written (dry: would write).
	Wrote []string `json:"wrote,omitempty"`
	// Issues are what the import could not carry over, one sentence each.
	Issues []string `json:"issues,omitempty"`
	Notes  []string `json:"notes,omitempty"`
	Report string   `json:"report,omitempty"`
	// Network is the registry traffic jkd sent for the import, by host, as a job's outcome has it.
	Network []HostTraffic `json:"network,omitempty"`
}
