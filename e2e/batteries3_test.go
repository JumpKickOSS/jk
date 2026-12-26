package e2e

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Grails through jkd ([java.grails], docs/user/java/README.md): the grails-app/ tree is the
// module's (its Groovy compiled with Grails' AST transforms, which key on the grails-app/
// directories, its conf/ and views/ copied as resources), the Grails BOM pins the versions, and
// the grails-jar packager writes Spring Boot's executable jar with the Grails line in its
// manifest. The controller spec drives what Grails' transform gives a class under
// grails-app/controllers (params, flash, redirect), so it fails if the tree were not compiled as
// Grails sources. A no-op build replays the jar. Grails comes from Maven Central:
// JK_E2E_NETWORK=1.
func TestJavaGrails(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("Grails and its closure come from Maven Central: JK_E2E_NETWORK=1")
	}
	e := pluginEnv(t, "grails", nil)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), `name = "notes"
version = "0.1.0"

[java]
group = "com.example"
version = 25
groovy = "5.1.3"

[java.application]
main = "notes.Application"

[java.grails]
version = "8.0.0"

[java.dependencies]
grails-core = { group = "org.apache.grails", name = "grails-core" }
grails-web-boot = { group = "org.apache.grails", name = "grails-web-boot" }
grails-url-mappings = { group = "org.apache.grails", name = "grails-url-mappings" }
grails-databinding = { group = "org.apache.grails", name = "grails-databinding" }
grails-data-hibernate7 = { group = "org.apache.grails", name = "grails-data-hibernate7" }
grails-logging = { group = "org.apache.grails", name = "grails-logging" }
grails-gsp = { group = "org.apache.grails", name = "grails-gsp" }
starter-tomcat = { group = "org.springframework.boot", name = "spring-boot-starter-tomcat" }
h2 = { group = "com.h2database", name = "h2" }

[java.test-dependencies]
grails-testing-support-web = { group = "org.apache.grails", name = "grails-testing-support-web" }
grails-testing-support-datamapping = { group = "org.apache.grails", name = "grails-testing-support-datamapping" }
spock-core = { group = "org.spockframework", name = "spock-core" }
`)
	writeAll(t, filepath.Join(dir, "grails-app/conf/application.yml"), `grails:
    profile: web
dataSource:
    driverClassName: org.h2.Driver
    username: sa
    password: ''
    dbCreate: create-drop
    url: jdbc:h2:mem:notes
`)
	writeAll(t, filepath.Join(dir, "grails-app/init/notes/Application.groovy"), `package notes

import grails.boot.GrailsApp
import grails.boot.config.GrailsAutoConfiguration

class Application extends GrailsAutoConfiguration {
    static void main(String[] args) {
        GrailsApp.run(Application, args)
    }
}
`)
	writeAll(t, filepath.Join(dir, "grails-app/domain/notes/Entry.groovy"), `package notes

class Entry {
    String name
    String message
    Date dateCreated

    static constraints = {
        name nullable: false, blank: false, maxSize: 60
        message nullable: false, blank: false, maxSize: 500
    }
}
`)
	writeAll(t, filepath.Join(dir, "grails-app/controllers/notes/EntryController.groovy"), `package notes

import grails.gorm.transactions.Transactional

class EntryController {
    static allowedMethods = [save: 'POST']

    def index() {
        [entries: Entry.list(), entry: new Entry()]
    }

    @Transactional
    def save() {
        Entry entry = new Entry(name: params.name, message: params.message)
        if (!entry.save(flush: true)) {
            render view: 'index', model: [entries: Entry.list(), entry: entry]
            return
        }
        flash.message = "Thanks for signing, ${entry.name}!"
        redirect action: 'index'
    }
}
`)
	writeAll(t, filepath.Join(dir, "grails-app/views/entry/index.gsp"), "<html><body><h1>Notes</h1></body></html>\n")
	writeAll(t, filepath.Join(dir, "src/test/groovy/notes/EntryControllerSpec.groovy"), `package notes

import grails.testing.gorm.DataTest
import grails.testing.web.controllers.ControllerUnitTest
import spock.lang.Specification

class EntryControllerSpec extends Specification implements ControllerUnitTest<EntryController>, DataTest {
    void setupSpec() {
        mockDomain Entry
    }

    void "signing saves the entry and thanks the guest"() {
        when:
        request.method = 'POST'
        params.name = 'Linus'
        params.message = 'hello'
        controller.save()

        then:
        Entry.count() == 1
        flash.message == 'Thanks for signing, Linus!'
        response.redirectedUrl == '/entry/index'
    }

    void "an invalid entry shows the page again"() {
        when:
        request.method = 'POST'
        params.name = ''
        params.message = 'hello'
        controller.save()

        then:
        view == '/entry/index'
        model.entry.errors.hasFieldErrors('name')
    }
}
`)

	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("jk build of a Grails application failed:\n%s", r)
	}
	if n := passedCases(t, r.stdout); n != 2 {
		t.Fatalf("jk build passed %d tests, want the controller spec's 2:\n%s", n, r)
	}
	if strings.Contains(r.stdout+r.stderr, "not built") || strings.Contains(r.stdout+r.stderr, "built without") {
		t.Errorf("a Grails member said it was not built, or built without something:\n%s", r)
	}
	jar := findFile(t, e.out(dir), "notes-0.1.0-SNAPSHOT.jar")
	mf := string(zipEntry(t, jar, "META-INF/MANIFEST.MF"))
	for _, want := range []string{"Grails-Version: 8.0.0", "Start-Class: notes.Application", "Main-Class: org.springframework.boot.loader.launch.JarLauncher"} {
		if !strings.Contains(mf, want) {
			t.Errorf("the jar's manifest lacks %q:\n%s", want, mf)
		}
	}
	// grails-app/controllers compiled as Groovy, grails-app/conf and views as resources.
	zipEntry(t, jar, "BOOT-INF/classes/notes/EntryController.class")
	zipEntry(t, jar, "BOOT-INF/classes/application.yml")
	if !bytes.Contains(zipEntry(t, jar, "BOOT-INF/classes/entry/index.gsp"), []byte("<h1>Notes</h1>")) {
		t.Errorf("the view is not in the jar as written")
	}
	// The two-level test key: the first jk test after the build replays its result, as does the
	// build after it (the planned key holds nothing the suite was found to read).
	r = e.jk(dir, "-O", "jsonl", "test")
	if got := rootStep(stepStatuses(t, r.stdout), "java:test"); r.code != 0 || got != "cached" {
		t.Errorf("the first jk test after jk build: java:test %q, want cached\n%s", got, notCachedLines(r.stdout+r.stderr))
	}
	r = e.jk(dir, "-O", "jsonl", "build")
	if st := stepStatuses(t, r.stdout); r.code != 0 || rootStep(st, "java:jar") != "cached" || rootStep(st, "java:test") != "cached" {
		t.Errorf("a no-op build packaged the Grails jar or ran its tests again (%v): %s\n%s", st, r, notCachedLines(r.stdout+r.stderr))
	}
}

// An IntelliJ Platform plugin through jkd ([java.intellij], docs/user/java/README.md): the code
// compiles against the platform modules [java.intellij] libraries names (provided, never
// packaged), its tests run inside a headless IDE (the distribution's jars on the test JVM, the
// test-environment step's flags and sandbox, one JVM for the module), and the artifact is the zip
// an IDE installs, holding the module's jar with plugin.xml stamped with the version. The action
// test drives the registered action in a real editor, so it fails without the IDE's own class
// path and flags. The distribution is about 1 GiB from JetBrains' repository (the lock pins it,
// the tests unpack part of it): JK_E2E_INTELLIJ=1 with JK_E2E_NETWORK=1.
func TestJavaIntellij(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" || os.Getenv("JK_E2E_INTELLIJ") != "1" {
		t.Skip("the IntelliJ distribution (about 1 GiB) comes from JetBrains' repository: JK_E2E_INTELLIJ=1 JK_E2E_NETWORK=1")
	}
	e := pluginEnv(t, "intellij", nil)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), `name = "sort-lines"
version = "1.0.0"

[java]
group = "com.example"
version = 25

[java.intellij]
version = "262.11879.100"
libraries = ["platform:ide-impl"]

[java.repositories.jetbrains]
url = "https://www.jetbrains.com/intellij-repository/releases"
groups = ["com.jetbrains.intellij.*"]

[java.repositories.ij-deps]
url = "https://packages.jetbrains.team/maven/p/ij/intellij-dependencies"
groups = ["org.jetbrains.intellij.deps.fastutil"]

[java.test-dependencies]
junit = "junit:junit:4.13.2"
`)
	writeAll(t, filepath.Join(dir, "src/main/resources/META-INF/plugin.xml"), `<idea-plugin>
    <id>com.example.sort-lines</id>
    <name>Sort Lines</name>
    <vendor>example</vendor>
    <depends>com.intellij.modules.platform</depends>
    <actions>
        <action id="com.example.SortLines" class="sortlines.SortLinesAction" text="Sort Lines"/>
    </actions>
</idea-plugin>
`)
	writeAll(t, filepath.Join(dir, "src/main/java/sortlines/SortLinesAction.java"), `package sortlines;

import com.intellij.openapi.actionSystem.ActionUpdateThread;
import com.intellij.openapi.actionSystem.AnAction;
import com.intellij.openapi.actionSystem.AnActionEvent;
import com.intellij.openapi.actionSystem.CommonDataKeys;
import com.intellij.openapi.command.WriteCommandAction;
import com.intellij.openapi.editor.Document;
import com.intellij.openapi.editor.Editor;
import java.util.Arrays;
import java.util.stream.Collectors;
import org.jetbrains.annotations.NotNull;

public final class SortLinesAction extends AnAction {
    @Override
    public void actionPerformed(@NotNull AnActionEvent e) {
        Editor editor = e.getData(CommonDataKeys.EDITOR);
        if (editor == null) return;
        Document document = editor.getDocument();
        String sorted = Arrays.stream(document.getText().split("\n"))
                .sorted(String.CASE_INSENSITIVE_ORDER)
                .collect(Collectors.joining("\n", "", "\n"));
        WriteCommandAction.runWriteCommandAction(
                e.getProject(), "Sort Lines", null, () -> document.setText(sorted));
    }

    @Override
    public @NotNull ActionUpdateThread getActionUpdateThread() {
        return ActionUpdateThread.BGT;
    }
}
`)
	writeAll(t, filepath.Join(dir, "src/test/java/sortlines/SortLinesActionTest.java"), `package sortlines;

import com.intellij.testFramework.fixtures.BasePlatformTestCase;

public class SortLinesActionTest extends BasePlatformTestCase {
    public void testSortsTheFile() {
        myFixture.configureByText("names.txt", "pear\nApple\nbanana\n");
        myFixture.performEditorAction("com.example.SortLines");
        myFixture.checkResult("Apple\nbanana\npear\n");
    }
}
`)
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("jk build of an IntelliJ plugin failed:\n%s", r)
	}
	if n := passedCases(t, r.stdout); n != 1 {
		t.Fatalf("jk build passed %d tests, want the action test in a headless IDE:\n%s", n, r)
	}
	if strings.Contains(r.stdout+r.stderr, "not built") || strings.Contains(r.stdout+r.stderr, "built without") {
		t.Errorf("an IntelliJ member said it was not built, or built without something:\n%s", r)
	}
	zip := findFile(t, e.out(dir), "sort-lines-1.0.0-SNAPSHOT.zip")
	jar := filepath.Join(t.TempDir(), "plugin.jar")
	if err := os.WriteFile(jar, zipEntry(t, zip, "sort-lines/lib/sort-lines-1.0.0-SNAPSHOT.jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	xml := string(zipEntry(t, jar, "META-INF/plugin.xml"))
	if !strings.Contains(xml, "<version>1.0.0-SNAPSHOT</version>") || !strings.Contains(xml, `since-build="262"`) {
		t.Errorf("the packaged plugin.xml is not stamped with the version and since-build:\n%s", xml)
	}
	zipEntry(t, jar, "sortlines/SortLinesAction.class")
	// The platform is provided by the IDE: none of its jars is in the zip.
	if b, _ := os.ReadFile(zip); bytes.Contains(b, []byte("ide-impl")) || bytes.Contains(b, []byte("/lib/util")) {
		t.Errorf("the plugin zip packages platform jars: %s", zip)
	}
	r = e.jk(dir, "-O", "jsonl", "build")
	st := stepStatuses(t, r.stdout)
	if r.code != 0 || rootStep(st, "java:jar") != "cached" || rootStep(st, "java:plugin:intellij-test-env") != "cached" {
		t.Errorf("a no-op build ran the packager or the test environment again (%v): %s", st, r)
	}
	// The headless IDE starts a program (/sbin/ldconfig), which takes the whole environment: its
	// result is keyed on the program's file and every variable, and replays while they hold.
	if rootStep(st, "java:test") != "cached" || strings.Contains(r.stdout+r.stderr, "test-not-cached") {
		t.Errorf("the IDE's tests: java:test %q, want replayed (keyed on the program they start)\n%s",
			rootStep(st, "java:test"), notCachedLines(r.stdout+r.stderr))
	}
}

// rootStep is the status of the root member's step named <project>:<suffix> in st (stepStatuses),
// or "" when the run reported none.
func rootStep(st map[string]string, suffix string) string {
	for k, v := range st {
		if m, step, ok := strings.Cut(k, " "); ok && m == "." && strings.HasSuffix(step, ":"+suffix) {
			return v
		}
	}
	return ""
}
