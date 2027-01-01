package api

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceStatusOnlyShowsSafeAttemptFields(t *testing.T) {
	dir := t.TempDir()
	read := func() []sourceAttempt {
		w := httptest.NewRecorder()
		sourceStatusHandler(dir, func() []string { return nil })(w, httptest.NewRequest("GET", "/api/source-status", nil))
		var output struct {
			Sources []sourceAttempt `json:"sources"`
		}
		if w.Code != 200 || strings.Contains(w.Body.String(), "private") || json.Unmarshal(w.Body.Bytes(), &output) != nil || output.Sources == nil {
			t.Fatal(w.Body.String())
		}
		return output.Sources
	}
	if len(read()) != 0 {
		t.Fatal("expected empty status before first run")
	}
	valid := `{"name":"private","at":"2026-12-29T00:12:34Z","queued":2,"fetched":7,"status":"failed","error":"private"}`
	for name, value := range map[string]string{"jobspy": valid, "unknown": valid, "ats": "bad", "techcareer": strings.Replace(valid, "failed", "private", 1), "eurocontrol": strings.Replace(valid, `"queued":2`, `"queued":-1`, 1)} {
		if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	result := read()
	if len(result) != 1 || result[0].Name != "jobspy" || result[0].Queued != 2 || result[0].Fetched != 7 || result[0].Status != "failed" {
		t.Fatal(result)
	}
}
