// Command api answers the front ends.
package main

import (
	"cmp"
	"io"
	"net/http"
	"os"
)

func main() {
	http.HandleFunc("/api/hello", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hello from Go") })
	if err := http.ListenAndServe(":"+cmp.Or(os.Getenv("PORT"), "8080"), nil); err != nil {
		panic(err)
	}
}
