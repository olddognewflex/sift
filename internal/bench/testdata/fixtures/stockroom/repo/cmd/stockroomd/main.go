// Command stockroomd serves the stock of one warehouse.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"example.com/stockroom/api"
	"example.com/stockroom/reorder"
	"example.com/stockroom/stock"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "listen address")
	path := flag.String("journal", "stock.log", "journal file")
	flag.Parse()

	j, err := stock.OpenJournal(*path)
	if err != nil {
		log.Fatal(err)
	}
	store := stock.NewStore(j, time.Now, 30*time.Minute, stock.NewID)
	go func() {
		for range time.Tick(time.Minute) {
			if n, err := store.Expire(); err != nil {
				log.Printf("sweep stopped after %d holds: %v", n, err)
			}
		}
	}()

	srv := &http.Server{
		Addr:              *addr,
		Handler:           api.New(store, reorder.MinMax{Min: 20, Max: 100}),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Fatal(srv.ListenAndServe())
}
