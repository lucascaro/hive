// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lucascaro/hive/internal/agent"
	"github.com/lucascaro/hive/internal/registry"
	"github.com/lucascaro/hive/internal/wire"
)

// headlessClients are control clients with no UI for a worktree choice
// or a plan review: hivebar, a menu-bar status item, and the Windows
// GUI's dictation connection (spec 575), which only feeds the dictation
// box. Counting either would park questions nobody can answer.
var headlessClients = []string{"hivebar/", wire.DictationClientPrefix}

// canAnswer reports whether a control client can show the user a
// dialog. Every control client but the headless ones — the GUI, the
// ws-bridge that fronts a browser GUI, the test client — can.
func canAnswer(h wire.Hello) bool {
	for _, p := range headlessClients {
		if strings.HasPrefix(h.Client, p) {
			return false
		}
	}
	return true
}

// addAnswerer adjusts the answering-client count and mirrors it into
// the registry. The registry call happens under d.mu so two concurrent
// changes cannot land out of order; the registry never calls back into
// the daemon, so the lock order is fixed.
func (d *Daemon) addAnswerer(delta int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.controlClients += delta
	d.reg.SetAnswerers(d.controlClients)
}

// planReviewPluginID is the bundled plugin whose UI shows plan reviews
// (plugins/plan-review). Hard-coded on purpose: another plugin cannot
// take over the answerer role by announcing itself.
const planReviewPluginID = "plan-review"

// addReviewAnswerer adjusts the count of clients running the
// plan-review plugin's UI, the only clients a review can park for, and
// mirrors it into the registry. Same lock discipline as addAnswerer.
func (d *Daemon) addReviewAnswerer(delta int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reviewClients += delta
	d.reg.SetReviewAnswerers(d.reviewClients)
}

// reviewAnnouncer returns the SET_CLIENT_UI handler for one control
// connection, and a cleanup for when it closes. The connection counts
// as a review answerer while its latest announcement names the
// plan-review plugin.
func (d *Daemon) reviewAnnouncer() (announce func([]string), done func()) {
	var mu sync.Mutex
	counted := false
	set := func(want bool) {
		mu.Lock()
		defer mu.Unlock()
		if want == counted {
			return
		}
		counted = want
		if want {
			d.addReviewAnswerer(1)
		} else {
			d.addReviewAnswerer(-1)
		}
	}
	return func(ids []string) { set(slices.Contains(ids, planReviewPluginID)) },
		func() { set(false) }
}

// planReviewState is the registry's spawn-time source and the live gate
// below: plan review is on while the plan-review plugin is enabled and
// running, and its settings say who reviews Claude's plans.
func (d *Daemon) planReviewState() (on bool, reviewer string) {
	if d.plugins == nil {
		return false, agent.PlanReviewerExternal
	}
	running, raw := d.plugins.Running(planReviewPluginID)
	reviewer = agent.PlanReviewerExternal
	var cfg struct {
		Reviewer string `json:"reviewer"`
	}
	if json.Unmarshal(raw, &cfg) == nil && cfg.Reviewer == agent.PlanReviewerHive {
		reviewer = agent.PlanReviewerHive
	}
	return running, reviewer
}

// planReviewMaxWait is the daemon's own ceiling on one review, matching
// the timeout Hive gives Claude's hook. Var so tests can shrink it.
var planReviewMaxWait = newDurVar(time.Duration(agent.PlanReviewHookTimeout) * time.Second)

// Seams for tests: where external-reviewer detection looks.
var (
	planReviewHome    = os.UserHomeDir
	planReviewManaged = agent.ManagedSettingsPath
)

// servePlanReview handles a ModePlanReview connection: one
// PLAN_REVIEW_REQUEST, then — possibly days later — one
// PLAN_REVIEW_DECISION. The connection is not in d.clients (Close does
// not hang it up); instead the wait below watches ctx and d.stop.
//
// The HELLO must prove its session (verifySession), and the request may
// only park a review on that session: a process cannot put a plan in
// front of the user as some other session's.
func (d *Daemon) servePlanReview(ctx context.Context, conn net.Conn, hello wire.Hello) {
	if !d.verifySession(conn, hello) {
		return
	}
	_ = conn.SetReadDeadline(time.Now().Add(eventReadDeadline))
	var req wire.PlanReviewRequest
	ft, err := wire.ReadJSON(conn, &req)
	if err != nil || ft != wire.FramePlanReviewRequest {
		log.Printf("hived: plan review: bad request (%s): %v", ft, err)
		_ = writeBounded(conn, writeTimeout(), wire.FramePlanReviewDecision, wire.PlanReviewDecision{Status: wire.PlanReviewInvalid})
		return
	}
	if req.SessionID != hello.SessionID {
		log.Printf("hived: plan review: %s asked for a review on another session; refused", hello.SessionID)
		_ = writeBounded(conn, writeTimeout(), wire.FramePlanReviewDecision, wire.PlanReviewDecision{Status: wire.PlanReviewInvalid})
		return
	}
	dec := d.decidePlanReview(ctx, conn, req)
	_ = conn.SetWriteDeadline(time.Now().Add(eventReadDeadline))
	_ = wire.WriteJSON(conn, wire.FramePlanReviewDecision, dec)
}

// decidePlanReview runs the gates and, if they pass, parks the review
// and waits for its one outcome.
func (d *Daemon) decidePlanReview(ctx context.Context, conn net.Conn, req wire.PlanReviewRequest) wire.PlanReviewDecision {
	if err := req.Validate(); err != nil {
		log.Printf("hived: plan review: %v", err)
		return wire.PlanReviewDecision{Status: wire.PlanReviewInvalid}
	}
	// Read live, so disabling the plugin takes effect on the next plan.
	if on, _ := d.planReviewState(); !on {
		return wire.PlanReviewDecision{Status: wire.PlanReviewDisabled}
	}
	if req.Source == wire.PlanReviewSourceClaude && req.Reviewer != agent.PlanReviewerHive && d.externalReviewer(req.Cwd) {
		return wire.PlanReviewDecision{Status: wire.PlanReviewExternal}
	}

	reviewID, done, err := d.reg.ParkPlanReview(req.SessionID, req.Source, req.Plan)
	switch {
	case errors.Is(err, registry.ErrNoAnswerer):
		return wire.PlanReviewDecision{Status: wire.PlanReviewNoClient}
	case err != nil:
		return wire.PlanReviewDecision{Status: wire.PlanReviewInvalid}
	}

	// The requester sends nothing more; a read returning is it leaving.
	// This goroutine ends when servePlanReview's caller closes conn.
	_ = conn.SetReadDeadline(time.Time{})
	gone := make(chan struct{})
	go func() {
		var b [1]byte
		for {
			if _, err := conn.Read(b[:]); err != nil {
				close(gone)
				return
			}
		}
	}()
	timer := time.NewTimer(planReviewMaxWait.Load())
	defer timer.Stop()

	withdraw := func() wire.PlanReviewDecision {
		d.reg.WithdrawPlanReview(req.SessionID, reviewID, wire.PlanReviewCancelled)
		return wire.PlanReviewDecision{Status: wire.PlanReviewCancelled}
	}
	select {
	case dec := <-done:
		if dec.Status == wire.PlanReviewDeny {
			dec.Message = agent.FormatPlanFeedback(req.Source, dec.Comments, dec.Feedback)
		}
		return dec
	case <-gone:
		// Claude killed its hook because the user answered its own
		// dialog, or Pi's Esc. Withdrawing closes the review in every GUI.
		return withdraw()
	case <-timer.C:
		return withdraw()
	case <-ctx.Done():
		return withdraw()
	case <-d.stop:
		return withdraw()
	}
}

// externalReviewer reports whether another tool reviews ExitPlanMode
// for a Claude session running in cwd.
func (d *Daemon) externalReviewer(cwd string) bool {
	home, err := planReviewHome()
	if err != nil {
		home = ""
	}
	return agent.HasActiveExternalReviewer(agent.ExternalPlanReviewers(agent.ReviewerPaths{
		Home: home, ProjectDir: cwd, Managed: planReviewManaged(),
	}))
}
