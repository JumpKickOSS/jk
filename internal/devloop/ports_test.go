package devloop

import "testing"

func TestLoggedPort(t *testing.T) {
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
	}
	for _, c := range cases {
		if got := LoggedPort([]string{c.line}); got != c.want {
			t.Errorf("%q: %d, want %d", c.line, got, c.want)
		}
	}
}
