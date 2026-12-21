// Package ci answers "is this run a CI's" from an environment, with one truthiness for every
// variable (set to anything but empty, 0, false, no or off, in any case), in three answers:
//
//   - Detect, the wide answer: CI or any well-known CI's own variable (Vars). It is for what jk
//     refrains from on a CI: updating itself, writing project files by itself, rewriting
//     formatting ahead of jk guard (it checks instead). A variable a developer exports for
//     another reason (JENKINS_URL for the Jenkins CLI) only ever makes jk do less there.
//   - Declared, the CI variable itself. It is for what a person sees (output modes, glyphs),
//     which a developer's shell must not change by accident.
//   - Hosted, a real CI's evidence: a well-known CI's own variable (HostedVars), never CI or
//     CONTINUOUS_INTEGRATION alone. It is for what jk does more of on a CI: uploading to a shared
//     remote cache, the larger local cache budget. A coding agent sets CI=true for its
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

// HostedVars are the variables of Vars that only a CI's runner sets: Vars less CI and
// CONTINUOUS_INTEGRATION (anyone sets them: a coding agent's verification build does) and less
// JENKINS_URL (a developer exports it for the Jenkins CLI; a Jenkins job that should upload says
// so with jk's own setting).
var HostedVars = []string{"GITHUB_ACTIONS", "GITLAB_CI", "BUILDKITE", "CIRCLECI", "TRAVIS",
	"BITBUCKET_BUILD_NUMBER", "DRONE", "APPVEYOR", "TF_BUILD", "TEAMCITY_VERSION", "CODEBUILD_BUILD_ID"}

// Detect reports whether the environment says this is a CI run, and the cause as NAME=value: the
// first of Vars that is set (to anything but empty, 0, false, no or off). The background update
// counts it as its off switch; the project form's Frozen counts it as no implicit write.
func Detect(getenv func(string) string) (cause string, on bool) {
	return first(Vars, getenv)
}

// Hosted reports whether the environment holds a real CI's evidence (the third answer: see the
// package comment), and the cause as NAME=value: the first of HostedVars that is set.
func Hosted(getenv func(string) string) (cause string, on bool) {
	return first(HostedVars, getenv)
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
