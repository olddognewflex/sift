// Package api serves the shortlink HTTP API.
package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"

	"example.com/shortlink/code"
	"example.com/shortlink/store"
)

// maxAttempts bounds how many codes create tries when the ones it
// generates are already taken.
const maxAttempts = 5

// maxBody bounds the size of a create request.
const maxBody = 4096

// New returns the API handler: POST /links shortens a URL and GET /{code}
// redirects to it.
func New(s *store.Store) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /links", func(w http.ResponseWriter, r *http.Request) { create(s, w, r) })
	mux.HandleFunc("GET /{code}", func(w http.ResponseWriter, r *http.Request) { redirect(s, w, r) })
	return mux
}

type createRequest struct {
	URL string `json:"url"`
}

type createResponse struct {
	Code string `json:"code"`
}

func create(s *store.Store, w http.ResponseWriter, r *http.Request) {
	// Read the whole limited body, so an oversized one is refused even when
	// a short JSON value starts it.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	var req createRequest
	if err != nil || json.Unmarshal(body, &req) != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	u, err := url.Parse(req.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		http.Error(w, "url must be an absolute http or https URL", http.StatusBadRequest)
		return
	}
	for range maxAttempts {
		c, err := code.New()
		if err != nil {
			http.Error(w, "could not generate a code", http.StatusInternalServerError)
			return
		}
		if err := s.Save(c, u.String()); err != nil {
			if errors.Is(err, store.ErrExists) {
				continue
			}
			http.Error(w, "could not save the link", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(createResponse{Code: c})
		return
	}
	http.Error(w, "no free code found; try again", http.StatusServiceUnavailable)
}

func redirect(s *store.Store, w http.ResponseWriter, r *http.Request) {
	c := r.PathValue("code")
	if !code.Valid(c) {
		http.NotFound(w, r)
		return
	}
	target, err := s.Lookup(c)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, target, http.StatusFound)
}
