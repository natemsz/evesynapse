package app

import "testing"

// DemoTestApp opens demoTestApp to this package's outside tests, with
// the bot guard off so a headless browser can read it.
func DemoTestApp(t *testing.T) *Application {
	a, _, _ := demoTestApp(t)
	DisableBotGuard(a)
	return a
}
