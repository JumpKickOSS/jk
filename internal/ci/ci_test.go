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

// Declared reads the CI variable alone, with Detect's truthiness: a CI's own variable is no
// declaration (a developer may export it for another tool).
func TestDeclared(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want bool
	}{
		{nil, false},
		{map[string]string{"CI": "true"}, true},
		{map[string]string{"CI": " Yes "}, true},
		{map[string]string{"CI": "github"}, true},
		{map[string]string{"CI": "FALSE"}, false},
		{map[string]string{"CI": "no"}, false},
		{map[string]string{"CI": "off"}, false},
		{map[string]string{"CI": "0"}, false},
		{map[string]string{"JENKINS_URL": "http://ci/"}, false},
		{map[string]string{"GITHUB_ACTIONS": "true"}, false},
		{map[string]string{"CI": "false", "GITHUB_ACTIONS": "true"}, false},
	} {
		if got := Declared(func(k string) string { return c.env[k] }); got != c.want {
			t.Errorf("%v: %v, want %v", c.env, got, c.want)
		}
	}
}

// Hosted takes only a CI runner's own variable as evidence, with Detect's truthiness: CI,
// CONTINUOUS_INTEGRATION and JENKINS_URL alone are none (an agent's verification build, a
// developer's shell set them).
func TestHosted(t *testing.T) {
	for _, c := range []struct {
		env   map[string]string
		cause string
	}{
		{nil, ""},
		{map[string]string{"CI": "true"}, ""},
		{map[string]string{"CONTINUOUS_INTEGRATION": "1"}, ""},
		{map[string]string{"JENKINS_URL": "http://ci/"}, ""},
		{map[string]string{"BUILD_NUMBER": "17"}, ""},
		{map[string]string{"CI": "true", "GITHUB_ACTIONS": "true"}, "GITHUB_ACTIONS=true"},
		{map[string]string{"GITHUB_ACTIONS": "false"}, ""},
		{map[string]string{"GITLAB_CI": "true"}, "GITLAB_CI=true"},
		{map[string]string{"BUILDKITE": "true"}, "BUILDKITE=true"},
		{map[string]string{"CIRCLECI": "true"}, ""}, // a GitHub App or GitLab pipeline's pull request sets no variable
		{map[string]string{"TRAVIS": "true"}, "TRAVIS=true"},
		{map[string]string{"BITBUCKET_BUILD_NUMBER": "3"}, "BITBUCKET_BUILD_NUMBER=3"},
		{map[string]string{"DRONE": "true"}, "DRONE=true"},
		{map[string]string{"APPVEYOR": "True"}, "APPVEYOR=True"},
		{map[string]string{"TF_BUILD": " True "}, "TF_BUILD=True"},
		{map[string]string{"TEAMCITY_VERSION": "2025.1"}, ""}, // no pull-request signal by default
		{map[string]string{"CODEBUILD_BUILD_ID": "p:1"}, "CODEBUILD_BUILD_ID=p:1"},
		{map[string]string{"JENKINS_URL": "http://ci/", "TF_BUILD": "off"}, ""},
	} {
		cause, on := Hosted(func(k string) string { return c.env[k] })
		if cause != c.cause || on != (c.cause != "") {
			t.Errorf("%v: %q %v, want %q", c.env, cause, on, c.cause)
		}
	}
	// Every hosted name is one of Vars: what jk does more of, it also refrains from.
	for _, h := range HostedVars() {
		if !Cause(h + "=1") {
			t.Errorf("%s is not in Vars", h)
		}
	}
}

// Each CI's pull-request runs and its others, by the CI's own documented variables (the doc page
// is named at its row in ci.go). A CI in the table without a case here fails: what jk does more of
// needs the CI's pull-request test.
var pullRequestCases = map[string]struct{ pr, not []map[string]string }{
	"GITHUB_ACTIONS": {
		pr: []map[string]string{{"GITHUB_EVENT_NAME": "pull_request"}, {"GITHUB_EVENT_NAME": "pull_request_target"},
			{"GITHUB_EVENT_NAME": "pull_request_review"}, {"GITHUB_EVENT_NAME": "pull_request_review_comment"}},
		not: []map[string]string{{"GITHUB_EVENT_NAME": "push"}, {"GITHUB_EVENT_NAME": "merge_group"}, {"GITHUB_EVENT_NAME": "workflow_dispatch"},
			{"GITHUB_EVENT_NAME": "workflow_run"}, {"GITHUB_EVENT_NAME": "issue_comment"}, {"GITHUB_EVENT_NAME": "schedule"}},
	},
	"GITLAB_CI": {
		pr: []map[string]string{{"CI_PIPELINE_SOURCE": "merge_request_event"}, {"CI_PIPELINE_SOURCE": "external_pull_request_event"},
			{"CI_MERGE_REQUEST_IID": "7"}, {"CI_MERGE_REQUEST_SOURCE_BRANCH_NAME": "topic"}, {"CI_EXTERNAL_PULL_REQUEST_IID": "3"}},
		not: []map[string]string{{"CI_PIPELINE_SOURCE": "push"}, {"CI_PIPELINE_SOURCE": "schedule"}, {"CI_PIPELINE_SOURCE": "web"},
			{"CI_PIPELINE_SOURCE": "parent_pipeline"}},
	},
	"BUILDKITE": {
		pr:  []map[string]string{{"BUILDKITE_PULL_REQUEST": "12"}},
		not: []map[string]string{{"BUILDKITE_PULL_REQUEST": "false", "BUILDKITE_PULL_REQUEST_REPO": ""}, {}},
	},
	"CIRCLECI": {
		pr: []map[string]string{{"CIRCLE_PULL_REQUEST": "https://github.com/o/r/pull/1"},
			{"CIRCLE_PULL_REQUESTS": "https://github.com/o/r/pull/1,https://github.com/o/r/pull/2"}, {"CIRCLE_PR_NUMBER": "1"}},
		not: []map[string]string{{"CIRCLE_BRANCH": "main"}},
	},
	"TRAVIS": {
		pr: []map[string]string{{"TRAVIS_PULL_REQUEST": "4"}, {"TRAVIS_EVENT_TYPE": "pull_request"}},
		not: []map[string]string{{"TRAVIS_PULL_REQUEST": "false", "TRAVIS_EVENT_TYPE": "push"},
			{"TRAVIS_PULL_REQUEST": "false", "TRAVIS_EVENT_TYPE": "cron"}, {"TRAVIS_PULL_REQUEST": "false", "TRAVIS_EVENT_TYPE": "api"}},
	},
	"BITBUCKET_BUILD_NUMBER": {
		pr:  []map[string]string{{"BITBUCKET_PR_ID": "9"}},
		not: []map[string]string{{"BITBUCKET_BRANCH": "main"}},
	},
	"DRONE": {
		pr: []map[string]string{{"DRONE_PULL_REQUEST": "5"}, {"DRONE_BUILD_EVENT": "pull_request"}},
		not: []map[string]string{{"DRONE_BUILD_EVENT": "push", "DRONE_PULL_REQUEST": ""}, {"DRONE_BUILD_EVENT": "tag"},
			{"DRONE_BUILD_EVENT": "promote"}, {"DRONE_BUILD_EVENT": "cron"}},
	},
	"APPVEYOR": {
		pr:  []map[string]string{{"APPVEYOR_PULL_REQUEST_NUMBER": "2"}},
		not: []map[string]string{{"APPVEYOR_REPO_BRANCH": "main"}},
	},
	"TF_BUILD": {
		pr: []map[string]string{{"BUILD_REASON": "PullRequest"}, {"SYSTEM_PULLREQUEST_PULLREQUESTID": "17"},
			{"SYSTEM_PULLREQUEST_PULLREQUESTNUMBER": "17"}, {"SYSTEM_PULLREQUEST_ISFORK": "True"}},
		not: []map[string]string{{"BUILD_REASON": "IndividualCI", "SYSTEM_PULLREQUEST_ISFORK": "False"}, {"BUILD_REASON": "Manual"},
			{"BUILD_REASON": "BatchedCI"}, {"BUILD_REASON": "Schedule"}, {"BUILD_REASON": "BuildCompletion"}},
	},
	"CODEBUILD_BUILD_ID": {
		pr: []map[string]string{{"CODEBUILD_WEBHOOK_EVENT": "PULL_REQUEST_CREATED"}, {"CODEBUILD_WEBHOOK_EVENT": "PULL_REQUEST_UPDATED"},
			{"CODEBUILD_WEBHOOK_EVENT": "PULL_REQUEST_REOPENED"}, {"CODEBUILD_WEBHOOK_EVENT": "PULL_REQUEST_MERGED"},
			{"CODEBUILD_WEBHOOK_EVENT": "PULL_REQUEST_CLOSED"}, {"CODEBUILD_SOURCE_VERSION": "pr/8"}, {"CODEBUILD_WEBHOOK_TRIGGER": "pr/8"}},
		not: []map[string]string{{"CODEBUILD_WEBHOOK_EVENT": "PUSH", "CODEBUILD_SOURCE_VERSION": "abc123", "CODEBUILD_WEBHOOK_TRIGGER": "branch/main"},
			{"CODEBUILD_WEBHOOK_EVENT": "RELEASED", "CODEBUILD_WEBHOOK_TRIGGER": "tag/v1"}, {"CODEBUILD_SOURCE_VERSION": "main"}},
	},
}

func TestEveryHostedCIHasItsPullRequestTest(t *testing.T) {
	for _, h := range pullRequestCIs {
		c, ok := pullRequestCases[h.name]
		if h.pullRequest == nil || !ok || len(c.pr) == 0 || len(c.not) == 0 {
			t.Errorf("%s: a CI without a pull-request test and its cases", h.name)
			continue
		}
		for _, env := range c.pr {
			if !h.pullRequest(func(k string) string { return env[k] }) || !PullRequest(func(k string) string { return env[k] }) {
				t.Errorf("%s: %v is a pull request's run", h.name, env)
			}
		}
		for _, env := range c.not {
			if PullRequest(func(k string) string { return env[k] }) {
				t.Errorf("%s: %v is no pull request's run", h.name, env)
			}
		}
	}
	if len(pullRequestCases) != len(pullRequestCIs) {
		t.Errorf("%d cases for %d CIs", len(pullRequestCases), len(pullRequestCIs))
	}
	// A CI out of the hosted table still tells its pull requests: they never upload, even under
	// JK_CACHE_REMOTE_WRITE=1.
	if _, on := Hosted(func(k string) string { return map[string]string{"CIRCLECI": "true"}[k] }); on {
		t.Error("CircleCI is hosted: its GitHub App and GitLab pipelines' pull requests set no variable")
	}
	if !PullRequest(func(k string) string { return map[string]string{"CIRCLECI": "true", "CIRCLE_PR_NUMBER": "3"}[k] }) {
		t.Error("CircleCI's pull-request signal no longer counts")
	}
	// The pull-request rule outranks the CI's own variable: any CI's signal counts, set alone.
	if !PullRequest(func(k string) string { return map[string]string{"CI": "true", "BITBUCKET_PR_ID": "1"}[k] }) {
		t.Error("a pull request's signal without its CI's variable")
	}
}
