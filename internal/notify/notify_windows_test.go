// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package notify

import (
	"encoding/xml"
	"testing"
)

// The tag is what a click brings back, so a toast without it cannot open
// its session. It goes into an XML attribute, so it must survive that.
func TestNewToast_CarriesTheTag(t *testing.T) {
	for _, tag := range []string{"3f0c9a52-session", `wf:r1:a"b<c>&d`} {
		n := newToast("title", "sub", "body", tag)
		if n.AppID != appID || n.Title != "title" || n.Body != "sub — body" {
			t.Errorf("toast = %+v", n)
		}
		var got struct {
			Launch string `xml:"launch,attr"`
		}
		doc := `<toast launch="` + n.ActivationArguments + `"/>`
		if err := xml.Unmarshal([]byte(doc), &got); err != nil {
			t.Fatalf("tag %q breaks the toast XML: %v", tag, err)
		}
		if got.Launch != tag {
			t.Errorf("tag came back as %q, want %q", got.Launch, tag)
		}
	}
}
