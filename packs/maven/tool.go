package mavenpack

import (
	"regexp"

	"jumpkick.build/jk/packs/jvmtool"
)

// mavenTool is where Maven is found: the project's mvnw (mvnw.cmd on Windows), else mvn on PATH,
// MAVEN_HOME, M2_HOME, SDKMAN, mise, asdf, Homebrew, then the distributions' places. An install's
// version is read from its lib/maven-core-*.jar (running mvn --version needs a JDK and takes a
// second).
var mavenTool = jvmtool.Spec{
	Name: "maven", Exe: "mvn", Wrapper: "mvnw", WinExt: ".cmd",
	HomeVars:   []string{"MAVEN_HOME", "M2_HOME"},
	VersionJar: regexp.MustCompile(`^maven-core-(\d[^/]*)\.jar$`),
	Distro:     []string{"/usr/share/maven", "/opt/maven"},
}
