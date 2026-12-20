package ci

import "testing"

func TestDetect(t *testing.T) {
	for v, want := range map[string]bool{"": false, "0": false, "false": false, "FALSE": false, " False ": false,
		"true": true, "1": true, "yes": true, "no": false, "OFF": false, "TRUE": true, "github": true} {
		if _, got := Detect(func(string) string { return v }); got != want {
			t.Errorf("CI=%q: %v, want %v", v, got, want)
		}
	}
	// Every well-known CI, alone, by the variable it sets; CI first when several are set.
	for _, c := range []struct {
		env   map[string]string
		cause string
	}{
		{map[string]string{}, ""},
		{map[string]string{"JENKINS_URL": "http://ci/"}, "JENKINS_URL=http://ci/"},
		{map[string]string{"BUILD_NUMBER": "17"}, ""}, // too generic a name: a local script sets it
		{map[string]string{"TF_BUILD": "True"}, "TF_BUILD=True"},
		{map[string]string{"TEAMCITY_VERSION": "2025.1"}, "TEAMCITY_VERSION=2025.1"},
		{map[string]string{"CODEBUILD_BUILD_ID": "p:1"}, "CODEBUILD_BUILD_ID=p:1"},
		{map[string]string{"GITHUB_ACTIONS": "true"}, "GITHUB_ACTIONS=true"},
		{map[string]string{"GITLAB_CI": "true"}, "GITLAB_CI=true"},
		{map[string]string{"BUILDKITE": "true"}, "BUILDKITE=true"},
		{map[string]string{"CIRCLECI": "true"}, "CIRCLECI=true"},
		{map[string]string{"TRAVIS": "true"}, "TRAVIS=true"},
		{map[string]string{"BITBUCKET_BUILD_NUMBER": "3"}, "BITBUCKET_BUILD_NUMBER=3"},
		{map[string]string{"DRONE": "true"}, "DRONE=true"},
		{map[string]string{"APPVEYOR": "True"}, "APPVEYOR=True"},
		{map[string]string{"CONTINUOUS_INTEGRATION": "1"}, "CONTINUOUS_INTEGRATION=1"},
		{map[string]string{"TF_BUILD": "false"}, ""},
		{map[string]string{"CI": "true", "GITHUB_ACTIONS": "true"}, "CI=true"},
		{map[string]string{"CI": "false", "GITHUB_ACTIONS": "true"}, "GITHUB_ACTIONS=true"},
	} {
		cause, ci := Detect(func(k string) string { return c.env[k] })
		if cause != c.cause || ci != (c.cause != "") {
			t.Errorf("%v: %q %v, want %q", c.env, cause, ci, c.cause)
		}
		if c.cause != "" && !Cause(cause) {
			t.Errorf("Cause(%q) false", cause)
		}
	}
	for _, why := range []string{"", "auto-update is off (JK_AUTO_UPDATE)", "offline (JK_OFFLINE, or [config] offline)", "JK_AUTO_UPDATE=0"} {
		if Cause(why) {
			t.Errorf("Cause(%q) true", why)
		}
	}
}
