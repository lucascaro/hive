// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package notify

import (
	"html"
	"log"
	"sync"

	toast "git.sr.ht/~jackmordaunt/go-toast/v2"
)

const (
	appID = "Hive"
	// activatorGUID names the COM class Windows calls when a Hive toast is
	// clicked. Never change it: the library writes it to the user's
	// registry once and does not overwrite it.
	activatorGUID = "{6C1F0E5B-3B1D-4E0A-9C57-2D8A4F61B7E3}"
)

var registerOnce sync.Once

// register tells Windows which COM class a click on a Hive toast goes to.
// It must run before the first Push, which registers that class for this
// process. On failure toasts still show; clicking one does nothing.
func register() {
	registerOnce.Do(func() {
		if err := toast.SetAppData(toast.AppData{AppID: appID, GUID: activatorGUID}); err != nil {
			log.Printf("notify: register for clicks: %v", err)
		}
	})
}

func platformNotify(title, subtitle, body, tag string) error {
	register()
	n := newToast(title, subtitle, body, tag)
	return n.Push()
}

func newToast(title, subtitle, body, tag string) toast.Notification {
	combined := body
	if subtitle != "" {
		if combined != "" {
			combined = subtitle + " — " + combined
		} else {
			combined = subtitle
		}
	}
	return toast.Notification{
		AppID: appID,
		Title: title,
		Body:  combined,
		// Comes back as the click's argument. Escaped because the library
		// puts it in an XML attribute as is.
		ActivationArguments: html.EscapeString(tag),
	}
}

// setActivationHandler receives clicks on toasts, on a COM thread.
//
// Every Hive window is its own process and registers the same class, so
// Windows may deliver a click to a window other than the one that showed
// the toast. Any window can switch to any session, so the click still
// lands on the right one.
func setActivationHandler(fn func(tag string)) {
	toast.SetActivationCallback(func(tag string, _ []toast.UserData) {
		log.Printf("notify: activation tag=%q", tag)
		fn(tag)
	})
}
