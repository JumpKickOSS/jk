package release

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/ci"
)

// The project record's side of the form (docs/design/project-form.md): when a form move may write
// into a project, and the errors and the notice it says.

// FrozenRefusal is the error of a job where jk may not write (why, UpdatesOff) that meets file at form,
// older than any this jk (version) reads as it is (ReadsSince): it would have to regenerate it.
func FrozenRefusal(file string, form int, why, version string) string {
	remedy := fmt.Sprintf("Run jk lock with jk %s (it writes here too), or turn updates on, and commit what it rewrites", version)
	if ci.Cause(why) {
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

// AgentsNewerRefusal is jk agents' refusal of a wiring a newer jk wrote: file (a project's
// AGENTS.md or lock, or the home's agents.json) at form, newer than this jk (version) reads. call
// is the command asked (jk agents, with -R or -g); root, for a project, where it is run again so
// that jk updates itself first (the client's check reads the project it runs in, -C included).
func AgentsNewerRefusal(file string, form int, version, root, call string) string {
	remedy := "update jk (jk self update) and run " + call + " again"
	if root != "" {
		remedy = "run jk -C " + root + strings.TrimPrefix(call, "jk") + ", which updates jk first"
	}
	return fmt.Sprintf("%s is at form %d and this jk (%s) reads form %d at most: %s", file, form, version, Form, remedy)
}

// NewerFrozen is the error of a form newer than this jk's (version) reads where jk does not update
// itself (why: UpdatesOff's answer, "offline (…)", or why this jk may not update its home), each
// cause with its own remedy.
func NewerFrozen(file string, form int, version, why string) string {
	var remedy string
	switch {
	case ci.Cause(why):
		// Reached only by a jk that cannot choose a release here (not installed in its home).
		remedy = fmt.Sprintf("Install jk in the pipeline with its installer, which then runs the release that reads form %d, or pin a jk that reads it", form)
	case strings.HasPrefix(why, "auto-update is off"):
		remedy = fmt.Sprintf("Install a jk that reads form %d (jk self update does), or turn updates on, and run the command again", form)
	case strings.HasPrefix(why, "offline"):
		remedy = fmt.Sprintf("Run the command again online, or install a jk that reads form %d", form)
	default:
		remedy = fmt.Sprintf("Run the jk installed in the home, or install a jk that reads form %d, and run the command again", form)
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

// NoReleaseYet is the error of an older jk (version) that met form in file when no release this
// machine knows of writes form or a newer one: the home's last check was at checked (zero: never),
// and failed for failed ("" it did not).
func NoReleaseYet(file string, form int, version string, checked time.Time, failed string, now time.Time) string {
	last := "never checked"
	switch {
	case !checked.IsZero() && failed != "":
		last = "the last check, " + ago(now.Sub(checked)) + ", failed: " + failed
	case !checked.IsZero():
		last = "last checked " + ago(now.Sub(checked))
	}
	return fmt.Sprintf("%s is at form %d and this jk (%s) reads form %d at most, and no release writes form %d yet (%s): the jk that wrote it is newer than any released; use that jk",
		file, form, version, Form, form, last)
}

// RefusedRelease is the error of an older jk (version) that met form in file when the release that
// writes it (r) is refused on this machine, or set aside after a failed trial.
func RefusedRelease(file string, form int, version string, r Refusal, now time.Time) string {
	return fmt.Sprintf("%s is at form %d and this jk (%s) reads form %d at most; jk %s, which writes it, is refused on this machine since %s (%s): jk self update %s installs it all the same",
		file, form, version, Form, r.Version, ago(now.Sub(r.At)), r.Why, r.Version)
}

// ago is d as a person says it: "just now", "12 min ago", "3 h ago", "2 days ago".
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d/time.Hour))
	}
	return fmt.Sprintf("%d days ago", int(d/(24*time.Hour)))
}

// FormCode is the diagnostic code of a form move's notice, its warnings and its refusals.
const FormCode = "core:form"

// MovedNotice is the notice line of a form move: files rewritten for this jk's form; removed, what
// was taken out of files this jk no longer writes ("old.md", "jk's entry in x.json"); left, the
// files it no longer writes and left as a person edited them, each with why. Each list names four
// at most (three and a count past that); the job's facts name every one.
func MovedNotice(files, removed, left []string, version string) string {
	them := "them"
	if len(files)+len(removed) == 1 {
		them = "it"
	}
	msg := fmt.Sprintf("rewrote %s for form %d (jk %s)", shortList(files), Form, version)
	if len(removed) > 0 {
		msg += ", removed " + shortList(removed)
	}
	if len(left) > 0 {
		msg += ", left " + shortList(left)
	}
	return msg + ": commit " + them
}

// shortList is names joined by ", ", or the first three and how many more past four.
func shortList(names []string) string {
	list := names
	if len(list) > 4 {
		list = append(append([]string(nil), list[:3]...), fmt.Sprintf("%d more", len(names)-3))
	}
	return strings.Join(list, ", ")
}

// Reaches reports whether release v writes form n or a newer one, by the index: a jk of it reads
// a project of form n as it is or brings it forward (upgrade only). A release the index does not
// name (or no index) reaches nothing it can vouch for.
func (ix *Index) Reaches(v string, n int) bool {
	f, ok := ix.ReleaseForm(v)
	return ok && f >= n
}

// FormCheckEvery is how often a form's update may ask the release site, per home: within it, the
// home's last check answers.
const FormCheckEvery = 10 * time.Minute

// FormStage is what StageForForm found.
type FormStage struct {
	// Staged is a release that reaches the form, staged: ready for the swap.
	Staged string
	// Refused, when set, is the release that reaches the form, refused or set aside here.
	Refused *Refusal
	// Checked is the home's last check, and CheckFailed why it failed ("" it did not), when no
	// release reaches the form.
	Checked     time.Time
	CheckFailed string
}

// StageForForm stages a release that reaches form for u's home, as the background update stages
// one (u.Check, recorded with RecordCheck): a staged release
// that reaches it is taken as it is; a refused or set-aside one is answered before any request;
// and the site is asked at most once per FormCheckEvery, the last check answering in between.
func StageForForm(ctx context.Context, u *Updater, form int, now time.Time) (FormStage, error) {
	home := u.Config.Home.dir
	reached := func() (FormStage, bool) {
		ix := KeptIndex(home)
		if s := Staged(home); s != "" && ix.Reaches(s, form) {
			return FormStage{Staged: s}, true
		}
		deferred := Deferred(home, now)
		for _, r := range append(Refusals(home), Deferrals(home)...) {
			if ix.Reaches(r.Version, form) && (slices.Contains(Refused(home), r.Version) || slices.Contains(deferred, r.Version)) {
				return FormStage{Refused: &r}, true
			}
		}
		return FormStage{}, false
	}
	if st, ok := reached(); ok {
		return st, nil
	}
	if last := LastCheck(home, now); !last.At.IsZero() && now.Sub(last.At) < FormCheckEvery {
		return FormStage{Checked: last.At, CheckFailed: last.Why}, nil
	}
	_, err := u.Check(ctx)
	if ctx.Err() != nil {
		return FormStage{}, ctx.Err()
	}
	RecordCheck(u.Config.Home, now, err)
	if st, ok := reached(); ok {
		return st, nil
	}
	st := FormStage{Checked: now}
	if err != nil {
		st.CheckFailed = err.Error()
	}
	return st, nil
}

// SelectedNotice is the one line a client says when it runs another release (sel) for the
// project's form, the home's current version being installed. A choice that did not verify the
// release index itself says when the home last did ("never": no verified index here), so a person
// sees how old the withdrawals it went by are.
func SelectedNotice(sel Selection, form int, installed string) string {
	msg := fmt.Sprintf("jk %s runs this project (form %d); installed %s", sel.Version, form, installed)
	if !sel.CheckedNow {
		msg += "; withdrawals last checked " + WithdrawalsCheckedText(sel.LastChecked)
	}
	return msg
}

// WithdrawalsCheckedText is when withdrawals were last checked as a person reads it: local time to
// the minute, or "never".
func WithdrawalsCheckedText(at time.Time) string {
	if at.IsZero() {
		return "never"
	}
	return at.Local().Format("2006-01-02 15:04")
}

// SelectedRunFailed is the error of a client (version) that chose jk v for form in file and could
// not run it (why).
func SelectedRunFailed(file string, form int, version, v string, why error) string {
	return fmt.Sprintf("%s is at form %d and this jk (%s) reads %s; running jk %s, which reads it, failed: %v", file, form, version, readsRange(), v, why)
}

// readsRange is the forms this jk reads as they are, as a person says it.
func readsRange() string {
	if ReadsSince == Form {
		return fmt.Sprintf("form %d alone", Form)
	}
	return fmt.Sprintf("forms %d to %d", ReadsSince, Form)
}

// SelectRefusal is the error of a client (version) that may not write the project's files and met
// form in file, which it does not read as it is, when no release could run in its place (err, from
// SelectForForm): a retired form, no release that reads it, none installed where nothing is fetched
// (the refusals of a frozen job, naming the release that would), or the choice's own failure.
func SelectRefusal(file string, form int, version string, err error, now time.Time) string {
	newer := form > Form
	var re *RetiredError
	var nr *NoReaderError
	var fo *FetchOffError
	switch {
	case errors.As(err, &re):
		return file + ": " + re.Error()
	case errors.As(err, &nr) && newer:
		return NoReleaseYet(file, form, version, nr.Checked, nr.CheckFailed, now)
	case errors.As(err, &nr):
		last := "never checked"
		if !nr.Checked.IsZero() {
			last = "last checked " + ago(now.Sub(nr.Checked))
		}
		return fmt.Sprintf("%s is at form %d, older than any this jk (%s) reads as it is (form %d on), and no release reads it (%s): run jk locally and commit the regenerated files",
			file, form, version, ReadsSince, last)
	case errors.As(err, &fo) && strings.HasPrefix(fo.Why, "fetching"):
		return fmt.Sprintf("%s is at form %d and this jk (%s) reads %s; %s. Run the command again online", file, form, version, readsRange(), fo.Why)
	case errors.As(err, &fo):
		msg := FrozenRefusal(file, form, fo.Why, version)
		if newer {
			msg = NewerFrozen(file, form, version, fo.Why)
		}
		if fo.Would != "" {
			msg += fmt.Sprintf(" (jk %s reads form %d)", fo.Would, form)
		}
		return msg
	}
	return fmt.Sprintf("%s is at form %d and this jk (%s) reads %s; choosing the jk that reads it failed: %v", file, form, version, readsRange(), err)
}

// RerunUnread is the error of a jk (version) another jk ran again for a project's form (rerun:
// JK_FORM_RERUN), updated to or chosen, that does not read every record of the project as it is
// either (records: each file with its form, "jk-lock.toml at form 3"): it never updates or chooses
// again, so the run ends here, on every platform, with no nested run.
func RerunUnread(records []string, rerun, version string) string {
	return fmt.Sprintf("%s; jk %s, which another jk ran for form %s, reads %s: run jk locally and commit the regenerated files, or install a jk that reads them",
		strings.Join(records, " and "), version, rerun, readsRange())
}

// MemberRefusalFrozen is the error of a group root's member of a form this jk (version) does not
// read, where jk may not write (CI, the off switch): the member's own run chooses its release.
func MemberRefusalFrozen(file string, form int, version, member string) string {
	return fmt.Sprintf("%s is at form %d and this jk (%s) reads %s: run the command in the member itself (jk -C %s ...), where jk runs the release that reads it",
		file, form, version, readsRange(), member)
}
