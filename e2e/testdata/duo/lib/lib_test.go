package lib

import "testing"

func TestGreet(t *testing.T) {
	if Greet("jk") != "hello, jk" {
		t.Fatal(Greet("jk"))
	}
}
