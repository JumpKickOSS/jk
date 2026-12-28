package e2e

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// bootServer answers over HTTP with a class of spring-aop, which its test declares provided as a war
// declares its container, and says whether the optional apiguardian-api is there.
const bootServer = `package sb;

import com.sun.net.httpserver.HttpServer;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import org.springframework.aop.support.AopUtils;
import org.springframework.boot.SpringApplication;
import org.springframework.boot.WebApplicationType;
import org.springframework.context.annotation.Configuration;

@Configuration
public class App {
    public static void main(String[] args) throws Exception {
        SpringApplication app = new SpringApplication(App.class);
        app.setWebApplicationType(WebApplicationType.NONE);
        app.run(args);
        boolean optional = App.class.getResource("/org/apiguardian/api/API.class") != null;
        String answer = "proxy=" + AopUtils.isAopProxy("x") + " optional=" + optional;
        int port = Integer.parseInt(System.getenv("PORT"));
        HttpServer server = HttpServer.create(new InetSocketAddress(InetAddress.getLoopbackAddress(), port), 0);
        server.createContext("/", x -> {
            x.sendResponseHeaders(200, answer.length());
            x.getResponseBody().write(answer.getBytes());
            x.close();
            if (x.getRequestURI().getPath().equals("/exit")) System.exit(0);
        });
        server.start();
    }
}
`

// A Boot program starts with what its module declares provided, as Boot's own build plugins have it:
// under jk run, from its jar, from its war, which has that in WEB-INF/lib-provided where no servlet
// container looks, and in its image. What is optional is in jk run alone from Boot 4 on. Each is
// started and answers over HTTP.
func TestJavaSpringBootServesWithWhatIsProvided(t *testing.T) {
	e := springBootEnv(t)
	reg := newOCIRegistry(t)
	reg.seedBase(t, "e2e/base", "25-jre")
	root := fixture(t, "javaboot")
	manifest := filepath.Join(root, "jk.toml")
	writeFile(t, manifest, strings.Replace(read(t, manifest), "[java.application]\n",
		"apiguardian-api = { group = \"org.apiguardian\", version = \"1.1.2\", optional = true }\n\n[java.application]\n", 1)+
		"\n[java.war]\n\n[java.provided-dependencies]\naop = { group = \"org.springframework\", name = \"spring-aop\" }\n"+
		"\n[image]\nbase = \""+reg.host()+"/e2e/base:25-jre\"\n")
	writeFile(t, filepath.Join(root, "src/main/java/sb/App.java"), bootServer)
	writeFile(t, filepath.Join(root, "src/main/webapp/index.html"), "<p>hello</p>\n")
	if r := firstJavaBuild(t, e, root, "-O", "jsonl", "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}

	war := findOut(t, root, "sb-1.0.0-SNAPSHOT.war")
	jar := findOut(t, root, "sb-1.0.0-SNAPSHOT.jar")
	for file, where := range map[string]struct{ provided, lib string }{
		war: {"WEB-INF/lib-provided/", "WEB-INF/lib/"},
		jar: {"BOOT-INF/lib/", "BOOT-INF/lib/"},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		names := zipNames(t, b)
		if !slices.Contains(names, where.provided+"spring-aop-7.0.10.jar") || !slices.Contains(names, where.lib+"spring-context-7.0.10.jar") {
			t.Errorf("%s holds %v, want spring-aop in %s and spring-context in %s", file, names, where.provided, where.lib)
		}
		if slices.ContainsFunc(names, func(n string) bool { return strings.Contains(n, "apiguardian") }) {
			t.Errorf("%s ships the optional dependency: %v", file, names)
		}
		if file == war && (slices.Contains(names, "WEB-INF/lib/spring-aop-7.0.10.jar") || !slices.Contains(names, "index.html")) {
			t.Errorf("the war holds %v", names)
		}
	}

	archive := filepath.Join(t.TempDir(), "sb.tar")
	if r := e.jk(root, "image", "--tarball", archive); r.code != 0 {
		t.Fatalf("jk image: %s", r)
	}
	java := filepath.Join(jdkHome(), "bin", exe("java"))
	img := unpack(t, archive)
	here := builtImage{dir: root}
	for _, c := range []struct {
		name string
		img  builtImage
		argv []string
		want string
	}{
		{"jk run", here, []string{filepath.Join(bin, exe("jk")), "run"}, "proxy=false optional=true"},
		{"java -jar of the war", here, []string{java, "-jar", war}, "proxy=false optional=false"},
		{"java -jar of the jar", here, []string{java, "-jar", jar}, "proxy=false optional=false"},
		{"the image", img, append([]string{java}, img.Config.Entrypoint[1:]...), "proxy=false optional=false"},
	} {
		url, stop := serve(t, c.img, e.vars, c.argv...)
		if got := answer(t, url); got != c.want {
			t.Errorf("%s answers %q, want %q", c.name, got, c.want)
		}
		// The program ends itself: jk run's is a process of its own.
		if resp, err := http.Get(url + "/exit"); err == nil {
			resp.Body.Close()
		}
		stop()
	}
}
