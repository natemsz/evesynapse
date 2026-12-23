// Package uikittest runs the gallery's width check (/dev/kit/check) in a
// headless browser, for the tests that sweep the kit's pieces and the
// site's pages from 320 to 1600 pixels.
package uikittest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"
)

// ReportPath is where the check sends its outcome. A test's handler
// routes it to the func Run hands to build.
const ReportPath = "/dev/kit/report"

// UserAgent is an ordinary browser's, which the bot guard lets in.
const UserAgent = "Mozilla/5.0 (X11; Linux x86_64) Chrome/140.0 Safari/537.36"

// Result is the check's word on one piece or page.
type Result struct {
	Name, Says string
	Good       bool
}

// raceDetector says the test was built with -race.
var raceDetector bool

// patience is how long the checks may take. The site's pages need two to
// three minutes on a machine with other work.
const patience = 5 * time.Minute

// Run serves what build returns, opens each path in a browser of its own
// and gives back what the checks report. It needs a Chromium or Chrome on
// the machine and skips the test without one. It also skips under the race
// detector, which slows every page several times over and learns nothing
// from how wide it is drawn.
func Run(t *testing.T, build func(report http.HandlerFunc) http.Handler, paths ...string) []Result {
	t.Helper()
	if raceDetector {
		t.Skip("page widths are checked without the race detector")
	}
	browser := ""
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome"} {
		if found, err := exec.LookPath(name); err == nil {
			browser = found
			break
		}
	}
	if browser == "" {
		t.Skip("no Chromium on this machine")
	}
	reported := make(chan []Result, len(paths))
	srv := httptest.NewServer(build(func(_ http.ResponseWriter, req *http.Request) {
		var got []Result
		if err := json.NewDecoder(req.Body).Decode(&got); err != nil {
			t.Errorf("read the report: %v", err)
		}
		reported <- got
	}))
	defer srv.Close()

	for _, path := range paths {
		defer open(t, browser, srv.URL+path)()
	}
	var all []Result
	late := time.After(patience)
	for range paths {
		select {
		case got := <-reported:
			all = append(all, got...)
		case <-late:
			t.Fatalf("the check did not finish in %s", patience)
		}
	}
	for _, r := range all {
		if !r.Good {
			t.Errorf("%s: %s", r.Name, r.Says)
		}
	}
	return all
}

// open starts the browser on address and returns what closes it.
func open(t *testing.T, browser, address string) func() {
	t.Helper()
	// Not t.TempDir: the browser may still write to it while it closes,
	// and that must not fail the test.
	profile, err := os.MkdirTemp("", "uikit-browser-")
	if err != nil {
		t.Fatal(err)
	}
	// The flags keep an unseen window drawing at full speed.
	cmd := exec.Command(browser, "--headless", "--no-sandbox", "--disable-gpu", "--no-first-run",
		"--disable-renderer-backgrounding", "--disable-background-timer-throttling",
		"--user-data-dir="+profile, "--user-agent="+UserAgent,
		"--remote-debugging-port=0", "--window-size=1700,1000", address) // #nosec G204 -- a fixed browser name
	if err := cmd.Start(); err != nil {
		os.RemoveAll(profile)
		t.Fatalf("start %s: %v", browser, err)
	}
	return func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		// Its helpers live a moment longer and still write there.
		for range 20 {
			os.RemoveAll(profile)
			time.Sleep(50 * time.Millisecond)
			if _, err := os.Stat(profile); os.IsNotExist(err) {
				return
			}
		}
	}
}
