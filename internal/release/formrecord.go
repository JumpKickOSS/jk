package release

import (
	"fmt"
	"slices"
	"strings"
)

// The project record's side of the form (docs/design/project-form.md): when a form move may write
// into a project, and the errors and the notice it says.

// FrozenRefusal is the error of a job where jk may not write (why, UpdatesOff) that meets file at form,
// older than any this jk (version) reads as it is (ReadsSince): it would have to regenerate it.
func FrozenRefusal(file string, form int, why, version string) string {
	remedy := fmt.Sprintf("Run jk lock with jk %s (it writes here too), or turn updates on, and commit what it rewrites", version)
	if strings.HasPrefix(why, ciWhy) {
		remedy = fmt.Sprintf("Run jk lock with jk %s on a developer's machine and commit what it rewrites", version)
	}
	return fmt.Sprintf("%s is at form %d, older than any this jk (%s) reads as it is (form %d on), and jk writes no project file by itself here: %s. %s",
		file, form, version, ReadsSince, why, remedy)
}

// NewerRefusal is the error of a form newer than this jk's (version) reads, where jk cannot update
// itself first (a job jkd runs for an MCP call or the dashboard, or a group root's member).
func NewerRefusal(file string, form int, version string) string {
	return fmt.Sprintf("%s is at form %d and this jk (%s) reads form %d at most: run any jk command in the project from a shell, which updates jk first",
		file, form, version, Form)
}

// NewerFrozen is the error of a form newer than this jk's (version) reads where jk does not update
// itself (why, UpdatesOff).
func NewerFrozen(file string, form int, version, why string) string {
	remedy := fmt.Sprintf("Install a jk that reads form %d (jk self update does), or turn updates on, and run the command again", form)
	if strings.HasPrefix(why, ciWhy) {
		remedy = fmt.Sprintf("Pin a jk that reads form %d in the pipeline", form)
	}
	return fmt.Sprintf("%s is at form %d and this jk (%s) reads form %d at most, and jk fetches no release by itself here: %s. %s",
		file, form, version, Form, why, remedy)
}

// UpdateFailed is the error of an older jk (version) that met form in file and could not update
// itself (why).
func UpdateFailed(file string, form int, version string, why error) string {
	return fmt.Sprintf("%s is at form %d and this jk (%s) reads form %d at most; updating jk failed: %v. Install a newer jk and run the command again",
		file, form, version, Form, why)
}

// NoNewerRelease is the error of a jk that is the latest release it could fetch (version) and
// still does not read form in file.
func NoNewerRelease(file string, form int, version string) string {
	return fmt.Sprintf("%s is at form %d and the latest jk this machine can fetch (%s) reads form %d at most: the project was written by a jk newer than any released; use that jk",
		file, form, version, Form)
}

// RerunStillOlder is the error of a jk (version) an older jk updated to and ran again for form in
// file, which does not read it either.
func RerunStillOlder(file string, form int, version string) string {
	return fmt.Sprintf("%s is at form %d and jk %s, which an older jk updated to and ran again for it, reads form %d at most: install a jk that reads form %d and run the command again",
		file, form, version, Form, form)
}

// FormCode is the diagnostic code of a form move's notice, its warnings and its refusals.
const FormCode = "core:form"

// MovedNotice is the notice line of a form move: files rewritten for this jk's form.
func MovedNotice(files []string, version string) string {
	them := "them"
	if len(files) == 1 {
		them = "it"
	}
	list := files
	if len(list) > 4 {
		list = append(append([]string(nil), list[:3]...), fmt.Sprintf("%d more", len(files)-3))
	}
	return fmt.Sprintf("rewrote %s for form %d (jk %s): commit %s", strings.Join(list, ", "), Form, version, them)
}

// Reads reports whether release v reads a project of form n as it is: its release line's range
// (ReadsSince to Form), or, for a release the index names only as a form's newest, that form. A
// release the index does not name (or no index) reads nothing it can vouch for.
func (ix *Index) Reads(v string, n int) bool {
	if ix == nil {
		return false
	}
	if i := slices.IndexFunc(ix.Releases, func(r Release) bool { return r.Version == v }); i >= 0 {
		return ix.Releases[i].ReadsSince <= n && n <= ix.Releases[i].Form
	}
	f, ok := ix.ReleaseForm(v)
	return ok && f == n
}
