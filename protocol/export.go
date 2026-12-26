package protocol

import "encoding/json"

// ---- exporting a project to another build tool's files (client → jkd → pack) ----
//
// project/export writes a project's model out in another tool's format. The format is the pack's
// word (the Java pack's are maven, gradle and bom); the core keeps no list of formats. jkd reads
// the workspace's members and their lock first, as for the deps family, sends each pack that
// lists project/export in its descriptor its own members and lock section, and writes the files
// the pack answers: inside the workspace only, all or none (a file that exists without Overwrite
// refuses the whole export before anything is written).

const sExport = "export.schema.json"

// ExportExistsCode is the diagnostic code of an export refused because a file it would write is
// there and the request did not say Overwrite.
const ExportExistsCode = "core:exists"

// ExportParams: project/export.
type ExportParams struct {
	// Dir is where the client stands (client → jkd); jkd → pack, the directory whose manifest is
	// exported: a member's, or the workspace root with every member.
	Dir string `json:"dir,omitempty"`
	// Root is the workspace's root (jkd → pack, always): the workspace the request is about.
	Root string `json:"root,omitempty"`
	// Format is the pack's name for the target.
	Format string `json:"format"`
	// Options are the format's own settings (key = value, the pack's words).
	Options map[string]string `json:"options,omitempty"`
	// Overwrite lets jkd replace files that are there (client → jkd).
	Overwrite bool `json:"overwrite,omitempty"`
	// DryRun writes nothing: the result lists the files an export would write.
	DryRun  bool `json:"dryRun,omitempty"`
	Offline bool `json:"offline,omitempty"`
	// Members are the pack's members under Dir (jkd → pack), already read.
	Members []string `json:"members,omitempty"`
	// Lock is the pack's lock section (jkd → pack), as deps/resolve gets it.
	Lock json.RawMessage `json:"lock,omitempty"`
	// Env (client → jkd) is the asker's environment, as ImportParams.Env.
	Env map[string]string `json:"env,omitempty"`
	// Token (jkd → pack) names the request in what the pack asks jkd while it answers.
	Token string `json:"token,omitempty"`
}

// ExportResult is what an export wrote (or, dry, would write).
type ExportResult struct {
	Pack   string `json:"pack,omitempty"`
	Format string `json:"format,omitempty"`
	// Files are the files with their whole text (pack → jkd); jkd → client, the paths alone.
	Files []FileEdit `json:"files,omitempty"`
	// Wrote are the files written, absolute (jkd → client); empty on a dry run.
	Wrote []string `json:"wrote,omitempty"`
	// Formats are the formats the pack exports, when it does not know Format.
	Formats []string `json:"formats,omitempty"`
	// Diagnostics are the export's fidelity notes (what the target cannot say) and its refusals.
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
}
