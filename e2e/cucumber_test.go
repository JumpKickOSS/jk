package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestJavaCucumberRunners: the scenarios a TestNG runner class gives run beside other TestNG tests,
// a JUnit 4 runner's failed scenario is named by its titles, and a rerun command is printed only
// where it runs something. Cucumber and TestNG come from Maven Central: JK_E2E_NETWORK=1.
func TestJavaCucumberRunners(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("Cucumber and TestNG come from Maven Central: JK_E2E_NETWORK=1")
	}
	parallel(t, jvmSlots) // the rows make the envs, one after another in this slot
	const toml = "name = \"belly\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.test-dependencies]\ncucumber-java = \"io.cucumber:cucumber-java:7.31.0\"\n"
	for _, c := range []struct {
		name, deps string
		files      map[string]string
		want       []string
		// rerun is the selection the run prints, or "" where a feature file's scenarios have none.
		rerun string
	}{
		{"testng", "cucumber-testng = \"io.cucumber:cucumber-testng:7.31.0\"\ntestng = \"org.testng:testng:7.11.0\"\n", map[string]string{
			"src/test/java/cuc/RunTest.java":   "package cuc;\n\n@io.cucumber.testng.CucumberOptions(features = \"classpath:feat\", glue = \"cuc\")\npublic class RunTest extends io.cucumber.testng.AbstractTestNGCucumberTests {}\n",
			"src/test/java/cuc/PlainTest.java": "package cuc;\n\npublic class PlainTest {\n    @org.testng.annotations.Test\n    public void t() {}\n}\n",
		}, []string{"2 tests failed", "undefined one", "in rule"}, "cuc.RunTest#runScenario"},
		{"junit 4", "cucumber-junit = \"io.cucumber:cucumber-junit:7.31.0\"\njunit = \"junit:junit:4.13.2\"\n", map[string]string{
			"src/test/java/cuc/RunTest.java": "package cuc;\n\n@org.junit.runner.RunWith(io.cucumber.junit.Cucumber.class)\n@io.cucumber.junit.CucumberOptions(features = \"classpath:feat\", glue = \"cuc\")\npublic class RunTest {}\n",
		}, []string{"2 tests failed", "Belly.undefined one", "in rule"}, "cuc.RunTest"},
		{"cucumber.features", "cucumber-junit-platform-engine = \"io.cucumber:cucumber-junit-platform-engine:7.31.0\"\njunit-jupiter = \"6.0.1\"\n", map[string]string{
			"src/test/resources/junit-platform.properties": "cucumber.features=classpath:feat\ncucumber.glue=cuc\n",
		}, []string{"2 tests failed", "undefined one", "in rule"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := langEnv(t)
			cachedCentral(t, e)
			dir := t.TempDir()
			writeAll(t, filepath.Join(dir, "jk.toml"), toml+c.deps)
			writeAll(t, filepath.Join(dir, "src/test/java/cuc/Steps.java"), "package cuc;\n\npublic class Steps {\n    @io.cucumber.java.en.Given(\"I have {int} cukes\")\n    public void have(int n) {}\n\n    @io.cucumber.java.en.Then(\"fail\")\n    public void fail() {\n        throw new IllegalStateException(\"step failed\");\n    }\n}\n")
			writeAll(t, filepath.Join(dir, "src/test/resources/feat/a.feature"), "Feature: Belly\n  Scenario: few\n    Given I have 5 cukes\n  Scenario: undefined one\n    Given nobody defined this\n  Rule: r\n    Scenario: in rule\n      Given I have 5 cukes\n      Then fail\n")
			for path, text := range c.files {
				writeAll(t, filepath.Join(dir, path), text)
			}
			r := e.jk(dir, "--no-ansi", "test")
			said := r.stdout + r.stderr
			if r.code == 0 {
				t.Fatalf("jk test passed: %s", r)
			}
			for _, want := range c.want {
				if !strings.Contains(said, want) {
					t.Errorf("jk test does not say %q: %s", want, r)
				}
			}
			for _, not := range []string{"rO0AB", "classpath%3A"} {
				if strings.Contains(said, not) {
					t.Errorf("jk test says %q: %s", not, r)
				}
			}
			if c.rerun == "" {
				if strings.Contains(said, "jk test -S") {
					t.Errorf("a rerun command is printed that runs nothing: %s", r)
				}
				return
			}
			if !strings.Contains(said, "jk test -S "+c.rerun) {
				t.Errorf("jk test does not print the rerun of %s: %s", c.rerun, r)
			}
			r = e.jk(dir, "--no-ansi", "test", "-S", c.rerun)
			if !strings.Contains(r.stdout+r.stderr, "2 tests failed") {
				t.Errorf("the printed rerun does not run the scenarios: %s", r)
			}
		})
	}
}
