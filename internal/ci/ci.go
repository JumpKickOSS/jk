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
//     (HostedVars, each with its test in PullRequest, told on every integration the CI offers),
//     never CI or CONTINUOUS_INTEGRATION alone.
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

// A CI's pull-request test, by its own documented variables, and whether the CI is hosted: its
// runner sets a variable of its own on every job and its pull-request (or merge request) runs set
// a variable jk tests, on every integration the CI offers. What jk does more of on a CI needs
// both, so only a hosted row's variable is evidence (HostedVars). Every row's test counts in
// PullRequest, hosted or not: a pull request's run never does more, whatever the settings say.
// CI and CONTINUOUS_INTEGRATION are no CI's own (anyone sets them: a coding agent's verification
// build does). Out of the table, and in Vars for what jk refrains from: JENKINS_URL (a developer
// exports it for the Jenkins CLI; CHANGE_ID is a multibranch pipeline's alone), TEAMCITY_VERSION
// (teamcity.pullRequest.number is a parameter of the Pull Requests build feature a project must
// add, not an environment variable).
type pullRequestCI struct {
	name        string                         // the variable only that CI's runner sets
	hosted      bool                           // whether name is evidence for doing more
	pullRequest func(func(string) string) bool // whether the run is a pull or merge request's
}

var pullRequestCIs = []pullRequestCI{
	// GitHub Actions, "Variables reference" and "Events that trigger workflows"
	// (docs.github.com/en/actions/reference/workflows-and-actions/variables): GITHUB_ACTIONS is
	// "Always set to true"; the events pull_request, pull_request_target, pull_request_review and
	// pull_request_review_comment. Not merge_group (the merge queue's tested merge), workflow_run
	// or issue_comment.
	{"GITHUB_ACTIONS", true, func(g func(string) string) bool {
		return strings.HasPrefix(g("GITHUB_EVENT_NAME"), "pull_request")
	}},
	// GitLab, "Predefined CI/CD variables reference" and "Specify when jobs run with rules"
	// (docs.gitlab.com/ci/variables/predefined_variables/): GITLAB_CI is available "for all jobs";
	// merge_request_event covers merge request, merged results and merge train pipelines, whose
	// CI_MERGE_REQUEST_* are set; external_pull_request_event a GitHub pull request's, whose
	// CI_EXTERNAL_PULL_REQUEST_* are set.
	{"GITLAB_CI", true, func(g func(string) string) bool {
		src := g("CI_PIPELINE_SOURCE")
		return src == "merge_request_event" || src == "external_pull_request_event" ||
			given(g("CI_MERGE_REQUEST_IID")) || given(g("CI_MERGE_REQUEST_SOURCE_BRANCH_NAME")) || given(g("CI_EXTERNAL_PULL_REQUEST_IID"))
	}},
	// Buildkite, "Environment variables" (buildkite.com/docs/pipelines/configure/environment-variables):
	// BUILDKITE is "Always true"; BUILDKITE_PULL_REQUEST the number, "false if not a pull request".
	{"BUILDKITE", true, func(g func(string) string) bool { return numberOrFalse(g("BUILDKITE_PULL_REQUEST")) }},
	// CircleCI, "Project values and variables" (circleci.com/docs/reference/variables/):
	// CIRCLE_PULL_REQUEST is GitHub OAuth's and Bitbucket Cloud's only, CIRCLE_PR_NUMBER "Only
	// available on forked PRs"; a GitHub App or GitLab pipeline's pull request sets none (the
	// support article "$CIRCLE_PULL_REQUEST is missing from my Pull Request": "will not be
	// present"). Not hosted: its pull requests are not always told.
	{"CIRCLECI", false, func(g func(string) string) bool {
		return given(g("CIRCLE_PULL_REQUEST")) || given(g("CIRCLE_PULL_REQUESTS")) || given(g("CIRCLE_PR_NUMBER"))
	}},
	// Travis CI, "Environment Variables" (docs.travis-ci.com/user/environment-variables/):
	// TRAVIS=true; TRAVIS_PULL_REQUEST the number, "false if it's not a pull request";
	// TRAVIS_EVENT_TYPE one of push, pull_request, api, cron.
	{"TRAVIS", true, func(g func(string) string) bool {
		return numberOrFalse(g("TRAVIS_PULL_REQUEST")) || g("TRAVIS_EVENT_TYPE") == "pull_request"
	}},
	// Bitbucket Pipelines, "Variables and secrets" (support.atlassian.com/bitbucket-cloud/docs/variables-and-secrets/):
	// BITBUCKET_BUILD_NUMBER in "All pipelines"; BITBUCKET_PR_ID "Only pipelines targeting a pull request".
	{"BITBUCKET_BUILD_NUMBER", true, func(g func(string) string) bool { return given(g("BITBUCKET_PR_ID")) }},
	// Drone, "Reference" (docs.drone.io/pipeline/environment/reference/): DRONE=true;
	// DRONE_PULL_REQUEST the number, "If the build is not a pull request the variable is empty";
	// DRONE_BUILD_EVENT one of push, pull_request, promote, rollback, tag, cron, custom.
	{"DRONE", true, func(g func(string) string) bool {
		return given(g("DRONE_PULL_REQUEST")) || g("DRONE_BUILD_EVENT") == "pull_request"
	}},
	// AppVeyor, "Environment variables" (appveyor.com/docs/environment-variables/): APPVEYOR "True
	// (true on Ubuntu image)"; APPVEYOR_PULL_REQUEST_NUMBER the "Pull (Merge) Request number".
	{"APPVEYOR", true, func(g func(string) string) bool { return given(g("APPVEYOR_PULL_REQUEST_NUMBER")) }},
	// Azure Pipelines, "Predefined variables" (learn.microsoft.com/azure/devops/pipelines/build/variables):
	// TF_BUILD True when a build task runs the script; Build.Reason PullRequest (a branch policy's
	// build, a GitHub pull request's validation); System.PullRequest.PullRequestId and
	// PullRequestNumber the pull request's; System.PullRequest.IsFork True for a fork's, else False.
	{"TF_BUILD", true, func(g func(string) string) bool {
		return strings.EqualFold(g("BUILD_REASON"), "PullRequest") || given(g("SYSTEM_PULLREQUEST_PULLREQUESTID")) ||
			given(g("SYSTEM_PULLREQUEST_PULLREQUESTNUMBER")) || set(strings.TrimSpace(g("SYSTEM_PULLREQUEST_ISFORK")))
	}},
	// AWS CodeBuild, "Environment variables in build environments" and "WebhookFilter"
	// (docs.aws.amazon.com/codebuild/latest/userguide/build-env-ref-env-vars.html):
	// CODEBUILD_WEBHOOK_EVENT the triggering event (PULL_REQUEST_CREATED, _UPDATED, _CLOSED,
	// _REOPENED, _MERGED); CODEBUILD_WEBHOOK_TRIGGER pr/<number> for a pull request's (GitHub,
	// GitHub Enterprise Server, Bitbucket); CODEBUILD_SOURCE_VERSION pr/<number> for a GitHub one's.
	{"CODEBUILD_BUILD_ID", true, func(g func(string) string) bool {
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
	var out []string
	for _, h := range pullRequestCIs {
		if h.hosted {
			out = append(out, h.name)
		}
	}
	return out
}

// PullRequest reports whether the environment is a pull or merge request's run of any CI jk
// knows the signal of, whichever CI's own variable is set or not: such a run never does more.
func PullRequest(getenv func(string) string) bool {
	for _, h := range pullRequestCIs {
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

// Name is the variable Detect found, "" for none: its name alone, as a value may carry a login
// (JENKINS_URL).
func Name(getenv func(string) string) string {
	cause, _ := Detect(getenv)
	name, _, _ := strings.Cut(cause, "=")
	return name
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
