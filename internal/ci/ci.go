// Package ci answers "is this run a CI's" from an environment: the one reading every part of jk
// uses (updates and implicit writes, output modes, the cache budget, remote-cache writes, the
// format pass ahead of jk guard). It imports nothing of jk's, so the lowest packages can use it.
package ci

import "strings"

// Vars are the environment variables that say a run is a CI's: CI itself, which most set, then
// the well-known CIs' own, for those that set no CI (Jenkins, Azure Pipelines, TeamCity, CodeBuild)
// or let a job unset it. Each counts when set to anything but empty, 0, false, no or off (in any
// case). BUILD_NUMBER is not one: too generic a name, a local script sets it.
var Vars = []string{"CI", "CONTINUOUS_INTEGRATION", "GITHUB_ACTIONS", "GITLAB_CI", "BUILDKITE", "CIRCLECI",
	"TRAVIS", "BITBUCKET_BUILD_NUMBER", "DRONE", "APPVEYOR", "TF_BUILD", "TEAMCITY_VERSION", "CODEBUILD_BUILD_ID",
	"JENKINS_URL"}

// Detect reports whether the environment says this is a CI run, and the cause as NAME=value: the
// first of Vars that is set (to anything but empty, 0, false, no or off). The background update
// counts it as its off switch; the project form's Frozen counts it as no implicit write.
func Detect(getenv func(string) string) (cause string, on bool) {
	for _, k := range Vars {
		v := strings.TrimSpace(getenv(k))
		switch strings.ToLower(v) {
		case "", "0", "false", "no", "off":
			continue
		}
		return k + "=" + v, true
	}
	return "", false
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
