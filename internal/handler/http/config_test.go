package http

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
)

// GET /api/config wajib mencerminkan flag yang SAMA dengan pendaftaran route: dicek untuk
// setiap routerConfigs, dan nilai simulated_topup dicocokkan dengan ada/tidaknya route-nya.
func TestConfigHandler_ReflectsFlags(t *testing.T) {
	for cfgName, opts := range routerConfigs {
		t.Run(cfgName, func(t *testing.T) {
			app := newTestAppWith(t, opts)
			req := httptest.NewRequest(http.MethodGet, "/api/config", nil) // tanpa token: publik
			w := httptest.NewRecorder()
			app.router.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d body=%s", w.Code, w.Body)
			}
			if cc := w.Header().Get("Cache-Control"); cc != "public, max-age=60" {
				t.Errorf("Cache-Control = %q", cc)
			}
			var body struct {
				Data struct {
					Features map[string]bool `json:"features"`
				} `json:"data"`
			}
			dec := json.NewDecoder(w.Body)
			if err := dec.Decode(&body); err != nil {
				t.Fatalf("body: %v", err)
			}
			want := map[string]bool{"simulated_topup": opts.simulatedTopup, "api_docs": opts.apiDocs}
			if !maps.Equal(body.Data.Features, want) {
				t.Errorf("features = %v; want %v", body.Data.Features, want)
			}

			// Sinyal = kenyataan: route simulasi terdaftar ⇔ simulated_topup true.
			_, _, tok := app.seedFunded(t, "cfg@mail.com", 0)
			sim := postSimulate(t, app.router, tok, `{"amount":"10000"}`).Code
			if registered := sim != http.StatusNotFound; registered != opts.simulatedTopup {
				t.Errorf("simulated_topup=%v tetapi POST simulated → %d", opts.simulatedTopup, sim)
			}
			docs := httptest.NewRecorder()
			app.router.ServeHTTP(docs, httptest.NewRequest(http.MethodGet, "/api/docs/", nil))
			if registered := docs.Code != http.StatusNotFound; registered != opts.apiDocs {
				t.Errorf("api_docs=%v tetapi GET /api/docs/ → %d", opts.apiDocs, docs.Code)
			}
		})
	}
}
