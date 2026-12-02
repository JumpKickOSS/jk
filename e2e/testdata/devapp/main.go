// Command devapp is jk dev's fixture: it serves its greeting and the sidecar's address on PORT.
package main

import (
	"fmt"
	"net/http"
	"os"
)

const greeting = "hello v1"

func main() {
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s %s [%s]\n", greeting, os.Getenv("DEV_MARK"), os.Getenv("JK_REPO_CENTRAL_TOKEN"))
	})
	fmt.Println("READY")
	if err := http.ListenAndServe("127.0.0.1:"+os.Getenv("PORT"), nil); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}
