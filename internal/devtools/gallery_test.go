package devtools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app"
	"evesynapse/internal/apptest"
	"evesynapse/internal/uikit"
)

// TestEveryPieceFitsAtEveryWidth opens the gallery's own check in a
// headless browser: every piece of the kit, in every narrow form, from
// 320 to 1600 pixels. It needs a Chromium on the machine and is skipped
// without one, as in CI, so run it after changing a shared piece.
func TestEveryPieceFitsAtEveryWidth(t *testing.T) {
	browser := ""
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome"} {
		if path, err := exec.LookPath(name); err == nil {
			browser = path
			break
		}
	}
	if browser == "" {
		t.Skip("no Chromium on this machine")
	}
	type result struct {
		Name, Says string
		Good       bool
	}
	report := make(chan []result, 1)
	rig := apptest.Build(t, &apptest.CountingTransport{})
	srv := httptest.NewServer(rig.Handler(func(r chi.Router, _ *app.Application) {
		registerGallery(r)
		r.Post(galleryPath+"report", func(_ http.ResponseWriter, req *http.Request) {
			var got []result
			if err := json.NewDecoder(req.Body).Decode(&got); err != nil {
				t.Errorf("read the report: %v", err)
			}
			report <- got
		})
	}))
	defer srv.Close()

	// Not t.TempDir: the browser may still write to it while it closes,
	// and that must not fail the test.
	profile, err := os.MkdirTemp("", "uikit-browser-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(profile)
	// The flags keep an unseen window drawing at full speed.
	cmd := exec.Command(browser, "--headless", "--no-sandbox", "--disable-gpu", "--no-first-run",
		"--disable-renderer-backgrounding", "--disable-background-timer-throttling",
		"--user-data-dir="+profile, "--user-agent=Mozilla/5.0 (X11; Linux x86_64) Chrome/140.0 Safari/537.36",
		"--remote-debugging-port=0", "--window-size=1700,1000", srv.URL+galleryPath+"check#report") // #nosec G204 -- a fixed browser name
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", browser, err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	var got []result
	select {
	case got = <-report:
	case <-time.After(2 * time.Minute):
		t.Fatal("the check did not finish in two minutes")
	}
	for _, r := range got {
		if !r.Good {
			t.Errorf("%s: %s", r.Name, r.Says)
		}
	}
	forms := 0
	for _, p := range uikit.Pieces() {
		forms += len(p.Narrow)
		if p.Opens != "" {
			forms += len(p.Narrow)
		}
	}
	if len(got) != forms {
		t.Errorf("%d of %d examples were checked", len(got), forms)
	}
}
