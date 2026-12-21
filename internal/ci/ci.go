// Package ci answers "is this run a CI's" from an environment, with one truthiness for every
// variable (set to anything but empty, 0, false, no or off, in any case), in three answers:
//
//   - Detect, the wide answer: CI or any well-known CI's own variable (Vars). It is for what jk
//     refrains from on a CI: updating itself, writing project files by itself, rewriting
//     formatting ahead of jk guard (it checks instead). A variable a developer exports for
//     another reason (JENKINS_URL for the Jenkins CLI) only ever makes jk do less there.
//   - Declared, the CI variable itself. It is for what a person sees (output modes, glyphs),
//     which a developer's shell must not change by accident.
//   - Hosted, a real CI's evidence: the own variable of a CI whose pull requests jk can tell
//     (HostedVars, each with its test in PullRequest), never CI or CONTINUOUS_INTEGRATION alone.
//     It is for what jk does more of on a CI: uploading to a shared remote cache, and never for
//     a pull request (PullRequest outranks everything). A coding agent sets CI=true for its
//     verification build on a laptop, where jk must be strict and plain and write nothing by
//     itself, but must not start filling the team's cache from a working tree.
//
// It imports nothing of jk's, so the lowest packages can use it.
package ci

import "strings"

// Vars are the environment variables that say a run is a CI's: CI itself, which most set, then
// the well-known CIs' own, for those that set no CI (Jenkins, Azure Pipelines, TeamCity, CodeBuild)
// or let a job unset it. Each counts when set to anything but empty, 0, false, no or off (in any
// case). BUILD_NUMBER is not one: too generic a name, a local script sets it.
var Vars = []string{"CI", "CONTINUOUS_INTEGRATION", "GITHUB_ACTIONS", "GITLAB_CI", "BUILDKITE", "CIRCLECI",
	"TRAVIS", "BITBUCKET_BUILD_NUMBER", "DRONE", "APPVEYOR", "TF_BUILD", "TEAMCITY_VERSION", "CODEBUILD_BUILD_ID",
	"JENKINS_URL"}

// A hosted CI is a CI whose runner sets a variable of its own and whose pull-request (or merge
// request) runs jk can tell: what jk does more of on a CI needs both, so a CI is in this table
// only with its pull-request test. CI and CONTINUOUS_INTEGRATION are no CI's own (anyone sets
// them: a coding agent's verification build does); JENKINS_URL is out (a developer exports it for
// the Jenkins CLI), and so is TEAMCITY_VERSION (TeamCity sets no pull-request variable by
// default). Both stay in Vars, for what jk refrains from.
type hostedCI struct {
	name        string                         // the variable only that CI's runner sets
	pullRequest func(func(string) string) bool // whether the run is a pull or merge request's
}

var hostedCIs = []hostedCI{
	// pull_request, pull_request_target, pull_request_review, pull_request_review_comment.
	{"GITHUB_ACTIONS", func(g func(string) string) bool { return strings.HasPrefix(g("GITHUB_EVENT_NAME"), "pull_request") }},
	{"GITLAB_CI", func(g func(string) string) bool {
		src := g("CI_PIPELINE_SOURCE")
		return src == "merge_request_event" || src == "external_pull_request_event" ||
			given(g("CI_MERGE_REQUEST_IID")) || given(g("CI_MERGE_REQUEST_SOURCE_BRANCH_NAME")) || given(g("CI_EXTERNAL_PULL_REQUEST_IID"))
	}},
	// The pull request's number, or false.
	{"BUILDKITE", func(g func(string) string) bool { return numberOrFalse(g("BUILDKITE_PULL_REQUEST")) }},
	{"CIRCLECI", func(g func(string) string) bool {
		return given(g("CIRCLE_PULL_REQUEST")) || given(g("CIRCLE_PULL_REQUESTS")) || given(g("CIRCLE_PR_NUMBER"))
	}},
	// The pull request's number, or false.
	{"TRAVIS", func(g func(string) string) bool {
		return numberOrFalse(g("TRAVIS_PULL_REQUEST")) || g("TRAVIS_EVENT_TYPE") == "pull_request"
	}},
	{"BITBUCKET_BUILD_NUMBER", func(g func(string) string) bool { return given(g("BITBUCKET_PR_ID")) }},
	{"DRONE", func(g func(string) string) bool {
		return given(g("DRONE_PULL_REQUEST")) || g("DRONE_BUILD_EVENT") == "pull_request"
	}},
	{"APPVEYOR", func(g func(string) string) bool { return given(g("APPVEYOR_PULL_REQUEST_NUMBER")) }},
	// Azure Pipelines.
	{"TF_BUILD", func(g func(string) string) bool {
		return strings.EqualFold(g("BUILD_REASON"), "PullRequest") || given(g("SYSTEM_PULLREQUEST_PULLREQUESTID")) ||
			given(g("SYSTEM_PULLREQUEST_PULLREQUESTNUMBER"))
	}},
	// PULL_REQUEST_CREATED, _UPDATED, _REOPENED, _MERGED, _CLOSED; a source version pr/<number>.
	{"CODEBUILD_BUILD_ID", func(g func(string) string) bool {
		return strings.HasPrefix(g("CODEBUILD_WEBHOOK_EVENT"), "PULL_REQUEST") || strings.HasPrefix(g("CODEBUILD_SOURCE_VERSION"), "pr/") ||
			strings.HasPrefix(g("CODEBUILD_WEBHOOK_TRIGGER"), "pr/")
	}},
}

// given: set to anything but blank.
func given(v string) bool { return strings.TrimSpace(v) != "" }

// numberOrFalse: a pull request's number, where the CI says false for none.
func numberOrFalse(v string) bool {
	v = strings.TrimSpace(v)
	return v != "" && !strings.EqualFold(v, "false")
}

// HostedVars are the hosted CIs' own variables, in their table's order.
func HostedVars() []string {
	out := make([]string, len(hostedCIs))
	for i, h := range hostedCIs {
		out[i] = h.name
	}
	return out
}

// PullRequest reports whether the environment is a pull or merge request's run of any CI jk
// knows the signal of, whichever CI's own variable is set or not: such a run never does more.
func PullRequest(getenv func(string) string) bool {
	for _, h := range hostedCIs {
		if h.pullRequest(getenv) {
			return true
		}
	}
	return false
}

// Detect reports whether the environment says this is a CI run, and the cause as NAME=value: the
// first of Vars that is set (to anything but empty, 0, false, no or off). The background update
// counts it as its off switch; the project form's Frozen counts it as no implicit write.
func Detect(getenv func(string) string) (cause string, on bool) {
	return first(Vars, getenv)
}

// Hosted reports whether the environment holds a real CI's evidence (the third answer: see the
// package comment), and the cause as NAME=value: the first of HostedVars that is set. It does not
// look at pull requests: the caller asks PullRequest, which outranks it.
func Hosted(getenv func(string) string) (cause string, on bool) {
	return first(HostedVars(), getenv)
}

func first(names []string, getenv func(string) string) (string, bool) {
	for _, k := range names {
		if v := strings.TrimSpace(getenv(k)); set(v) {
			return k + "=" + v, true
		}
	}
	return "", false
}

// Declared reports whether the CI variable itself says this is a CI run (what a person sees: see
// the package comment).
func Declared(getenv func(string) string) bool {
	return set(strings.TrimSpace(getenv("CI")))
}

// set is the one truthiness: anything but empty, 0, false, no or off, in any case.
func set(v string) bool {
	switch strings.ToLower(v) {
	case "", "0", "false", "no", "off":
		return false
	}
	return true
}

// Cause reports whether why (an update off switch's answer, an update hold's) names CI as the
// cause: a Detect cause, NAME=value for a name of Vars.
func Cause(why string) bool {
	name, _, ok := strings.Cut(why, "=")
	if !ok {
		return false
	}
	for _, k := range Vars {
		if name == k {
			return true
		}
	}
	return false
}
