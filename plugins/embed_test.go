// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package plugins

import (
	"io/fs"
	"path"
	"regexp"
	"strings"
	"testing"
)

var relImport = regexp.MustCompile(`(?:from|import)\s*\(?\s*['"](\.{1,2}/[^'"]+)['"]`)

// The workflows plugin is embedded file by file, so a new import that
// points outside the listed directories would ship a plugin that dies at
// start. Every relative import in the embedded copy must resolve inside it,
// and its tests must stay out.
func TestEmbeddedWorkflowsIsSelfContained(t *testing.T) {
	for _, must := range []string{"workflows/hive-plugin.json", "workflows/main.mjs", "workflows/bundled/review-loop.json"} {
		if _, err := fs.Stat(Builtin, must); err != nil {
			t.Fatalf("embedded %s: %v", must, err)
		}
	}
	if _, err := fs.Stat(Builtin, "workflows/test"); err == nil {
		t.Error("the workflows tests are embedded")
	}
	err := fs.WalkDir(Builtin, "workflows", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !(strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".mjs")) {
			return err
		}
		b, err := fs.ReadFile(Builtin, p)
		if err != nil {
			return err
		}
		for _, m := range relImport.FindAllStringSubmatch(string(b), -1) {
			if _, err := fs.Stat(Builtin, path.Join(path.Dir(p), m[1])); err != nil {
				t.Errorf("%s imports %s, which is not embedded", p, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
