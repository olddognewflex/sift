// Package api serves the stock over HTTP.
package api

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"

	"example.com/stockroom/reorder"
	"example.com/stockroom/stock"
)

const maxBody = 4 << 10

type handler struct {
	store  *stock.Store
	policy reorder.Policy
}

// New returns the HTTP handler for store. policy decides GET /reorder.
func New(store *stock.Store, policy reorder.Policy) http.Handler {
	h := &handler{store: store, policy: policy}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /receipts", h.receive)
	mux.HandleFunc("POST /holds", h.reserve)
	mux.HandleFunc("POST /holds/{id}/ship", h.ship)
	mux.HandleFunc("DELETE /holds/{id}", h.cancel)
	mux.HandleFunc("GET /stock/{sku}", h.free)
	mux.HandleFunc("GET /reorder", h.reorder)
	return mux
}

type line struct {
	SKU string `json:"sku"`
	Qty int    `json:"qty"`
}

func (h *handler) receive(w http.ResponseWriter, r *http.Request) {
	l, ok := readLine(w, r)
	if !ok {
		return
	}
	if err := h.store.Receive(l.SKU, l.Qty); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) reserve(w http.ResponseWriter, r *http.Request) {
	l, ok := readLine(w, r)
	if !ok {
		return
	}
	hold, err := h.store.Reserve(l.SKU, l.Qty)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, hold)
}

func (h *handler) cancel(w http.ResponseWriter, r *http.Request) {
	if err := h.store.Cancel(r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) free(w http.ResponseWriter, r *http.Request) {
	sku := r.PathValue("sku")
	writeJSON(w, http.StatusOK, line{SKU: sku, Qty: h.store.Free(sku)})
}

func (h *handler) reorder(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, reorder.Suggest(h.store.Levels(), h.policy))
}

func (h *handler) ship(w http.ResponseWriter, r *http.Request) {
	hold, err := h.store.Ship(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, hold)
}

// readLine decodes the request body, answering 400 itself when it cannot.
func readLine(w http.ResponseWriter, r *http.Request) (line, bool) {
	var l line
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	// The body must be one JSON value and nothing more.
	if dec.Decode(&l) != nil || dec.Decode(&struct{}{}) != io.EOF {
		http.Error(w, "malformed request body", http.StatusBadRequest)
		return line{}, false
	}
	return l, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError answers with the status for a store error. Anything that is
// not the caller's doing is a 500 without detail, and is logged.
func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, stock.ErrSKU), errors.Is(err, stock.ErrQuantity):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, stock.ErrUnknownHold):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, stock.ErrInsufficient):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		log.Printf("internal error: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}
