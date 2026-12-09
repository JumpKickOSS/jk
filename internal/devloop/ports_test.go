package devloop

import "testing"

func TestLoggedPort(t *testing.T) {
	t.Parallel()
	cases := []struct {
		line string
		want int
	}{
		{"listening on 127.0.0.1:46873", 46873},
		{"Tomcat started on port 8080 (http) with context path ''", 8080},
		{"Server running at http://localhost:3000/", 3000},
		{"listening on [::]:9000", 9000},
		{"Listening on :8081", 8081},
		{"Started Application in 2.1 seconds (process running for 2.4)", 0},
		{"compiled 12 files", 0},
		{"2026-12-01T19:14:29.950-05:00  INFO 3998754 --- [webapp] [           main] o.s.boot.tomcat.TomcatWebServer          : Tomcat started on port 8080 (http) with context path '/'", 8080},
		{"2026-12-01T19:14:29.955-05:00  INFO 3998754 --- [webapp] [           main] com.example.webapp.WebappApplication     : Started WebappApplication in 1.4 seconds", 0},
		{"19:14:29.001 [main] INFO  Netty started on 0.0.0.0:9090", 9090},
		{"Flyway: Database: jdbc:postgresql://localhost:5432/hotel (PostgreSQL 18.7)", 0},
		{"HikariPool-1 - Added connection to localhost:5432", 0},
		{"  ➜  Local:   http://localhost:5173/", 5173},
		{"Startup completed in 512ms. Server Running: http://localhost:8080", 8080},
	}
	for _, c := range cases {
		if got := LoggedPort([]string{c.line}); got != c.want {
			t.Errorf("%q: %d, want %d", c.line, got, c.want)
		}
	}
}
