// Package integration tests the service over HTTP.
package integration

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"example.com/stockroom/api"
	"example.com/stockroom/stock"
)

// switchJournal accepts entries until broken is set.
type switchJournal struct{ broken bool }

func (j *switchJournal) Append(stock.Entry) error {
	if j.broken {
		return errors.New("write stock.log: no space left on device")
	}
	return nil
}

// always suggests the same quantity for every SKU.
type always int

func (a always) Quantity(int) int { return int(a) }

// pad puts spaces before body to make it size bytes long.
func pad(body string, size int) string {
	return strings.Repeat(" ", size-len(body)) + body
}

func TestRequests(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)

	j := &switchJournal{}
	now := func() time.Time { return time.Date(2024, 3, 1, 9, 0, 0, 0, time.UTC) }
	ids := 0
	newID := func() string { ids++; return fmt.Sprintf("h%d", ids) }
	srv := httptest.NewServer(api.New(stock.NewStore(j, now, time.Hour, newID), always(5)))
	defer srv.Close()

	// The requests run in order against one server.
	steps := []struct {
		name         string
		method, path string
		body         string
		broken       bool
		status       int
		want         string
	}{
		{"nothing to buy yet", "GET", "/reorder", "", false, 200, `[]`},
		{"receive", "POST", "/receipts", `{"sku":"A-100","qty":10}`, false, 204, ""},
		{"receive bad JSON", "POST", "/receipts", `{"sku":`, false, 400, "malformed request body"},
		{"receive two values", "POST", "/receipts", `{"sku":"A-100","qty":1}{"sku":"A-100","qty":2}`, false, 400, "malformed request body"},
		{"receive largest body", "POST", "/receipts", pad(`{"sku":"A-100","qty":0}`, 4096), false, 400, "quantity out of range"},
		{"receive larger body", "POST", "/receipts", pad(`{"sku":"A-100","qty":0}`, 4097), false, 400, "malformed request body"},
		{"receive bad SKU", "POST", "/receipts", `{"sku":"a","qty":1}`, false, 400, "invalid SKU"},
		{"receive nothing", "POST", "/receipts", `{"sku":"A-100"}`, false, 400, "quantity out of range"},
		{"receive, journal down", "POST", "/receipts", `{"sku":"A-100","qty":1}`, true, 500, "internal error"},
		{"hold", "POST", "/holds", `{"sku":"A-100","qty":4}`, false, 201, `{"id":"h1","sku":"A-100","qty":4,"expires_at":"2024-03-01T10:00:00Z"}`},
		{"hold bad JSON", "POST", "/holds", `[]`, false, 400, "malformed request body"},
		{"hold too many", "POST", "/holds", `{"sku":"A-100","qty":7}`, false, 409, "not enough free stock"},
		{"free", "GET", "/stock/A-100", "", false, 200, `{"sku":"A-100","qty":6}`},
		{"cancel", "DELETE", "/holds/h1", "", false, 204, ""},
		{"cancel again", "DELETE", "/holds/h1", "", false, 404, "no such hold"},
		{"free after cancel", "GET", "/stock/A-100", "", false, 200, `{"sku":"A-100","qty":10}`},
		{"what to buy", "GET", "/reorder", "", false, 200, `[{"sku":"A-100","qty":5}]`},
	}
	for _, s := range steps {
		j.broken = s.broken
		req, err := http.NewRequest(s.method, srv.URL+s.path, strings.NewReader(s.body))
		if err != nil {
			t.Fatal(err)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(string(body)); res.StatusCode != s.status || got != s.want {
			t.Errorf("%s: got %d %q, want %d %q", s.name, res.StatusCode, got, s.status, s.want)
		}
		if got := res.Header.Get("Content-Type"); s.status < 300 && s.want != "" && got != "application/json" {
			t.Errorf("%s: Content-Type %q, want application/json", s.name, got)
		}
	}

	log.SetOutput(os.Stderr)
	if got, want := logged.String(), "receive A-100: write stock.log: no space left on device"; strings.Count(got, want) != 1 {
		t.Errorf("log %q, want one line with %q", got, want)
	}
}
