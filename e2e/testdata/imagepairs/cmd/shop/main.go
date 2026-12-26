// Command shop is the backend with the static front end inside.
package main

import (
	"cmp"
	"io"
	"io/fs"
	"net/http"
	"os"

	"example.com/pairs/web"
)

func main() {
	site, err := fs.Sub(web.Site, "site/dist")
	if err != nil {
		panic(err)
	}
	http.Handle("/", http.FileServerFS(site))
	http.HandleFunc("/api/hello", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hello from Go") })
	if err := http.ListenAndServe(":"+cmp.Or(os.Getenv("PORT"), "8080"), nil); err != nil {
		panic(err)
	}
}
