package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

type sourceAttempt struct {
	Attempted int       `json:"attempted,omitempty"`
	Errors    int       `json:"errors,omitempty"`
	Name      string    `json:"name"`
	At        time.Time `json:"at"`
	Status    string    `json:"status"`
	Queued    int       `json:"queued"`
	Fetched   int       `json:"fetched"`
}

// Yalnız bilinen kaynağın son denemesi. Ham dosya, hata metni veya URL dönmez.
func sourceStatusHandler(dir string, recentRejections func() []string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		results := []sourceAttempt{}
		for _, name := range []string{"ats", "jobspy", "eurocontrol", "arbeitnow", "techcareer", "coderspace", "kariyer_net"} {
			path := filepath.Join(dir, name+".json")
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() || info.Size() > 1024 {
				continue
			}
			data, err := os.ReadFile(path)
			var row sourceAttempt
			if err != nil || json.Unmarshal(data, &row) != nil || row.At.IsZero() || row.Fetched < 0 || row.Queued < 0 || row.Queued > row.Fetched {
				continue
			}
			switch row.Status {
			case "partial", "empty", "completed", "failed":
				row.Name = name
				results = append(results, row)
			}
		}
		rejections := []string{}
		if recentRejections != nil {
			rejections = recentRejections()
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{"sources": results, "rejections": rejections})
	}
}
