package front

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
		if got := loggedPort([]string{c.line}); got != c.want {
			t.Errorf("%q: %d, want %d", c.line, got, c.want)
		}
	}
}

func TestWSLNames(t *testing.T) {
	// "Ubuntu\r\nFedora\r\n" in UTF-16LE with a byte-order mark, as wsl.exe -l -q writes it.
	in := []byte{0xff, 0xfe}
	for _, r := range "Ubuntu\r\nFedora\r\n" {
		in = append(in, byte(r), 0)
	}
	got := wslNames(in)
	if len(got) != 2 || got[0] != "Ubuntu" || got[1] != "Fedora" {
		t.Fatalf("%q", got)
	}
}
