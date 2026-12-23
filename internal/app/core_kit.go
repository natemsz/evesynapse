package app

import (
	"html/template"
	"io/fs"
	"regexp"
	"strings"
)

// ParseKitExample parses one example of the interface kit
// (internal/uikit) with the partials and functions every page has, so
// an example is written exactly the way a page is.
func ParseKitExample(files fs.FS, name string) (*template.Template, error) {
	ts, err := template.New("").Funcs(linkFuncMap()).ParseFS(templatesFS, pageSharedTemplates...)
	if err != nil {
		return nil, err
	}
	return ts.ParseFS(files, name)
}

// kitHeadLine matches a line of base.html that loads a sheet or a
// script on every page. A line for some pages only starts with its
// {{if}}, so it does not match.
var kitHeadLine = regexp.MustCompile(`(?m)^<(?:link rel="stylesheet"|script src=)[^\n]*$`)

// KitHead is what the head of a kit page loads: the sheets and scripts
// base.html gives every page, read from base.html so the two cannot
// drift apart.
func KitHead() (template.HTML, error) {
	base, err := templatesFS.ReadFile("templates/base.html")
	if err != nil {
		return "", err
	}
	lines := []string{`<script src="/static/boot.js?v={{.AssetVersion}}"></script>`}
	for _, line := range kitHeadLine.FindAllString(string(base), -1) {
		if !strings.Contains(line, "{{if") {
			lines = append(lines, line)
		}
	}
	head := strings.ReplaceAll(strings.Join(lines, "\n"), "{{.AssetVersion}}", staticAssetVersion())
	return template.HTML(head), nil // #nosec G203 -- lines of the embedded base.html
}
