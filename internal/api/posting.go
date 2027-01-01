package api

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/ulasdursun/job-hunter/internal/filter"
)

func reviewAvailability(j *JobDTO, now time.Time) {
	j.Deadline = filter.Deadline(j.Description)
	j.Eligibility, j.EligibilityReason = filter.EligibilityReview(j.Title, j.Description)
	if j.Availability == "" || (j.Availability == "open" && (j.CheckedAt == nil || now.Sub(*j.CheckedAt) > 72*time.Hour)) {
		j.Availability = "unknown"
	}
	if j.SkipReason == "closed" || j.Deadline != "" && j.Deadline < now.Format("2006-01-02") {
		j.Availability = "closed"
	}
	if j.Status == "new" && j.Availability == "closed" {
		action := "skip"
		j.AIAction = &action
	}
}

type manualPosting struct{ Title, Company, URL, Location, Description string }

func (m *manualPosting) valid() bool {
	for _, field := range []*string{&m.Title, &m.Company, &m.Location, &m.URL, &m.Description} {
		*field = strings.TrimSpace(*field)
		if strings.ContainsRune(*field, 0) {
			return false
		}
	}
	u, e := url.Parse(m.URL)
	return e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && len(m.URL) <= 2048 &&
		m.Title != "" && m.Company != "" && utf8.RuneCountInString(m.Title) <= 255 && utf8.RuneCountInString(m.Company) <= 255 &&
		utf8.RuneCountInString(m.Location) <= 255 && utf8.RuneCountInString(m.Description) <= 12000
}

// Manuel kayıt model çağrısı yapmaz, gerçekte bulunmayan bir puan üretmez.
func (h *Handlers) AddManual(w http.ResponseWriter, r *http.Request) {
	var m manualPosting
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&m) != nil || dec.Decode(new(any)) != io.EOF || !m.valid() {
		writeError(w, 400, errors.New("Başlık, şirket ve geçerli bir HTTPS bağlantısı gir."))
		return
	}
	var id string
	err := h.repo.pool.QueryRow(r.Context(), `INSERT INTO jobs(source,external_id,url,title,company,location,description)
 SELECT 'manual',$1,$2,$3,$4,$5,$6 WHERE NOT EXISTS (SELECT 1 FROM jobs WHERE url=$2)
 ON CONFLICT (source,external_id) DO NOTHING RETURNING id`, fmt.Sprintf("%x", sha256.Sum256([]byte(m.URL))), m.URL, m.Title, m.Company, m.Location, m.Description).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 409, errors.New("Bu bağlantı zaten kayıtlı."))
		return
	}
	if err != nil {
		writeRepoError(w, err)
		return
	}
	j, err := h.repo.GetJob(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, 201, j)
}

var atsPath = regexp.MustCompile(`^/([a-zA-Z0-9_-]{1,100})/(?:jobs/)?([a-zA-Z0-9_-]{1,120})/?$`)
var numberID = regexp.MustCompile(`^[0-9]+$`)

// Sadece sabit ATS uçlarına çık. İlanın verdiği URL'yi doğrudan çağırma.
func postingEndpoint(raw string) (string, string) {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.User != nil || u.RawPath != "" {
		return "", ""
	}
	m := atsPath.FindStringSubmatch(u.Path)
	if m == nil {
		return "", ""
	}
	org, id := m[1], m[2]
	switch u.Host {
	case "boards.greenhouse.io", "job-boards.greenhouse.io":
		if numberID.MatchString(id) && strings.Contains(u.Path, "/jobs/") {
			return "https://boards-api.greenhouse.io/v1/boards/" + org + "/jobs/" + id, id
		}
	case "jobs.smartrecruiters.com":
		if numberID.MatchString(id) {
			return "https://api.smartrecruiters.com/v1/companies/" + org + "/postings/" + id, id
		}
	case "jobs.lever.co":
		if uuidRe.MatchString(id) {
			return "https://api.lever.co/v0/postings/" + org + "/" + id + "?mode=json", id
		}
	}
	return "", ""
}

func postingStatus(res *http.Response, id string) string {
	if res.StatusCode == 410 {
		return "closed"
	}
	if res.StatusCode != 200 {
		return "unknown"
	}
	var item struct {
		ID                json.RawMessage
		Title, Name, Text string
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if err != nil || json.Unmarshal(data, &item) != nil || strings.Trim(string(item.ID), `"`) != id || strings.TrimSpace(item.Title+item.Name+item.Text) == "" {
		return "unknown"
	}
	return "open"
}

// isManualOpenBlocked, kapalı veya son başvuru tarihi geçmiş ilanların ?manual=true ile
// tekrar 'open' olarak işaretlenmesini engeller.
func isManualOpenBlocked(j JobDTO, now time.Time) (bool, string) {
	if j.SkipReason == "closed" {
		return true, "Kapalı olarak işaretlenmiş ilan açık olarak değiştirilemez."
	}
	if d := filter.Deadline(j.Description); d != "" && d < now.Format("2006-01-02") {
		return true, "Son başvuru tarihi geçmiş ilan açık olarak değiştirilemez."
	}
	return false, ""
}

func (h *Handlers) CheckPosting(w http.ResponseWriter, r *http.Request) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	j, err := h.getJobFn(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	status := "open"
	if r.URL.Query().Get("manual") == "true" {
		if blocked, msg := isManualOpenBlocked(*j, time.Now()); blocked {
			writeError(w, http.StatusConflict, errors.New(msg))
			return
		}
	} else {
		endpoint, key := postingEndpoint(j.URL)
		if endpoint == "" {
			writeError(w, 422, errors.New("Otomatik kontrol desteklenmiyor. İlanı işveren sayfasında doğrula."))
			return
		}
		if j.CheckedAt != nil && time.Since(*j.CheckedAt) < 15*time.Minute {
			writeJSON(w, 200, j)
			return
		}
		release, ok := h.acquire("check:" + id)
		if !ok {
			writeError(w, 409, errors.New("Kontrol sürüyor."))
			return
		}
		defer release()
		c := http.Client{Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		req, _ := http.NewRequestWithContext(r.Context(), "GET", endpoint, nil)
		res, err := c.Do(req)
		if err != nil {
			writeError(w, 502, errors.New("ATS unavailable"))
			return
		}
		defer res.Body.Close()
		status = postingStatus(res, key)
		if status == "unknown" {
			writeError(w, 422, errors.New("ATS doğrulayamadı. İlanı işveren sayfasından kontrol et."))
			return
		}
	}
	query := `UPDATE jobs SET availability=$2,checked_at=NOW(),last_seen_at=CASE WHEN $2='open' THEN NOW() ELSE last_seen_at END
 WHERE id=$1 AND url=$3 AND COALESCE(description,'')=$4 RETURNING ` + baseJobColumns
	updated, err := scanJob(h.repo.pool.QueryRow(r.Context(), query, id, status, j.URL, j.Description))
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 409, errors.New("İlan değişti, yeniden aç."))
		return
	}
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, 200, updated)
}
