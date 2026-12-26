// Command standin answers like an embeddings server, for tests and local work
// only. It is not a language model: it counts words, so it does not find a lesson
// that says the same thing in other words.
package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"github.com/coe-dsai-tilp/search/service/internal/search"
)

func main() {
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8091"
	}
	log.Println("stand-in for the language model, not a real one, on", addr)
	srv := &http.Server{Addr: addr, Handler: search.StandIn(), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
