package main

import (
	"maps"
	"slices"
	"testing"
)

// A resolved tool's defaults (JK-BQD9D: jk gradle's GRADLE_USER_HOME under the caller's HOME) apply
// only where the caller left the variable unset, expand from the caller's environment, and are
// left out when a variable they name is unset; the tool's own env wins.
func TestWithEnvDefaults(t *testing.T) {
	defaults := map[string]string{"GRADLE_USER_HOME": "${HOME}/.gradle"}
	cases := []struct {
		name   string
		env    map[string]string
		caller map[string]string
		want   map[string]string
	}{
		{"a private HOME", nil, map[string]string{"HOME": "/work/home"}, map[string]string{"GRADLE_USER_HOME": "/work/home/.gradle"}},
		{"the caller's own", nil, map[string]string{"HOME": "/work/home", "GRADLE_USER_HOME": "/elsewhere"}, map[string]string{}},
		{"no HOME (a Windows shell)", nil, map[string]string{"USERPROFILE": `C:\Users\u`}, map[string]string{}},
		{"an empty HOME", nil, map[string]string{"HOME": ""}, map[string]string{}},
		{"an empty caller's value", nil, map[string]string{"HOME": "/h", "GRADLE_USER_HOME": ""}, map[string]string{"GRADLE_USER_HOME": "/h/.gradle"}},
		{"env set over it", map[string]string{"JAVA_HOME": "/jdk", "GRADLE_USER_HOME": "/tool"}, map[string]string{"HOME": "/h"}, map[string]string{"JAVA_HOME": "/jdk", "GRADLE_USER_HOME": "/tool"}},
		{"beside env", map[string]string{"JAVA_HOME": "/jdk"}, map[string]string{"HOME": "/h"}, map[string]string{"JAVA_HOME": "/jdk", "GRADLE_USER_HOME": "/h/.gradle"}},
	}
	for _, c := range cases {
		lookup := func(k string) (string, bool) { v, ok := c.caller[k]; return v, ok }
		got := withEnvDefaults(c.env, defaults, lookup)
		if got == nil {
			got = map[string]string{}
		}
		if !maps.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	env := map[string]string{"JAVA_HOME": "/jdk"}
	withEnvDefaults(env, defaults, func(string) (string, bool) { return "/h", true })
	if len(env) != 1 {
		t.Errorf("the tool's env was changed: %v", env)
	}
	if got := withEnvDefaults(nil, map[string]string{"MAVEN_OPTS": "-Duser.home=${HOME}"}, func(k string) (string, bool) {
		return map[string]string{"HOME": "/h"}[k], k == "HOME"
	}); got["MAVEN_OPTS"] != "-Duser.home=/h" {
		t.Errorf("MAVEN_OPTS: %v", got)
	}
}

func TestWithArgvDefaults(t *testing.T) {
	argv := []string{"/dist/bin/tool"}
	defaults := []string{"--home=${HOME}", "--other=${OTHER}", "--plain"}
	lookup := func(k string) (string, bool) { return "/h h", k == "HOME" }
	if got := withArgvDefaults(argv, defaults, lookup); !slices.Equal(got, []string{"/dist/bin/tool", "--home=/h h", "--plain"}) {
		t.Errorf("argv %q", got)
	}
	if len(argv) != 1 {
		t.Errorf("the resolved argv changed: %q", argv)
	}
}
