package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/chris/jot/internal/db"
)

func TestHealthz(t *testing.T) {
	database, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(database)
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	tests := []struct {
		name     string
		closeDB  bool
		wantCode int
		wantBody string
	}{
		{"database reachable", false, http.StatusOK, "ok"},
		{"database closed", true, http.StatusServiceUnavailable, "unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.closeDB {
				database.Close()
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
			if rec.Code != tt.wantCode {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantCode)
			}
			if got := strings.TrimSpace(rec.Body.String()); got != tt.wantBody {
				t.Errorf("body = %q, want %q", got, tt.wantBody)
			}
		})
	}
}
