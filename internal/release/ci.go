package release

import "strings"

// CIVars are the environment variables that say a run is a CI's: CI itself, which most set, then
// the well-known CIs' own, for those that set no CI (Jenkins, Azure Pipelines, TeamCity, CodeBuild)
// or let a job unset it. Each counts when set to anything but empty, 0 or false (in any case).
// BUILD_NUMBER is Jenkins' (a local script that sets it is taken for a CI too).
var CIVars = []string{"CI", "CONTINUOUS_INTEGRATION", "GITHUB_ACTIONS", "GITLAB_CI", "BUILDKITE", "CIRCLECI",
	"TRAVIS", "BITBUCKET_BUILD_NUMBER", "DRONE", "APPVEYOR", "TF_BUILD", "TEAMCITY_VERSION", "CODEBUILD_BUILD_ID",
	"JENKINS_URL", "BUILD_NUMBER"}

// CISet reports whether the environment says this is a CI run, and the cause as NAME=value: the
// first of CIVars that is set (to anything but empty, 0 or false). The background update counts
// it as its off switch; the project form's Frozen counts it as no implicit write.
func CISet(getenv func(string) string) (string, bool) {
	for _, k := range CIVars {
		v := strings.TrimSpace(getenv(k))
		switch strings.ToLower(v) {
		case "", "0", "false":
			continue
		}
		return k + "=" + v, true
	}
	return "", false
}

// CICause reports whether why (UpdatesOff's answer, an update hold's) names CI as the cause: a
// CISet cause, NAME=value for a name of CIVars.
func CICause(why string) bool {
	name, _, ok := strings.Cut(why, "=")
	if !ok {
		return false
	}
	for _, k := range CIVars {
		if name == k {
			return true
		}
	}
	return false
}
