package gphotos

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestExportQueue: twelve parts handed over one after another, as the Takeout browser does after
// one Confirm. A captured address that has expired falls back to the part's own link; a part whose
// sign-in lapsed mid-queue waits for a new sign-in while the rest carry on; after an app restart
// only the unfinished parts are handed over again, with no duplicate rows.
func TestExportQueue(t *testing.T) {
	var parts [][]byte
	for i := 0; i < 12; i++ {
		dir := fmt.Sprintf("Takeout/Google Photos/Album %d/", i)
		parts = append(parts, tgz(t, []entry{{dir + fmt.Sprintf("IMG_%04d.jpg.json", i),
			sidecar(fmt.Sprintf("IMG_%04d.jpg", i), t2026+int64(i), vienna, viennaLon, "Alice Ford")}}))
	}
	signedOut := map[int]bool{5: true}
	mux := http.NewServeMux()
	mux.HandleFunc("/final/", func(w http.ResponseWriter, r *http.Request) {
		// A captured final address; part 2's has expired.
		var i int
		fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/final/"), "%d", &i)
		if i == 2 {
			w.WriteHeader(http.StatusGone)
			return
		}
		serve(w, r, parts[i], signedOut[i])
	})
	mux.HandleFunc("/takeout/download", func(w http.ResponseWriter, r *http.Request) {
		var i int
		fmt.Sscanf(r.URL.Query().Get("i"), "%d", &i)
		serve(w, r, parts[i], signedOut[i])
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	d, _ := newDownloader(t)
	req := func(i int) Request {
		return Request{URL: fmt.Sprintf("%s/final/%d", srv.URL, i), SourceURL: fmt.Sprintf("%s/takeout/download?j=job&i=%d", srv.URL, i),
			Name: fmt.Sprintf("takeout-q-%03d.tgz", i+1), ExportID: "job", Index: i, Cookies: map[string]string{srv.URL: "SID=s3cret"}}
	}
	for i := 0; i < 12; i++ {
		p, _, err := d.Download(context.Background(), req(i))
		if i == 5 {
			if err == nil || p.State != StateSignIn {
				t.Errorf("part 6: %+v %v", p, err)
			}
			continue
		}
		if err != nil || p.State != StateDone {
			t.Fatalf("part %d: %+v %v", i+1, p, err)
		}
	}
	if n := count(t, d.Store, `SELECT COUNT(*) FROM most_gphotos_part WHERE state = 'done'`); n != 11 {
		t.Errorf("%d parts done", n)
	}
	// The app restarts; Google takes the sign-in again; only part 6 is handed over.
	if _, err := RecoverParts(context.Background(), d.Store, time.Now()); err != nil {
		t.Fatal(err)
	}
	delete(signedOut, 5)
	ps, _ := Parts(context.Background(), d.Store)
	var todo []int
	for _, p := range ps {
		if p.State != StateDone {
			todo = append(todo, p.Index)
		}
	}
	if len(todo) != 1 || todo[0] != 5 {
		t.Fatalf("unfinished %v", todo)
	}
	if p, _, err := d.Download(context.Background(), req(5)); err != nil || p.State != StateDone {
		t.Fatalf("part 6 again: %+v %v", p, err)
	}
	if n := count(t, d.Store, `SELECT COUNT(*) FROM most_gphotos_photo`); n != 12 {
		t.Errorf("%d photos", n)
	}
	if n := count(t, d.Store, `SELECT COUNT(*) FROM most_gphotos_part`); n != 12 {
		t.Errorf("%d part rows", n)
	}
}

// serve answers a part, or a sign-in page when the session lapsed or the cookie is missing.
func serve(w http.ResponseWriter, r *http.Request, data []byte, signedOut bool) {
	if c, err := r.Cookie("SID"); err != nil || c.Value != "s3cret" || signedOut {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>Verify it's you</html>"))
		return
	}
	w.Header().Set("Content-Type", "application/x-gtar")
	_, _ = w.Write(data)
}
