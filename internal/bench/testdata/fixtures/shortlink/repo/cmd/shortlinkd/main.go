// Command shortlinkd serves the shortlink API.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"example.com/shortlink/api"
	"example.com/shortlink/store"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	flag.Parse()

	srv := &http.Server{
		Addr:              *addr,
		Handler:           api.New(store.New()),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("shortlinkd listening on %s", *addr)
	log.Fatal(srv.ListenAndServe())
}
