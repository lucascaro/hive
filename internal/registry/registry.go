// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Package registry tracks the daemon's open sessions and their
// user-facing metadata (name, color, order). It owns persistence so
// the daemon's main loop can stay focused on transport.
package registry

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lucascaro/hive/internal/acp"
	"github.com/lucascaro/hive/internal/agent"
	"github.com/lucascaro/hive/internal/agentstate"
	"github.com/lucascaro/hive/internal/session"
	"github.com/lucascaro/hive/internal/statedir"
	"github.com/lucascaro/hive/internal/wire"
	"github.com/lucascaro/hive/internal/worktree"
)

// ErrNotFound is returned when a session ID isn't known.
var ErrNotFound = errors.New("registry: session not found")

// ErrNeverSpawn is returned by ReviveWithPhase for an entry that must
// not be brought back by the boot revive pass — today, one that was
// parked on a worktree-setup decision when the daemon exited. It is an
// expected outcome, not a failure: the caller logs it once and moves
// on rather than retrying.
var ErrNeverSpawn = errors.New("registry: session never spawned and cannot be revived")

// startSession is the package-level seam used to spawn the underlying
// PTY. Tests swap this to capture the resolved session.Options
// without forking real agent binaries (e.g. to inspect agent argv);
// the test seam still execs a benign stub like `sleep` so the
// returned *session.Session behaves normally.
var startSession = session.Start

// startSessionMu guards the seam itself. Creates now run concurrently
// (the daemon dispatches them off its control read loop), so a test
// swapping the seam races the in-flight create that is reading it.
var startSessionMu sync.RWMutex

// spawn calls the current seam. Every production call site goes
// through here.
func spawn(opts session.Options) (*session.Session, error) {
	startSessionMu.RLock()
	fn := startSession
	startSessionMu.RUnlock()
	return fn(opts)
}

// SetStartSessionForTest swaps the PTY spawn seam and returns a
// restore func. Test-only, and exported because the daemon's own
// tests (a different package) need to hold a create open long enough
// to prove the control loop keeps serving other clients. Mirrors the
// existing Daemon.Registry() "exposed for tests" escape hatch.
func SetStartSessionForTest(fn func(session.Options) (*session.Session, error)) func() {
	startSessionMu.Lock()
	prev := startSession
	startSession = fn
	startSessionMu.Unlock()
	return func() {
		startSessionMu.Lock()
		startSession = prev
		startSessionMu.Unlock()
	}
}

// ErrWorktreeDirty is returned by Kill when the session is backed by
// a worktree with uncommitted changes and force=false. Callers (the
// daemon) translate this into a wire.FrameError with code
// wire.ErrCodeWorktreeDirty so the GUI can confirm with the user.
var ErrWorktreeDirty = errors.New("registry: worktree has uncommitted changes")

// ErrNoLiveSession is returned by ResolvePrompt when the session is
// known but has no running process to paste into — it is being
// restarted, or it exited in the window between the offer being drawn
// and the user clicking Paste. Distinct from ErrNotFound on purpose:
// the daemon swallows ErrNotFound (an unknown id is a benign race with
// a close), and swallowing this one too would take the note away with
// no explanation at all.
var ErrNoLiveSession = errors.New("registry: session has no running process")

// Entry pairs persisted metadata with the live session. The session is
// nil for entries loaded from disk that haven't been started this run.
type Entry struct {
	ID             string
	Name           string
	Color          string
	Order          int
	Created        time.Time
	Agent          string // canonical agent ID; "" = generic shell
	ProjectID      string // owning project; "" = default project
	WorktreePath   string // absolute path of the git worktree backing this session; "" = none
	WorktreeBranch string // branch backing the worktree (informational; e.g. for sidebar tooltip)
	// AgentSessionID is the id the agent CLI uses to identify this
	// conversation. For agents that accept a caller-chosen id at first
	// launch (Claude: --session-id) this equals Entry.ID. For agents
	// whose id is auto-generated (Codex) it's captured post-spawn from
	// the agent's session-rollout file. Empty ⇔ not yet captured /
	// agent does not support per-id resume; Restart then falls back to
	// the agent's generic ResumeCmd. Daemon-internal — not on the wire.
	AgentSessionID string
	LastError      string           // human-readable error from last failed Start/Revive; cleared on success
	sess           *session.Session // nil ⇔ not running this lifetime
	// token is the HIVE_SESSION_TOKEN the current process tree was
	// spawned with (see hiveEnv). Memory only: never persisted, never
	// in Info(), never on the wire. "" ⇔ not spawned this lifetime.
	token string

	// Kind is wire.KindACP for a session driven over the Agent Client
	// Protocol (spec 496); "" or wire.KindPTY for a terminal session.
	// Persisted. An ACP entry never has a sess: its live process is acp.
	Kind string
	// SpawnedBy is the principal that created the entry ("" = the
	// user), stamped by the daemon from the creating connection.
	SpawnedBy string
	// ACPMode is CreateSpec.ACPMode, persisted ("" = the ceiling).
	ACPMode string
	// ResultSchema is CreateSpec.ResultSchema, persisted: the schema an
	// ACP session's submit_result data must satisfy. nil = none.
	ResultSchema json.RawMessage
	// UntrustedConfigOK is the user's confirmation that this Codex or
	// Pi session may run in a folder they have not trusted (spec
	// explicit-folder-trust). Persisted: startACP refuses every start —
	// create, restart, revive, hand-back — without it.
	UntrustedConfigOK bool
	// preTrust: the session.json had no untrusted_config_ok key, so a
	// daemon from before explicit folder trust wrote it. Load only.
	preTrust bool
	// Orchestrator is the user's grant letting this session message its
	// siblings (spec 389). Persisted; read fresh on every send.
	Orchestrator bool
	// stateLog is the last stateLogCap wire states the session moved INTO
	// this run, oldest first, and stateSeq how many it has moved into in
	// all. In-memory, guarded by r.mu, written only by recordStateLocked.
	// A waiter (StateView) reads the steps since its last look, in order,
	// so a state reached and left between two looks — or while it was not
	// listening, or an exit followed by a revive — is not lost, and the
	// first of several matches is the one reported.
	stateLog []string
	stateSeq uint64
	// acp is the running ACP adapter for a KindACP entry, nil when
	// none runs this lifetime. See acp.go for the rest of its state.
	acp *acpSession
	// acpTx is a KindACP entry's transcript. In-memory only, and it
	// outlives the adapter so a dead session still shows what it said;
	// the next adapter's session/load rebuilds it from the agent's own
	// store.
	acpTx acp.Transcript
	// acpRes is the typed result of the latest prompt in this
	// transcript epoch. In-memory, like acpTx. Guarded by r.mu.
	acpRes acpResult
	// pins are the responses the agent pinned (spec 566), created on
	// first use. See pins.go for the locking rules.
	pins atomic.Pointer[pinSet]

	// switching is set while SetKind moves the entry between ACP and a
	// terminal: a second switch, and any new ACP turn, is refused with
	// ErrACPBusy until it ends. In-memory only. Guarded by r.mu.
	switching bool

	// kindGen counts kind switches (persistKind bumps it). In-memory only,
	// so a daemon restart starts every session at 0 again. Guarded by r.mu.
	kindGen int

	// Phase is the lifecycle phase surfaced to clients (see the
	// wire.Phase* constants). In-memory only: never persisted, so a
	// daemon restart can't strand an entry mid-create. The zero value
	// is wire.PhaseReady.
	Phase string

	// pendingChoice is the worktree-setup failure this entry is parked
	// on, or nil. In-memory, like Phase — see awaitingChoice for the
	// one bit that does survive a restart.
	pendingChoice *wire.PendingWorktreeChoice

	// planReview is the agent plan waiting on the user, or nil. Guarded
	// by r.mu; see planreview.go.
	planReview *planReview

	// neverSpawn marks an entry the boot revive must NOT fork a PTY
	// for. Set by MarkPendingRevive for an entry that was parked on a
	// worktree decision when the last daemon exited: it is dead by
	// definition (its resume state died with that daemon), and reviving
	// it would start a plain session in the project directory — the
	// silent fallback #451 removes. In-memory and boot-scoped; an
	// explicit user restart is a different, deliberate act and is not
	// blocked by it.
	neverSpawn bool

	// awaitingChoice marks an entry that was persisted by beginCreate
	// but never spawned, because its worktree setup is parked on a user
	// decision. It IS persisted, unlike Phase and pendingChoice: on the
	// next boot it is the only thing distinguishing such an entry from
	// an ordinary worktree-less session, and reviving one as a plain
	// session is precisely the silent fallback #451 removed. Boot marks
	// these dead instead; the resume state itself is never persisted.
	awaitingChoice bool

	// screenDigest is the hash of the visible screen as of the last
	// tick. The heuristic tier calls a session "working" when this
	// changes and "idle" when it stops changing — not when bytes
	// arrive, which is a different question with a different answer: a
	// measured idle Claude Code session writes an ESC[?6n
	// cursor-position query every 200ms forever, changing no cell.
	screenDigest uint64

	// state answers "what is this session doing right now". Created
	// lazily by machine() and replaced wholesale whenever a new
	// process is attached, which is what makes "a daemon restart, a
	// revive or a restart starts the session idle, on the heuristic
	// tier, with no remembered text" fall out with no clearing code.
	//
	// In-memory only, like Phase and NeedsAttention: nothing about it
	// is persisted, and TestMetaFileUnchangedByState holds that line.
	state *agentstate.Machine

	// focusedAt is the Unix-millisecond stamp of the last GUI focus
	// report (Registry.SetFocused, spec 553). In-memory only, like
	// state: never persisted.
	focusedAt int64

	// laya is this session's Laya classifier bookkeeping (spec 458). See
	// classify.go.
	laya layaEntry

	// captureCancel cancels the post-spawn AgentSessionID capture
	// goroutine when the session exits before capture completes.
	// nil when no capture is in flight.
	captureCancel context.CancelFunc

	// pendingPrompt is CreateSpec.InitialPrompt waiting for the user to
	// place it — agents that do not take a positional prompt. Surfaced
	// on SessionInfo so the client can offer paste/dismiss, and cleared
	// by ResolvePrompt either way.
	//
	// In-memory only, like Phase and state: it is not in MetaFile, and
	// Revive rebuilds argv without it. A daemon restart between create
	// and the user placing it therefore loses the prompt — which is
	// why ideaID below is not resolved until the paste happens.
	pendingPrompt string
	// ideaID is CreateSpec.IdeaID: the idea this session was started
	// from, flipped to `started` once the prompt is delivered. Also
	// in-memory only, and for the same reason.
	ideaID string

	// Session messaging (spec 338). All in-memory only: a daemon restart
	// disarms the bell and drops the queue, like pendingPrompt.
	//
	// pendingInputs is the FIFO of messages sent with queue=true while
	// the session was busy, drained ONE per idle transition by
	// drainTimer; pendingBytes is its total size. notifyWhenIdle is the
	// one-shot idle-ping arm. See deliver.go.
	pendingInputs  []string
	pendingBytes   int
	drainTimer     *time.Timer
	notifyWhenIdle bool
	// typedAt is when messaging last wrote into the PTY; see typedHold.
	typedAt time.Time
}

// Project is the registry-side representation of a project.
type Project struct {
	ID      string
	Name    string
	Color   string
	Cwd     string
	Order   int
	Created time.Time
	// WorktreeLabels names the project's worktree groups, keyed by
	// worktree path. Nil until the first label is set.
	WorktreeLabels map[string]string
	// RunWorktreeHooks opts the project in to the repo's own git hooks
	// on the worktree-creating `git worktree add` (see worktree.WithHooks).
	RunWorktreeHooks bool
	// FolderTrust is folderTrusted or folderUntrusted (see trust.go).
	// Never empty after load: a project written before the setting
	// existed is resolved by migration.
	FolderTrust string
	// TrustedCommits are commits the user trusted with TRUST_WORKTREE.
	// A worktree whose HEAD descends from one inherits the project's
	// trust while its agent config equals that commit's
	// (worktree.FromTrusted).
	TrustedCommits []string
	// RevokedWorktrees are worktree paths migration found failing the
	// provenance rule, until the user answers TRUST_WORKTREE for each.
	RevokedWorktrees []string
	// RevokedHeads is, per RevokedWorktrees path, the commit last seen
	// checked out there (wire.ProjectInfo.RevokedHeads).
	RevokedHeads map[string]string
}

// Info renders the project as a wire.ProjectInfo.
func (p *Project) Info() wire.ProjectInfo {
	return wire.ProjectInfo{
		ID:      p.ID,
		Name:    p.Name,
		Color:   p.Color,
		Cwd:     p.Cwd,
		Order:   p.Order,
		Created: p.Created.UTC().Format(time.RFC3339),
		// Copied, not aliased: Info() is called under r.mu and the
		// result outlives the lock (every broadcast site snapshots then
		// unlocks), so handing out the live map would let a reader walk
		// it while SetWorktreeLabel writes to it.
		WorktreeLabels:   maps.Clone(p.WorktreeLabels),
		RunWorktreeHooks: p.RunWorktreeHooks,
		FolderTrusted:    p.trusted(),
		RevokedWorktrees: slices.Clone(p.RevokedWorktrees),
		RevokedHeads:     maps.Clone(p.RevokedHeads),
	}
}

// machine returns the entry's state machine, creating it on first use.
// Lazy rather than assigned at every construction site because there
// are four of those (two disk-load paths, create, and the test
// helpers) and a nil machine is a panic, not a missing dot: an agent
// event that races a spawn must land somewhere.
//
// Mutating, so callers must hold r.mu — the machine has no lock of its
// own. Read-only callers use stateSnapshot instead, which is why Info()
// stays safe at the two sites that render an entry after releasing the
// lock.
// stateLogCap bounds Entry.stateLog. A wait that falls further behind than
// this reads the live state only.
const stateLogCap = 64

// recordStateLocked appends one step to the entry's state history. r.mu
// must be held.
func (e *Entry) recordStateLocked(state string) {
	e.stateLog = append(e.stateLog, state)
	if len(e.stateLog) > stateLogCap {
		e.stateLog = append(e.stateLog[:0], e.stateLog[len(e.stateLog)-stateLogCap:]...)
	}
	e.stateSeq++
}

func (e *Entry) machine() *agentstate.Machine {
	if e.state == nil {
		e.state = agentstate.New(time.Now())
	}
	return e.state
}

// stateSnapshot reads the entry's state without creating a machine.
// The zero Snapshot is idle-on-the-heuristic-tier-with-no-text, which
// is exactly what a session that has never been observed is, so "no
// machine yet" needs no special case anywhere.
func (e *Entry) stateSnapshot() agentstate.Snapshot {
	if e.state == nil {
		return agentstate.Snapshot{}
	}
	return e.state.Snapshot()
}

// needsAttention derives the wire's needs_attention flag from the
// session state. It is NOT a field.
//
// "Wants the user" and "what the session is doing" were two independent
// pieces of daemon state saying overlapping things, and every client
// then kept a third copy. Three answers to one question is how a
// session came to sit lit up forever while the GUI thought it had
// cleared it, and how a bell could look six seconds late: whichever
// copy you read, another one disagreed. There is now one.
//
// An agent-reported error counts: a turn that died is as much "come
// look" as a question, and without the flag it raised no pulse and no
// notification.
func needsAttention(state string) bool {
	return state == wire.StateWaitingInput || state == wire.StateWaitingPermission || state == wire.StateError
}

// Alive reports whether this entry has a live session attached.
func (e *Entry) Alive() bool { return e.sess != nil || e.acp != nil }

// isACP reports whether the entry is an ACP session.
// archiveCommitHook, when set by a test, runs between an archive's Closing
// phase and its commit: the gap a concurrent SetKind can land in.
var archiveCommitHook func(id string)

// archiveGuardLocked is the archive caller's condition, checked under r.mu
// next to the removal: the session is still the kind the caller listed, and
// is not mid kind switch. r.mu must be held.
func archiveGuardLocked(e *Entry, archive bool, g ArchiveGuard) error {
	if g.Kind != "" && (kindOrPTY(e.Kind) != g.Kind || (g.Gen != nil && e.kindGen != *g.Gen)) {
		return ErrKindMismatch
	}
	if archive && e.switching {
		return ErrArchiveBusy
	}
	return nil
}

func kindOrPTY(k string) string {
	if k == "" {
		return wire.KindPTY
	}
	return k
}

func (e *Entry) isACP() bool { return e.Kind == wire.KindACP }

// Session returns the live session, or nil.
func (e *Entry) Session() *session.Session { return e.sess }

// Info renders the entry as a wire.SessionInfo for the protocol.
func (e *Entry) Info() wire.SessionInfo {
	st := e.stateSnapshot()
	return wire.SessionInfo{
		ID:             e.ID,
		Name:           e.Name,
		Color:          e.Color,
		Order:          e.Order,
		Created:        e.Created.UTC().Format(time.RFC3339),
		Alive:          e.Alive(),
		Agent:          e.Agent,
		ProjectID:      e.ProjectID,
		WorktreePath:   e.WorktreePath,
		WorktreeBranch: e.WorktreeBranch,
		LastError:      e.LastError,
		PendingPrompt:  e.pendingPrompt,
		NotifyWhenIdle: e.notifyWhenIdle,
		Orchestrator:   e.Orchestrator,
		// Copied, not shared: Info snapshots escape r.mu and a caller
		// must not be able to mutate the entry's own pending choice.
		PendingWorktreeChoice: e.pendingChoiceCopy(),
		PendingPlanReview:     e.planReview.info(),
		Phase:                 e.Phase,
		Title:                 e.title(),
		NeedsAttention:        needsAttention(st.State),
		FocusedAt:             e.focusedAt,
		State:                 st.State,
		StateSource:           st.Source,
		LastPrompt:            st.LastPrompt,
		LastSummary:           st.LastSummary,
		PlanDone:              st.PlanDone,
		PlanTotal:             st.PlanTotal,
		CurrentTool:           st.CurrentTool,

		SubagentsRunning: st.SubagentsRunning,
		PinCount:         e.pinCount(),

		Kind:      e.Kind,
		KindGen:   e.kindGen,
		SpawnedBy: e.SpawnedBy,
	}
}

// pendingChoiceCopy returns a copy of the entry's parked
// worktree-setup question, or nil. Copied because Info() snapshots
// outlive r.mu: handing out the pointer would let a client-side
// reader race the resolve that clears it.
func (e *Entry) pendingChoiceCopy() *wire.PendingWorktreeChoice {
	if e.pendingChoice == nil {
		return nil
	}
	c := *e.pendingChoice
	return &c
}

// title returns the window title of the live session, truncated to the
// wire cap. Read through to the session rather than mirrored into a
// field on Entry: that makes "no live process ⇒ no title" fall out for
// free, so death, restart and daemon boot need no clearing code (which
// is exactly the discipline the mirrored Phase field does require, at
// four separate `e.sess = …` sites).
func (e *Entry) title() string {
	if e.sess == nil {
		return ""
	}
	return truncateTitle(e.sess.Title())
}

// truncateTitle caps a window title at wire.MaxTitleLen bytes. The title
// is whatever the child process chose to emit, so it is bounded at the
// boundary rather than trusted — it is rebroadcast to every connected
// client each time it changes.
func truncateTitle(t string) string {
	if len(t) <= wire.MaxTitleLen {
		return t
	}
	// Byte-slice, then drop any partial rune left at the tail so the
	// field stays valid UTF-8 for JSON encoding.
	return strings.ToValidUTF8(t[:wire.MaxTitleLen], "")
}

// Registry is the daemon-side authoritative store of sessions and
// the projects they belong to.
type Registry struct {
	mu sync.Mutex
	// inboxSend hands a note to a Claude session's own inbox (spec 338,
	// phase 2); tests replace it. Nil disables the socket strategy.
	inboxSend func(ids []string, text string) error
	// piInboxSend hands a note to a Pi session's Hive extension (phase 3),
	// given the session's inbox socket path. Swapped in tests.
	piInboxSend func(sockPath, text string) error
	entries     map[string]*Entry
	order       []string
	stateDir    string
	// quarantined counts corrupt state files load() set aside (persist.go).
	quarantined atomic.Int32

	// lastFocusID / lastFocusAt are the newest SET_FOCUSED_SESSION
	// report (hud.go). dictation is the capture HUD's settings, loaded
	// at Open. All guarded by r.mu.
	lastFocusID string
	lastFocusAt int64
	dictation   wire.Dictation

	// socketPath is the daemon's EVENTS socket — not its control
	// socket. Set once by the daemon right after Open (SetSocketPath);
	// the registry has no way to know it otherwise, and it is what
	// create, Revive and Restart put in a spawned agent's HIVE_SOCKET
	// so its hooks/extension know where to dial back. Events-only on
	// purpose: everything downstream of a session inherits this
	// environment, and reporting state is the whole of what it should
	// be able to do (2026-09 audit, finding 2).
	socketPath string
	// hivedPath is the resolved absolute path of the running hived
	// binary (os.Executable() + filepath.EvalSymlinks, done once at
	// daemon start). Set by SetHivedPath; "" if it could not be
	// resolved, in which case agent.SpawnInfo carries it through
	// unresolved and the Claude adapter skips wiring hooks.
	hivedPath string

	// parked holds the resume state of creates waiting on a user
	// decision about worktree setup, keyed by session id. Guarded by
	// its own mutex, never r.mu or r.gitMu: the whole point of parking
	// as state is that an indefinite wait holds no lock anyone else
	// needs. See create.go's parkWorktreeChoice / ResolveWorktreeChoice.
	parkedMu sync.Mutex
	parked   map[string]*parkedCreate

	// answerers is how many connected clients could answer a question
	// put to the user, such as a worktree-setup dialog. Set by the
	// daemon, which is the only layer that knows about connections (see
	// SetAnswerers). Guarded by r.mu.
	//
	// answerersSet false means "assume a client", which is what a bare
	// Registry in a unit test wants: park, so the parking behaviour is
	// testable without wiring a daemon. Production always sets it.
	answerers    int
	answerersSet bool

	// reviewAnswerers is how many of those clients run the plan-review
	// plugin's UI, the only thing that can show a plan review. A GUI
	// with the plugin disabled or failed can answer a worktree choice
	// but not a review. Same lock and same "unset means assume a
	// client" rule as answerers. See SetReviewAnswerers.
	reviewAnswerers    int
	reviewAnswerersSet bool

	// planReviewSource reports, at spawn, whether plan review is on and
	// who reviews a Claude plan. Set once by the daemon (the plugin
	// manager owns both answers); nil means off. Called without r.mu.
	planReviewSource func() (on bool, reviewer string)

	projects     map[string]*Project
	projectOrder []string

	// ideas is the whole idea inventory, keyed by id. No order slice:
	// ideas sort newest-first on read, so there is nothing for an
	// index file to be the authority over.
	ideas map[string]*IdeaFile

	// lastProjectColor / lastSessionColor remember the most recent
	// auto-assigned palette color so consecutive creates pick a
	// different one. Empty string = no bias.
	lastProjectColor string
	lastSessionColor string

	// Listeners are notified of every change. Slow listeners are dropped.
	listeners map[Listener]struct{}

	// projectListeners receive project events specifically. Kept
	// separate from listeners so a sidebar can subscribe to both
	// streams without filtering.
	projectListeners map[ProjectListener]struct{}

	// ideaListeners receive idea events. Separate for the same reason
	// projectListeners are.
	ideaListeners map[IdeaListener]struct{}

	// activityListeners receive ACTIVITY deltas. Separate for the same
	// reason ideaListeners are, and because activity is the highest
	// frequency feed the registry has: a slow activity consumer must
	// not cost a client its session events.
	activityListeners map[ActivityListener]struct{}
	// acpListeners receive ACP_TRANSCRIPT messages (spec 496).
	acpListeners map[AcpListener]struct{}
	// pinsListeners receive PINS_CHANGED deltas (spec 566).
	pinsListeners map[PinsListener]struct{}
	// closing holds the ids kill has taken out of entries but not yet
	// finished tearing down (PTY, worktree, session directory). A
	// restore of one of them is refused with ErrClosing until it is
	// done: landing mid-teardown, it would have its new session
	// directory — session.json and pins — deleted by the close. Guarded
	// by r.mu.
	closing map[string]bool

	// createMu serializes the synchronous prefix of Create (id/color
	// resolution, name planning, order splicing). The daemon now runs
	// Create off its control read loop, so without this two rapid ⌘N
	// presses could interleave and land in a surprising order.
	createMu sync.Mutex

	// gitMu serializes the git subprocesses that create and remove
	// worktrees. Concurrent `git worktree add`/`remove` in one repo
	// collide on index.lock.
	//
	// Lock ordering rule: NEVER acquire gitMu while holding r.mu. The
	// create tail takes gitMu and then setPhase takes r.mu, so the
	// reverse order anywhere is an ABBA deadlock.
	//
	// ponytail: one global git lock; key it per repo root if
	// multi-repo create throughput ever matters.
	// archiveMu serializes Unarchive against DeleteArchived so a delete
	// can't remove the worktree of a session that was just unarchived.
	// Lock order: archiveMu > gitMu > r.mu; never taken under r.mu.
	archiveMu sync.Mutex
	gitMu     sync.Mutex

	// tickStop closes when Close runs, stopping the state ticker.
	tickStop chan struct{}
	// tickOnce guards tickStop against a double Close.
	tickOnce sync.Once
	// tickDone closes when the state ticker has returned.
	tickDone chan struct{}

	// classifier is the Laya classifier loop's state (spec 458). See
	// classify.go.
	classifier classifierState

	// trustMigrate lists the projects load() resolved from a
	// project.json written before explicit folder trust; drained by
	// MigrateFolderTrust. Guarded by r.mu.
	trustMigrate []string
	// trustAware is true once MigrateFolderTrust has run on this state
	// directory: from then on a missing folder_trust means untrusted.
	trustAware bool
}

// Phase reports the entry's current lifecycle phase (wire.Phase*), or
// wire.PhaseReady when the id is unknown. Race-free accessor for
// readers outside the package — Entry.Phase itself is written under
// r.mu by the create/kill/restart paths.
func (r *Registry) Phase(id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[id]; ok {
		return e.Phase
	}
	return wire.PhaseReady
}

// setPhase records a lifecycle phase and broadcasts it. Takes r.mu, so
// callers must not already hold it (and must not hold gitMu ordering
// backwards — see Registry.gitMu). No-op when the entry is gone or
// already in that phase, so a redundant transition costs no event.
func (r *Registry) setPhase(id, phase string) {
	r.mu.Lock()
	e, ok := r.entries[id]
	if !ok || e.Phase == phase {
		r.mu.Unlock()
		return
	}
	e.Phase = phase
	info := e.Info()
	// broadcastLocked, not broadcast: broadcast takes r.mu and
	// sync.Mutex is not reentrant.
	r.broadcastLocked(wire.SessionEventUpdated, info)
	r.mu.Unlock()
}

// attachSessionHooks wires a freshly-assigned session's reports back to
// this registry, and gives the entry a fresh state machine to feed.
// Called at each site that assigns Entry.sess, so a session created,
// restarted or revived all report alike — and all start idle, which is
// the whole reason the machine is replaced here rather than cleared
// field by field at each of those sites.
//
// Safe to call while holding r.mu: the setters take only the session's
// own lock, and the hooks they install take only r.mu (never both at
// once, since the session releases its lock before invoking them). The
// resulting order is one-way, r.mu → session.mu, matching every other
// registry→session call.
func (r *Registry) attachSessionHooks(e *Entry, sess *session.Session) {
	prevState := e.stateSnapshot().State
	e.state = agentstate.New(time.Now())
	if now := e.stateSnapshot().State; now != prevState {
		e.recordStateLocked(now) // a revive's reset to idle is a step too
	}
	// A new process is a new screen history: nothing Laya was asked
	// about the old one applies (spec 458).
	e.laya = layaEntry{}
	id := e.ID
	sess.SetTitleHook(func(string) { r.noteTitleChange(id) })
	sess.SetBellHook(func() { r.noteBell(id) })
	sess.SetStatusHook(func(sts []session.Status) { r.noteOSC(id, sts) })
	e.screenDigest = sess.ScreenDigest()
}

// noteBell marks an entry as wanting attention after its session rang
// the terminal bell, and announces it.
//
// The already-set guard is what makes an unthrottled hook affordable:
// a program that rings in a loop costs one bool compare per bell after
// the first, instead of a broadcast to every connected client. The
// session deliberately does not throttle for this reason — "wants
// attention" does not get truer the second time.
//
// The bell also moves the session state to waiting_input: on the
// heuristic tier it is the only "the program wants you" signal there
// is. Nothing but the user looking clears it again — see
// Machine.ClearWaiting — so a program that rings and then carries on
// redrawing cannot bury its own request for attention.
func (r *Registry) noteBell(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok {
		return
	}
	prev := e.stateSnapshot()
	if e.machine().Bell(time.Now()) {
		r.announceStateLocked(e, prev, "bell")
	}
}

// noteOSC folds the OSC 7501 status reports one PTY read contained into
// the session's state machine (spec 517) and announces the net change
// once. The tier's rules live in Machine.OSC; folding the whole read
// under one lock keeps a burst of reports to a single broadcast.
func (r *Registry) noteOSC(id string, sts []session.Status) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok {
		return
	}
	prev := e.stateSnapshot()
	m := e.machine()
	now := time.Now()
	for _, st := range sts {
		m.OSC(st.State, st.Kind, now)
	}
	r.announceStateLocked(e, prev, "osc")
}

// ApplyAgentEvent folds one hook/extension-reported observation
// (wire.AgentEvent, arrived over a ModeEvent connection) into the
// named session's state machine, and broadcasts if it changed
// anything. Unknown session id is a silent no-op — the daemon's
// ModeEvent arm has already resolved that case into "log + close", and
// a hook racing a session's own teardown is an ordinary occurrence,
// not something worth a second log line here.
//
// The entry's machine is never nil (see Entry.machine), so an event
// that races a spawn — the entry exists, Phase != Ready — is applied
// rather than dropped.
func (r *Registry) ApplyAgentEvent(id string, ev wire.AgentEvent) error {
	// A reporter's clock is not ours to trust. Since Machine.Apply
	// orders events by this stamp and trusted() measures staleness from
	// it, one future-dated event would otherwise freeze the session for
	// good: every later event sorts older and is dropped, and
	// now.Sub(hookSeenAt) stays negative so the heuristic tier can never
	// reclaim it either. Clamping forward-dated stamps to now keeps the
	// wire contract's promise that a clock the daemon does not control
	// cannot drop an otherwise-valid event.
	parsed, parseErr := time.Parse(time.RFC3339Nano, ev.At)
	r.mu.Lock()
	defer r.mu.Unlock()
	// Sampled under the lock: for the documented empty/unparseable
	// fallback the daemon's own clock IS the ordering key, so reading it
	// outside would let two events be stamped in one order and applied
	// in the other — the exact inversion Machine.Apply's guard exists to
	// stop.
	now := time.Now()
	at := parsed
	if parseErr != nil || at.After(now) {
		at = now
	}
	e, ok := r.entries[id]
	if !ok {
		return ErrNotFound
	}
	// An ACP session's state comes from its ACP stream alone. A hook or
	// extension report for it (a Pi extension under the adapter) would
	// flip the tier away from the authoritative one.
	if e.isACP() {
		return nil
	}
	prev := e.stateSnapshot()
	aev := agentstate.Event{
		Kind:   ev.Kind,
		Source: ev.Source,
		At:     at,
		Text:   ev.Text,
		// The daemon's own clock, so a tool's duration is measured
		// across two of OUR readings rather than across two reporter
		// processes' clocks. See agentstate.Event.Now.
		Now:    now,
		Tool:   ev.Tool,
		Target: ev.Target,
		CallID: ev.CallID,
		OK:     ev.OK,
		Items:  ev.Items,

		AgentID:       ev.AgentID,
		AgentType:     ev.AgentType,
		RunningAgents: ev.RunningAgents,

		Instance: ev.Instance,
		Seq:      ev.Seq,
	}
	// A heartbeat repeating a report already applied: proof of life,
	// or a restore after the heuristic tier took over. It carries no
	// tool or plan change, so the activity frame is the bare liveness
	// one every accepted report gets — clients need the moved stale_at,
	// or a live, quiet Pi would read stale after HookStaleAfter.
	if handled, restored := e.machine().Replay(aev); handled {
		if restored {
			r.announceStateLocked(e, prev, "replay")
		}
		r.broadcastActivityLocked(e, wire.AgentEventPing)
		return nil
	}
	changed := e.machine().Apply(aev)
	if changed {
		r.announceStateLocked(e, prev, ev.Kind)
	}
	// Activity fans out on its own channel regardless of whether the
	// session's STATE changed: a second tool in the same step moves no
	// dot but is exactly what the timeline exists to show.
	r.broadcastActivityLocked(e, ev.Kind)
	return nil
}

// debugState is HIVE_DEBUG_STATE=1: log every state transition with
// what caused it. The one tool that turns "the dot is wrong" into a
// transcript — read once so the hot path pays a bool.
var debugState = os.Getenv("HIVE_DEBUG_STATE") == "1"

// logStateLocked prints one transition line when debugState is on.
// reason names the feeder (bell / output / tick / clear / exit / event
// kind) so a wrong dot can be traced to the observation that moved it.
func logStateLocked(e *Entry, prev, cur agentstate.Snapshot, reason string) {
	if !debugState {
		return
	}
	log.Printf("state: %s %s -> %s src=%s reason=%s",
		e.ID, stateName(prev.State), stateName(cur.State), sourceName(cur.Source), reason)
}

func stateName(s string) string {
	if s == wire.StateIdle {
		return "idle"
	}
	return s
}

func sourceName(s string) string {
	if s == wire.StateSourceHeuristic {
		return "heuristic"
	}
	return s
}

// announceStateLocked broadcasts a state change and raises attention
// when the new state is one the user has to act on.
//
// Attention is only ever raised for a session whose state came from the
// agent itself (a hook, an extension, ACP, or the program's own OSC 7501
// status report, spec 517), or from the Laya classifier (spec 458) — which reads the
// screen for exactly the question "is this waiting on the user", and
// which the user opted into. The heuristic tier deliberately does not
// participate:
// "no bytes for two seconds" is true of every `ls` in every shell, and
// turning that into the flag that drives desktop notifications would
// make the flag worthless within a minute of use. On that tier the bell
// remains the only thing that asks for the user, exactly as before.
func (r *Registry) announceStateLocked(e *Entry, prev agentstate.Snapshot, reason string) {
	cur := e.stateSnapshot()
	if cur == prev {
		return
	}
	logStateLocked(e, prev, cur, reason)
	if cur.State != prev.State {
		e.recordStateLocked(cur.State)
	}
	// Both kinds when the derived flag moved, attention first: clients
	// key notifications off "attention" and glyphs off "state", this is
	// one moment that genuinely is both, and "attention" is the one
	// older consumers know. Two notifications of one fact — not two
	// facts.
	if needsAttention(cur.State) != needsAttention(prev.State) {
		r.broadcastLocked(wire.SessionEventAttention, e.Info())
	}
	r.broadcastLocked(wire.SessionEventState, e.Info())
	r.settleSendStateLocked(e, prev, cur)
}

// ResolvePrompt settles a session's pending opening prompt: paste it
// into the PTY, or discard it.
//
// The user decides when, and that is the whole design. Hive used to
// type the prompt itself on the first idle edge after the session had
// been working, which is not a signal that the agent is ready for
// input: measured, `codex` in a fresh directory is still sitting on
// its "do you trust the contents of this directory?" gate at that
// edge, and that gate is a numbered menu — it swallowed a unique
// marker whole, echoing nothing, while an automatic Enter would have
// answered it "Yes, continue". No heuristic available here can tell a
// prompt box from a startup gate. The person looking at the terminal
// can.
//
// Pasted, never submitted: the text lands in the agent's input box and
// the user presses Enter.
//
// A live process is required BEFORE anything is cleared — see
// ErrNoLiveSession. Past that check the clear is unconditional, so the
// affordance cannot fire twice and a failed write does not strand it.
func (r *Registry) ResolvePrompt(id string, paste bool) error {
	r.mu.Lock()
	e, ok := r.entries[id]
	if !ok {
		r.mu.Unlock()
		return ErrNotFound
	}
	prompt, sess, ideaID := e.pendingPrompt, e.sess, e.ideaID
	if prompt == "" {
		r.mu.Unlock()
		return nil
	}
	// Checked BEFORE anything is cleared. Clearing first and finding
	// out afterwards was the whole bug: the bar vanished exactly as it
	// does on success, the note never reached the terminal, and the
	// error was swallowed downstream — so the user lost the note and
	// was told nothing. Reachable without any exit race, because
	// Restart nils e.sess while a prompt is still pending.
	//
	// The offer is deliberately LEFT STANDING so it can be clicked
	// again once the process is back.
	if paste && sess == nil {
		r.mu.Unlock()
		return ErrNoLiveSession
	}
	e.pendingPrompt = ""
	info := e.Info()
	r.broadcastLocked(wire.SessionEventUpdated, info)
	r.mu.Unlock()

	if !paste {
		// Dismissed. The idea is deliberately left open: nothing was
		// handed over, so the note stays where the user can start it
		// again.
		log.Printf("registry: opening prompt for %s dismissed", id)
		return nil
	}
	if _, err := sess.Write([]byte(prompt)); err != nil {
		log.Printf("registry: pasting the opening prompt for %s: %v", id, err)
		return err
	}
	// Claimed on paste, unlike the old automatic path: the user asked
	// for this one with the terminal in front of them, so the note has
	// demonstrably reached where they wanted it.
	r.linkIdeaToSession(ideaID, id)
	return nil
}

// SetAttention records whether a session still wants the user's
// attention, announcing the change. Clients call it (through
// UPDATE_SESSION) when the user focuses a session — only the client
// knows the user has actually looked.
//
// Returns without broadcasting when nothing changed, so a GUI that
// re-asserts "focused" on every render costs nothing.
func (r *Registry) SetAttention(id string, want bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok {
		return ErrNotFound
	}
	// "The user has now looked" — the one thing only a client can
	// observe. It resolves the wait, and the flag follows from that
	// rather than being set beside it.
	//
	// want=true is accepted for protocol compatibility but does not
	// invent a wait: nothing in the tree sends it, and a client
	// asserting "this session wants me" would be a second writer of the
	// state this consolidation exists to give one owner.
	prev := e.stateSnapshot()
	if want || !e.machine().ClearWaiting() {
		return nil
	}
	r.announceStateLocked(e, prev, "clear")
	return nil
}

// noteTitleChange announces an entry after its session reported a new
// window title. Emitted as SessionEventTitle, not SessionEventUpdated —
// see the constant's comment for why the two are kept apart. Installed on the session as a hook at the two sites that
// assign Entry.sess, and invoked from the session's readLoop goroutine
// with no session lock held — which is what keeps the registry→session
// import direction from becoming a lock cycle.
//
// There is no unchanged-guard here: the session already coalesces and
// only calls the hook when the title actually changed. The title itself
// is re-read via Info() rather than taken from the argument, so what
// clients receive is always the entry's current state.
func (r *Registry) noteTitleChange(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok || e.sess == nil {
		return
	}
	r.broadcastLocked(wire.SessionEventTitle, e.Info())
}

// killDropParkedAgain re-sweeps the parked map after a kill has
// removed the entry, closing the race where a park lands between the
// kill's first sweep and its delete. Idempotent: the common case finds
// nothing.
func (r *Registry) killDropParkedAgain(id string) {
	if plan, parked := r.dropParked(id); parked {
		log.Printf("registry: kill %s: a worktree park landed mid-kill; discarding it", id)
		r.discardWorktree(plan)
	}
}

// MarkPendingRevive puts every entry that has no live session into
// PhaseReviving. The daemon calls this on the boot path BEFORE it
// binds its socket, so the first snapshot any client can see already
// says "starting" instead of the alive:false + PhaseReady combination
// that every client reads as death — an entry loaded from disk has no
// session yet, and reviveAll forks its PTY later, sequentially.
// Phases are in-memory only, so this can never persist.
//
// The phase is PhaseReviving rather than PhaseSpawning precisely so it
// stays exclusive to this boot path: finishCreate parks an in-flight
// create in PhaseSpawning with no session either, and a claim that
// accepted that phase would let the boot revive fork a second PTY for
// a session someone is already creating.
//
// It returns the ids it marked: the entries restored from disk, which
// are the only ones the boot revive may touch. A session a client
// creates while that revive is still running is not restored — it has
// a PTY of its own, or a reason it has none — and must never be forked
// over (see Daemon.reviveAll).
func (r *Registry) MarkPendingRevive() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var marked []string
	for _, e := range r.entries {
		// An entry parked on a worktree decision was registered but
		// never spawned, and the {spec, plan} needed to resume it died
		// with the old daemon. Reviving it would start a plain session
		// in the project directory — the silent fallback #451 exists to
		// remove — so it comes back dead, saying why. The marker is
		// cleared and re-persisted so this happens once, not on every
		// subsequent boot.
		if e.awaitingChoice {
			e.awaitingChoice = false
			e.LastError = "worktree setup was interrupted by a daemon restart before this session started; create it again"
			// PhaseReady + alive:false is what every client renders as
			// a dead session, which is what this is. But PhaseReady is
			// also exactly what ReviveWithPhase claims, so the phase
			// alone cannot keep the revive pass off it — hence the
			// explicit flag. (An earlier revision set only the phase,
			// and the boot revive forked a plain session over the top
			// of it, reinstating the bug this feature removes.)
			e.Phase = wire.PhaseReady
			e.neverSpawn = true
			r.persistEntryLoggedLocked(e, "boot (parked worktree choice)")
			continue
		}
		if e.sess == nil && e.Phase == wire.PhaseReady {
			e.Phase = wire.PhaseReviving
			marked = append(marked, e.ID)
		}
	}
	return marked
}

// setPhaseIf moves the entry from one phase to another only if it is
// still in `from`, reporting whether it did. The compare and the set
// share one critical section, which is what makes a phase bracket
// safe against a concurrent lifecycle op: a kill that moved the entry
// to PhaseChecking while we were spawning must not be flipped back to
// ready underneath the GUI.
func (r *Registry) setPhaseIf(id, from, to string) bool {
	r.mu.Lock()
	e, ok := r.entries[id]
	if !ok || e.Phase != from {
		r.mu.Unlock()
		return false
	}
	if from == to {
		r.mu.Unlock()
		return true
	}
	e.Phase = to
	info := e.Info()
	r.broadcastLocked(wire.SessionEventUpdated, info)
	r.mu.Unlock()
	return true
}

// SetSocketPath records the daemon's events socket — the one spawned
// sessions get as HIVE_SOCKET. Called once by the daemon right after
// Open, before any session can be created. Passing the control socket
// here would hand every agent child session-creation rights.
func (r *Registry) SetSocketPath(p string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.socketPath = p
}

// SetAnswerers records how many connected clients can answer a
// question put to the user (a worktree-setup dialog). Called by the
// daemon on every change.
func (r *Registry) SetAnswerers(n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answerers, r.answerersSet = n, true
}

// SetReviewAnswerers records how many connected clients can show a plan
// review: those running the plan-review plugin's UI. Called by the
// daemon on every change. Dropping to zero withdraws every pending
// review with wire.PlanReviewNoClient, so the agent falls back to its
// own terminal approval instead of waiting days for a UI that left.
func (r *Registry) SetReviewAnswerers(n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reviewAnswerers, r.reviewAnswerersSet = n, true
	if n > 0 {
		return
	}
	for _, e := range r.entries {
		if e.planReview != nil {
			r.finishPlanReviewLocked(e, wire.PlanReviewDecision{Status: wire.PlanReviewNoClient})
		}
	}
}

func (r *Registry) canReviewLocked() bool {
	return !r.reviewAnswerersSet || r.reviewAnswerers > 0
}

// SetPlanReviewSource installs the spawn-time answer to "is plan review
// on, and who reviews Claude's plans". The daemon calls it once.
func (r *Registry) SetPlanReviewSource(f func() (on bool, reviewer string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.planReviewSource = f
}

// canAskUser reports whether a client capable of answering a parked
// question is connected.
func (r *Registry) canAskUser() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.canAskUserLocked()
}

func (r *Registry) canAskUserLocked() bool {
	return !r.answerersSet || r.answerers > 0
}

// SetHivedPath records the resolved absolute path of the running
// hived binary. Called once by the daemon at startup; "" (the zero
// value) means it could not be resolved, which the Claude adapter
// treats as "skip wiring hooks" rather than an error.
func (r *Registry) SetHivedPath(p string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hivedPath = p
}

// hiveEnv returns the HIVE_SESSION_ID / HIVE_SOCKET / HIVE_SESSION_TOKEN
// variables every spawned session's environment carries, so an agent's
// hook or extension tier (and, per spec 337, anything else that wants to
// dial the daemon back) knows its own id, where to reach it, and how to
// prove the id is its own. HIVE_SOCKET is the daemon's events socket;
// see socketPath.
//
// Every call is a spawn, so every call issues the entry a fresh token:
// a restarted or revived session's old process tree cannot keep
// speaking as it. The token lives only on the in-memory entry — sessions
// die with the daemon, so there is nothing to persist. Takes r.mu.
func (r *Registry) hiveEnv(id string) []string {
	tok := newSessionToken()
	r.mu.Lock()
	sock := r.socketPath
	if e, ok := r.entries[id]; ok {
		e.token = tok
	}
	r.mu.Unlock()
	return []string{"HIVE_SESSION_ID=" + id, "HIVE_SOCKET=" + sock, "HIVE_SESSION_TOKEN=" + tok}
}

// newSessionToken returns 32 random bytes, hex-encoded.
func newSessionToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // documented never to fail since Go 1.24
	return hex.EncodeToString(b)
}

// VerifySessionToken reports whether token is the one session id's
// current process tree was spawned with. An unknown id, an entry not
// spawned this daemon lifetime, and an empty or wrong token are all
// just false, so a caller cannot tell them apart.
func (r *Registry) VerifySessionToken(id, token string) bool {
	r.mu.Lock()
	want := ""
	if e, ok := r.entries[id]; ok {
		want = e.token
	}
	r.mu.Unlock()
	// ConstantTimeCompare("", "") is 1: an entry with no token must
	// never accept an empty one.
	return want != "" && token != "" && subtle.ConstantTimeCompare([]byte(want), []byte(token)) == 1
}

// HiveEnvForTest exposes hiveEnv to other packages' tests, so the
// daemon can assert on the environment it actually hands a session.
// It issues a new token, like any spawn.
func (r *Registry) HiveEnvForTest(id string) []string { return r.hiveEnv(id) }

// SessionTokenForTest returns session id's current token without
// rotating it, so other packages' tests can open session connections.
func (r *Registry) SessionTokenForTest(id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[id]; ok {
		return e.token
	}
	return ""
}

// spawnInfo builds the agent.SpawnInfo a Def.SpawnArgs call needs.
// Takes r.mu.
func (r *Registry) spawnInfo() agent.SpawnInfo {
	// One read of agent-settings.json per spawn, shared by SpawnArgs and
	// SpawnEnv so they cannot disagree (#457). Read before r.mu: it is
	// file I/O.
	st := agent.SpawnSettings()
	r.mu.Lock()
	source := r.planReviewSource
	r.mu.Unlock()
	// Outside r.mu: the source asks the plugin manager, which must never
	// wait on the registry's lock.
	st.PlanReview, st.PlanReviewer = false, agent.PlanReviewerExternal
	if source != nil {
		on, reviewer := source()
		st.PlanReview = on
		if reviewer == agent.PlanReviewerHive {
			st.PlanReviewer = agent.PlanReviewerHive
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return agent.SpawnInfo{HivedPath: r.hivedPath, StateDir: r.stateDir, SocketPath: r.socketPath, Settings: &st}
}

// answersStatusQuery reports whether a session started for agentID gets
// the OSC 7501 capability reply (spec 517). An agent id is not enough: the
// catalog's built-in "shell" is what the launcher sends for a plain
// shell, and a plain shell that cats a hostile file must not receive one.
func answersStatusQuery(agentID string) bool {
	return agentID != "" && agentID != string(agent.IDShell)
}

// applyAgentSpawn appends everything the agent adapter adds at spawn —
// argv (Def.SpawnArgs, the hook wiring) AND environment (Def.SpawnEnv,
// the task-tool opt-in) — to opts. It is the ONLY place Restart and the
// boot-revive path add either, so neither can be added without the
// other.
//
// That pairing used to be a convention across three call sites and it
// broke: Restart appended the hooks but never the environment, so a
// restarted Claude session kept its hooks and silently lost its plan.
// The create path pairs them through agentDef instead.
func (r *Registry) applyAgentSpawn(opts *session.Options, id, agentID string) {
	// Every agent session answers an OSC 7501 capability query (spec
	// 517); a plain shell never does. Create sets the same flag.
	opts.AnswerStatusQuery = answersStatusQuery(agentID)
	def, ok := agent.Get(agent.ID(agentID))
	if !ok {
		return
	}
	sp := r.spawnInfo()
	sp.SessionID = id
	if def.SpawnArgs != nil {
		if extra := def.SpawnArgs(sp); len(extra) > 0 {
			opts.Cmd = append(append([]string(nil), opts.Cmd...), extra...)
		}
	}
	if def.SpawnEnv != nil {
		if extra := def.SpawnEnv(sp); len(extra) > 0 {
			opts.Env = append(append([]string(nil), opts.Env...), extra...)
		}
	}
}

// Open creates or loads a Registry rooted at stateDir. Existing
// metadata on disk is loaded; live sessions are not auto-started.
func Open(stateDir string) (*Registry, error) {
	if stateDir == "" {
		stateDir = statedir.Path()
	}
	r := &Registry{
		inboxSend:         agent.SendToClaude,
		piInboxSend:       agent.SendToPi,
		entries:           make(map[string]*Entry),
		parked:            make(map[string]*parkedCreate),
		stateDir:          stateDir,
		projects:          make(map[string]*Project),
		ideas:             make(map[string]*IdeaFile),
		listeners:         make(map[Listener]struct{}),
		projectListeners:  make(map[ProjectListener]struct{}),
		ideaListeners:     make(map[IdeaListener]struct{}),
		activityListeners: make(map[ActivityListener]struct{}),
		acpListeners:      make(map[AcpListener]struct{}),
		pinsListeners:     make(map[PinsListener]struct{}),
		closing:           make(map[string]bool),
		tickStop:          make(chan struct{}),
		tickDone:          make(chan struct{}),
	}
	if err := r.load(); err != nil {
		return nil, fmt.Errorf("registry: load: %w", err)
	}
	r.dictation = r.loadDictation()
	go r.tickStates()
	r.startClassifier()
	return r, nil
}

// stateTickInterval is how often the registry re-checks every live
// session for a quiet-timeout transition. It has to be well under
// agentstate.QuietAfter for "idle after two seconds" to mean two
// seconds and not four, and coarse enough that the work — one
// comparison per session under one lock — stays invisible.
const stateTickInterval = 500 * time.Millisecond

// tickStates drives the heuristic tier's only time-based transition:
// a session that stopped producing output has finished its turn.
//
// One goroutine for the whole registry, not one per session: the work
// is a timestamp comparison, and per-session timers would mean
// creating and cancelling one on every chunk of PTY output.
func (r *Registry) tickStates() {
	defer close(r.tickDone)
	t := time.NewTicker(stateTickInterval)
	defer t.Stop()
	for {
		select {
		case <-r.tickStop:
			return
		case now := <-t.C:
			r.mu.Lock()
			for _, id := range r.order {
				e := r.entries[id]
				if e == nil || e.sess == nil {
					continue
				}
				r.sampleStateLocked(e, now)
			}
			r.mu.Unlock()
		}
	}
}

// sampleStateLocked folds one observation of a live session into its
// state: the screen either changed since the last sample (it is
// working) or it has not changed for long enough to be idle.
//
// Sampling the rendered screen rather than counting bytes is the whole
// point; see Entry.screenDigest for the measurement that forced it.
func (r *Registry) sampleStateLocked(e *Entry, now time.Time) {
	// A session can die between any two samples — watchSessionExit nils
	// e.sess the moment the child exits, and it already recorded the
	// exit on the machine. The ticker checks this too; the check lives
	// here as well so the invariant belongs to the function rather than
	// to one of its callers.
	if e.sess == nil {
		return
	}
	prev := e.stateSnapshot()
	reason := ""
	if d := e.sess.ScreenDigest(); d != e.screenDigest {
		e.screenDigest = d
		if e.machine().Output(now) {
			reason = "output"
		}
	}
	if e.machine().Tick(now) {
		reason = "tick"
	}
	if reason != "" {
		r.announceStateLocked(e, prev, reason)
	}
}

// load reads index.json + every session.json under sessions/, plus
// the parallel projects/ tree. Missing files are tolerated; corrupt
// files are skipped with a best-effort recovery.
func (r *Registry) load() error {
	dir := SessionsDir(r.stateDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	pdir := ProjectsDir(r.stateDir)
	if err := os.MkdirAll(pdir, 0o700); err != nil {
		return err
	}

	sweepStaleTemps(dir, pdir)
	if _, err := os.Stat(trustAwareMarker(r.stateDir)); err == nil {
		r.trustAware = true
	}

	// Load projects first, so session->project lookups during
	// migration succeed.
	var pidx ProjectIndexFile
	r.readState(filepath.Join(pdir, "index.json"), &pidx)
	pseen := make(map[string]bool)
	for _, id := range pidx.Order {
		var meta ProjectMetaFile
		if !r.readState(filepath.Join(pdir, id, "project.json"), &meta) {
			continue
		}
		// Index position wins over meta.Order — see the session
		// loader below for why the per-entity copy is advisory.
		r.projects[meta.ID] = r.projectFromMeta(meta, len(r.projectOrder))
		r.projectOrder = append(r.projectOrder, meta.ID)
		pseen[meta.ID] = true
	}
	if dirs, err := os.ReadDir(pdir); err == nil {
		for _, d := range dirs {
			if !d.IsDir() || pseen[d.Name()] {
				continue
			}
			var meta ProjectMetaFile
			if !r.readState(filepath.Join(pdir, d.Name(), "project.json"), &meta) {
				continue
			}
			meta.Order = len(r.projectOrder)
			r.projects[meta.ID] = r.projectFromMeta(meta, meta.Order)
			r.projectOrder = append(r.projectOrder, meta.ID)
		}
	}

	// Ideas after projects (an idea names a project) and before
	// sessions, so a boot-time failure here is reported before any
	// session work happens.
	if err := r.loadIdeas(); err != nil {
		return err
	}

	var idx IndexFile
	r.readState(filepath.Join(dir, "index.json"), &idx) // OK if missing

	// Build entries from per-session metadata files. The index gives
	// order; any sessions present on disk but missing from the index
	// are appended to the end.
	seen := make(map[string]bool)
	for _, id := range idx.Order {
		var meta MetaFile
		if !r.readState(filepath.Join(dir, id, "session.json"), &meta) {
			continue
		}
		// Order comes from the index position, never from meta.Order:
		// the per-session copy is advisory and goes stale whenever a
		// sibling is killed or moved. Deriving it here also heals any
		// state dir already skewed by an older build.
		e := entryFromMeta(meta)
		e.Order = len(r.order)
		r.entries[meta.ID] = e
		r.order = append(r.order, meta.ID)
		seen[meta.ID] = true
	}
	// Catch sessions on disk not in the index.
	if dirs, err := os.ReadDir(dir); err == nil {
		for _, d := range dirs {
			if !d.IsDir() || seen[d.Name()] {
				continue
			}
			var meta MetaFile
			if !r.readState(filepath.Join(dir, d.Name(), "session.json"), &meta) {
				continue
			}
			ent := entryFromMeta(meta)
			ent.Order = len(r.order)
			r.entries[meta.ID] = ent
			r.order = append(r.order, meta.ID)
		}
	}
	// Explicit folder trust: an ACP session from before it ran with a
	// warning and no question, so it keeps running (as its project keeps
	// its trust) rather than being refused at the next revive. Only one
	// an older daemon wrote: a session this build wrote carries the key,
	// so a lost trust marker cannot grandfather a session the user was
	// asked about and refused.
	if !r.trustAware {
		for _, e := range r.entries {
			if e.Kind == wire.KindACP && e.preTrust && !e.UntrustedConfigOK {
				e.UntrustedConfigOK = true
				r.persistEntryLoggedLocked(e, "folder trust migration")
			}
		}
	}
	// Pins (spec 566): headers only, before any revive. Then drop pins
	// left beside a record that no longer exists.
	for _, e := range r.entries {
		r.loadPins(e)
	}
	sweepOrphanPinRecords(ClosedDir(r.stateDir))
	sweepOrphanPinRecords(ArchivedDir(r.stateDir))
	return nil
}

// List returns a snapshot of all entries in display order.
func (r *Registry) List() []wire.SessionInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]wire.SessionInfo, 0, len(r.order))
	for _, id := range r.order {
		if e := r.entries[id]; e != nil {
			out = append(out, e.Info())
		}
	}
	return out
}

// Get returns the entry for id, or nil.
func (r *Registry) Get(id string) *Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[id]
}

// ReviveWithPhase is Revive bracketed in wire.PhaseSpawning, for the
// daemon's background boot revive: a client that attaches while the
// PTY is still forking then gets "session is still starting" (and the
// GUI's phase spinner) instead of "session_dead".
//
// The bool reports whether this call owned the revive. False means
// another lifecycle op (create tail, restart, kill) held the entry
// and nothing was done — the caller decides whether to come back.
//
// Like Restart, ready is set AFTER Revive, not before: the whole
// point is that the phase covers the fork. Revive broadcasts
// alive:true from inside while the phase still reads "spawning", and
// the setPhase below is the later event that unsticks a client gating
// its attach on ready.
func (r *Registry) ReviveWithPhase(id string, opts session.Options) (bool, error) {
	// Claim the entry: the check and the set are one critical
	// section, so a kill or restart that got there first keeps it.
	// PhaseReviving is the boot pre-mark (see MarkPendingRevive) and
	// nothing else ever sets it, so accepting it here claims exactly
	// the entries this daemon restored from disk — and never an
	// in-flight create, which sits in PhaseSpawning with no session.
	// An entry that was parked on a worktree decision at the last
	// shutdown is dead, not restorable: the {spec, plan} it needed died
	// with that daemon. Checked BEFORE the phase claim, because it
	// sits in PhaseReady — which the claim below accepts.
	r.mu.Lock()
	e, known := r.entries[id]
	never := known && e.neverSpawn
	r.mu.Unlock()
	if never {
		return false, ErrNeverSpawn
	}
	if !r.setPhaseIf(id, wire.PhaseReady, wire.PhaseSpawning) &&
		!r.setPhaseIf(id, wire.PhaseReviving, wire.PhaseSpawning) {
		return false, nil
	}
	err := r.Revive(id, opts)
	// Compare-and-set on the way out too: a kill that started while
	// we were spawning has already moved the entry to PhaseChecking
	// or PhaseClosing, and clearing to ready there would show a
	// ready tile for a session being torn down.
	r.setPhaseIf(id, wire.PhaseSpawning, wire.PhaseReady)
	return true, err
}

// Revive starts a fresh process on the existing entry. No-op if the
// entry already has a live session. Used on daemon startup to bring
// previously-persisted sessions back to a usable state.
//
// If the entry's Agent is set, we re-resolve the agent's command via
// the agent package — this means an agent binary moved on disk
// between runs (e.g. nvm switch) is picked up automatically. If the
// agent ID is unknown (e.g. a future agent rolled back), we fall back
// to a generic shell.
//
// The cwd is taken from the entry's project (overridden by the
// worktree path when one exists). The caller's opts.Cwd is ignored
// when the entry has a project — daemon startup has no useful cwd
// to contribute, and using the daemon's launch dir leads to PATH
// resolution failures (e.g. project-local `node_modules/.bin`
// symlinks like `codex` won't be found if revive runs from `/`).
//
// Note: Phase 1.7 (disk-backed scrollback) will replay prior content
// on revive. Today the slot is preserved but starts blank.
func (r *Registry) Revive(id string, opts session.Options) error {
	r.mu.Lock()
	e, ok := r.entries[id]
	if !ok {
		r.mu.Unlock()
		return ErrNotFound
	}
	if e.Alive() {
		r.mu.Unlock()
		return nil
	}
	agentID := e.Agent
	wtPath := e.WorktreePath
	agentSessionID := e.AgentSessionID
	isACP := e.isACP()
	projectCwd := ""
	if p, ok := r.projects[e.ProjectID]; ok {
		projectCwd = p.Cwd
	}
	r.mu.Unlock()

	if projectCwd != "" {
		opts.Cwd = projectCwd
	}

	// If the entry is supposed to live in a worktree, prefer the
	// worktree path as cwd. If the dir vanished out-from-under us
	// (e.g. user removed it manually), self-heal: clear the worktree
	// fields and broadcast an updated event so the GUI drops the
	// worktree badge. The session falls back to the project cwd.
	if wtPath != "" {
		if _, err := os.Stat(wtPath); err == nil {
			opts.Cwd = wtPath
		} else {
			log.Printf("registry: revive %s: worktree %s missing; clearing", id, wtPath)
			r.mu.Lock()
			e.WorktreePath = ""
			e.WorktreeBranch = ""
			r.persistEntryLoggedLocked(e, "revive (worktree missing)")
			info := e.Info()
			r.mu.Unlock()
			r.broadcast(wire.SessionEventUpdated, info)
		}
	}

	// An ACP entry reopens its conversation over ACP: session/load of
	// the id session/new gave it, replaying the transcript. Boot revive,
	// Restart and Restore all arrive here.
	if isACP {
		return r.startACP(id, opts.Cwd, agentSessionID)
	}

	if agentID != "" && len(opts.Cmd) == 0 {
		if def, ok := agent.Get(agent.ID(agentID)); ok && len(def.Cmd) > 0 {
			// If we previously pinned this entry to an agent
			// conversation id (Claude --session-id at first launch,
			// or codex post-spawn capture), resume that exact
			// conversation. Otherwise the daemon-startup respawn
			// runs a bare agent in the cwd and re-introduces the
			// path-scoped ambiguity #165 fixed.
			if agentSessionID != "" && def.ResumeArgs != nil {
				opts.Cmd = def.ResumeArgs(agentSessionID, opts.Cwd)
			} else {
				opts.Cmd = def.Cmd
			}
			r.applyAgentSpawn(&opts, id, agentID)
		}
	}
	opts.Env = append(append([]string(nil), opts.Env...), r.hiveEnv(id)...)

	sess, err := spawn(opts)
	if err != nil {
		r.mu.Lock()
		e.LastError = err.Error()
		info := e.Info()
		r.mu.Unlock()
		r.broadcast(wire.SessionEventUpdated, info)
		return err
	}
	sess.ID = id

	r.mu.Lock()
	// Re-resolve before binding: spawn happens outside the lock, and
	// a Kill in that window deletes the entry and snapshots a nil
	// sess to close — so assigning here would attach a live shell to
	// an entry nobody owns. watchSessionExit would then find no entry
	// and return, leaving the process running with its cwd inside a
	// worktree kill has already removed.
	if cur, ok := r.entries[id]; !ok || cur != e {
		r.mu.Unlock()
		_ = sess.Close()
		return ErrNotFound
	}
	e.sess = sess
	r.attachSessionHooks(e, sess)
	e.LastError = ""
	// An agent whose id is captured after spawn (Codex) and that never
	// got one — it was restarted or revived before the capture landed —
	// captures from this process instead, so the next restart resumes
	// it. One already captured is kept. Background ctx: the capture
	// outlives this call and bounds itself.
	if e.AgentSessionID == "" {
		r.startAgentSessionIDCaptureLocked(context.Background(), e, opts.Cwd)
	}
	info := e.Info()
	r.mu.Unlock()
	r.broadcast(wire.SessionEventUpdated, info)
	go r.watchSessionExit(id, sess)
	return nil
}

// Restart terminates the agent process running in the session and
// respawns it in place. The Entry (its ID, Name, Color, Order, and
// worktree binding) is preserved — only the underlying PTY/process
// is recycled. If the agent has a ResumeCmd defined we use it so
// the new process picks up the prior conversation; otherwise we
// fall back to the agent's normal Cmd. If the session is already
// dead (e.sess == nil) we just respawn.
//
// Use cases:
//   - User updated agent skills/config and wants the agent to
//     re-read them without losing the conversation.
//   - (Future) recovering after RestartDaemon.
func (r *Registry) Restart(id string) error {
	r.mu.Lock()
	e, ok := r.entries[id]
	if !ok {
		r.mu.Unlock()
		return ErrNotFound
	}
	sess := e.sess
	ac := e.acp
	agentID := e.Agent
	wtPath := e.WorktreePath
	projectCwd := ""
	if p, ok := r.projects[e.ProjectID]; ok {
		projectCwd = p.Cwd
	}
	e.Phase = wire.PhaseRestarting
	r.broadcastLocked(wire.SessionEventUpdated, e.Info())
	r.mu.Unlock()

	// Tear down the current PTY. watchSessionExit also observes the
	// close, but it races with our Revive call below — Revive's
	// "already alive" guard short-circuits if e.sess hasn't been
	// cleared yet. Wait for the readLoop to drain, then unbind the
	// session ourselves under the lock so Revive sees a vacant slot.
	// Whichever of us and watchSessionExit takes r.mu first while
	// e.sess is still this session runs sessionGoneLocked, so the exit
	// is recorded exactly once whoever wins; the loser sees e.sess
	// moved on and no-ops. No broadcast here: the phase still reads
	// restarting, and Revive's broadcast follows.
	if sess != nil {
		_ = sess.Close()
		<-sess.Done()
		r.mu.Lock()
		if e2, ok := r.entries[id]; ok && e2.sess == sess {
			r.sessionGoneLocked(e2)
		}
		r.mu.Unlock()
	}
	r.stopACP(id, ac)

	r.mu.Lock()
	resumeID := ""
	if e, ok := r.entries[id]; ok {
		resumeID = e.AgentSessionID
	}
	r.mu.Unlock()

	// Resolve the cwd we expect the resume to spawn under, so
	// ResumeArgs (Claude) can stat the agent's session file at the
	// right project hash. Revive will redo this same promotion; we
	// only compute it here to drive the resume-argv decision.
	resumeCwd := projectCwd
	if wtPath != "" {
		if _, err := os.Stat(wtPath); err == nil {
			resumeCwd = wtPath
		}
	}

	var opts session.Options
	if def, ok := agent.Get(agent.ID(agentID)); ok {
		switch {
		case def.ResumeArgs != nil && resumeID != "":
			// Resume the specific conversation by the agent CLI's
			// session id. Disambiguates when multiple sessions share
			// a cwd. resumeID is the Hive entry id for Claude
			// (pre-pinned via --session-id) and the codex-generated
			// UUID captured post-spawn for Codex.
			opts.Cmd = def.ResumeArgs(resumeID, resumeCwd)
		case len(def.ResumeCmd) > 0:
			opts.Cmd = def.ResumeCmd
		default:
			opts.Cmd = def.Cmd
		}
		r.applyAgentSpawn(&opts, id, agentID)
	}
	// Pass the project cwd as the fallback. Revive promotes opts.Cwd to
	// wtPath when the worktree directory still exists; if the user removed
	// it out-of-band, Revive's self-heal clears the worktree fields but
	// leaves opts.Cwd alone — projectCwd is what session.Start should use.
	opts.Cwd = projectCwd

	// Back to ready only AFTER Revive, as ReviveWithPhase does. The old
	// process is gone and the new one not yet bound, so a ready
	// broadcast here would carry alive:false + ready — what every client
	// reads as death — and the GUI flashed "session ended" on every
	// restart and kind switch. Revive broadcasts alive (or the failure)
	// while the phase still reads restarting; this is the trailing
	// event that unsticks a client gating its attach on ready.
	// Compare-and-set: a kill that started meanwhile owns the phase.
	err := r.Revive(id, opts)
	r.setPhaseIf(id, wire.PhaseRestarting, wire.PhaseReady)
	return err
}

// watchSessionExit waits for sess to exit, then — if the entry is
// still attached to *this* session (not already replaced by a Revive
// or removed by Kill) — clears e.sess and broadcasts an Updated event
// so clients see Alive: false. The PTY's own resources are released
// by readLoop's defer.
func (r *Registry) watchSessionExit(id string, sess *session.Session) {
	<-sess.Done()
	if h := watchExitHookForTest.Load(); h != nil {
		after := (*h)(sess)
		defer after()
	}
	r.mu.Lock()
	e, ok := r.entries[id]
	if !ok || e.sess != sess {
		r.mu.Unlock()
		return
	}
	r.sessionGoneLocked(e)
	info := e.Info()
	r.mu.Unlock()
	r.broadcast(wire.SessionEventUpdated, info)
}

// recordExitLocked moves the entry's state machine to exited and records
// the step in the state history (once: an entry already exited records
// nothing). This path does not go through announceStateLocked, so the
// messaging half of the change is settled here: an armed session that
// was working pings, and the queue and its timer die with the process.
// r.mu must be held.
func (r *Registry) recordExitLocked(e *Entry) {
	prev := e.stateSnapshot()
	e.machine().Exit()
	logStateLocked(e, prev, e.stateSnapshot(), "exit")
	if now := e.stateSnapshot(); now.State != prev.State {
		e.recordStateLocked(now.State)
	}
	r.settleSendStateLocked(e, prev, e.stateSnapshot())
}

// watchExitHookForTest, when set, runs in watchSessionExit after the
// session is done and before it takes r.mu, so a test can make Restart's
// teardown win the race for the lock; the func it returns runs when the
// watcher returns.
var watchExitHookForTest atomic.Pointer[func(*session.Session) func()]

// sessionGoneLocked unbinds the entry's exited PTY session and settles
// everything that dies with the process, recording the exit in the state
// history. r.mu must be held, and e.sess must still be the session that
// exited: watchSessionExit and Restart's teardown each check that, so
// one exit is recorded once.
func (r *Registry) sessionGoneLocked(e *Entry) {
	id := e.ID
	e.sess = nil
	// The process is gone: record it before the caller renders Info(),
	// so the same broadcast carries both Alive:false and the exited
	// state. Done inline rather than through a session hook because
	// this is the one place that already owns the exit path.
	r.recordExitLocked(e)
	// Stop any post-spawn AgentSessionID capture that's still
	// polling — the session is gone, no point waiting for codex's
	// rollout file. The capture goroutine will return ctx.Canceled
	// and exit without persisting.
	if e.captureCancel != nil {
		e.captureCancel()
		e.captureCancel = nil
	}
	// An opening prompt the user never placed dies with the session,
	// which is also what makes the offer safe against a session that
	// exits while the bar is up: the affordance is withdrawn with the
	// same broadcast that reports the exit. Loud, because the user
	// asked for a session seeded with that text and did not get one —
	// and the idea stays `open`, so the note itself is not lost.
	//
	// Except across a restart: the offer stands for the respawned
	// process. Keyed on the phase Restart sets before it closes the
	// PTY, so it holds whichever of Restart's teardown and the exit
	// watcher gets here first.
	if e.pendingPrompt != "" && e.Phase != wire.PhaseRestarting {
		log.Printf("registry: session %s exited before its opening prompt was placed; dropping it", id)
		e.pendingPrompt = ""
	}
	// A plan nobody can act on any more. Cleared before Info() so the
	// same broadcast withdraws the review in every GUI.
	if e.planReview != nil {
		e.planReview.finish(wire.PlanReviewDecision{Status: wire.PlanReviewCancelled})
		e.planReview = nil
	}
}

// Kill terminates the session and removes its entry from the registry.
// The on-disk metadata directory is also removed.
//
// A backing git worktree is removed ONLY when it is pristine — no
// uncommitted changes and no unpushed commits (worktree.Status.
// Pristine). A worktree holding work survives the session and stays
// visible in the worktree browser, where RemoveWorktree can delete it
// deliberately. force therefore skips the confirm, not the work check:
// it lets the session close, it never destroys the worktree.
//
// When force is false and the worktree has uncommitted changes,
// returns ErrWorktreeDirty without modifying any state. Callers can
// retry with force=true after confirming with the user.
func (r *Registry) Kill(id string, force bool) error {
	return r.kill(id, force, false, false, ArchiveGuard{})
}

// KillAndRemoveWorktree closes the session AND deletes its worktree,
// whether or not the worktree is pristine. This is the one path where
// closing a session is allowed to destroy work, and it exists because
// the user asked for exactly that in the close dialog — the ordinary
// Kill deliberately keeps anything holding work.
func (r *Registry) KillAndRemoveWorktree(id string, force bool) error {
	return r.kill(id, force, true, false, ArchiveGuard{})
}

// testHookKillTeardown, when set by a test, runs during kill's
// teardown, after the entry is gone and before its directory is
// removed. Nil outside tests.
var testHookKillTeardown func(id string)

// SetKillTeardownHookForTest sets testHookKillTeardown for another
// package's tests (the daemon's error-mapping test). Pass nil to clear.
func SetKillTeardownHookForTest(fn func(id string)) { testHookKillTeardown = fn }

// kill closes a session. archive=true is the Archive path: the durable
// archive record replaces the tombstone, the worktree is never disposed,
// tombstone retention is not run, and a failed record write aborts
// before any teardown (the record is the only copy).
func (r *Registry) kill(id string, force, removeWorktree, archive bool, g ArchiveGuard) error {
	// A session parked on a worktree-setup question can be killed from
	// under the dialog. Its worktree (if the add half-succeeded) is not
	// on the entry yet, so the cleanup below cannot see it, and its
	// resume state would otherwise leak. Handle both before the entry
	// goes away — same rule the mid-create races follow in create.go.
	if plan, parked := r.dropParked(id); parked {
		log.Printf("registry: kill %s: session was parked on a worktree choice; discarding it", id)
		// A no-op unless this plan's own add created something at that
		// path — see discardWorktree's ownership rules. A session
		// parked before its add ever ran has nothing on disk to remove.
		r.discardWorktree(plan)
	}
	// Dropped again at the end of this function, after the entry is
	// gone: parkWorktreeChoice inserts into r.parked BEFORE it takes
	// r.mu, so a park that started before this kill can land in the
	// map after the drop above. Without the second sweep that entry's
	// resume state — and any worktree its add made — would leak until
	// the daemon restarts. See killDropParkedAgain below.
	defer r.killDropParkedAgain(id)

	r.mu.Lock()
	e, ok := r.entries[id]
	if !ok {
		r.mu.Unlock()
		return ErrNotFound
	}
	if err := archiveGuardLocked(e, archive, g); err != nil {
		r.mu.Unlock()
		return err
	}
	// Whatever happens below, the question is moot — and it must not
	// survive on a snapshot a client could still act on.
	e.pendingChoice = nil
	e.awaitingChoice = false

	// Capture worktree state and resolved repo root BEFORE we remove
	// the entry from the map. Kill happens outside the lock; we'd
	// lose the data otherwise.
	wtPath, wtBranch := e.WorktreePath, e.WorktreeBranch
	var projectCwd string
	// The project id travels with the cwd because disposeWorktree needs
	// it to prune the worktree's group name, and e is gone from the map
	// by the time that runs.
	projectID := e.ProjectID
	if p, ok := r.projects[e.ProjectID]; ok {
		projectCwd = p.Cwd
	}
	// Count siblings sharing this worktree. The worktree is only
	// cleaned up when the LAST session in it is killed — duplicating
	// (⌘K) creates extra entries that share the same worktree dir.
	worktreeShared := false
	if wtPath != "" {
		for sid, other := range r.entries {
			if sid != id && other.WorktreePath == wtPath {
				worktreeShared = true
				break
			}
		}
	}
	r.mu.Unlock()

	// Pre-flight safety check on the worktree. Returning here leaves
	// everything intact so the user can retry with force=true. Skip
	// the check when other sessions still live in the worktree —
	// killing this one won't remove the directory, so dirtiness is
	// irrelevant.
	//
	// `git status` on a large worktree is slow enough to look like a
	// hang, so the client is told we're checking; a refusal puts the
	// entry back to ready so a cancelled confirm leaves no stuck tile.
	if wtPath != "" && !worktreeShared && !force {
		r.setPhase(id, wire.PhaseChecking)
		r.gitMu.Lock()
		dirty, derr := worktree.HasUncommitted(wtPath)
		r.gitMu.Unlock()
		// Fail closed: a git status that errored (wedged repo, timeout,
		// corrupt worktree) has not shown the worktree is clean, so it
		// gets the same refusal as a dirty one. force overrides.
		if derr != nil {
			log.Printf("registry: kill %s: cannot check worktree %s for uncommitted changes (%v); treating it as dirty", id, wtPath, derr)
		}
		if dirty || derr != nil {
			r.setPhase(id, wire.PhaseReady)
			if derr != nil {
				return fmt.Errorf("%w: cannot check worktree: %v", ErrWorktreeDirty, derr)
			}
			return ErrWorktreeDirty
		}
	}
	// Past the pre-flight, so this close is really happening. Capture
	// the uncommitted state of a worktree we have been told to delete
	// BEFORE anything is torn down — this is the one close path that
	// destroys work, and the patch is the only way back from it.
	//
	// Outside r.mu: it shells out to git several times. Best-effort by
	// construction; a failed backup never vetoes the close.
	tomb := Tombstone{
		WorktreeRemoveRequested: removeWorktree,
		WorktreeShared:          worktreeShared,
	}
	if removeWorktree && wtPath != "" && !worktreeShared {
		tomb.PatchPath, tomb.PatchSkipped = r.dumpRecoveryPatch(id, wtPath)
	}

	// Announce the teardown while the entry still exists: after the
	// delete below there is nothing left for List() to return, so a
	// client connecting mid-kill would otherwise see nothing at all.
	r.setPhase(id, wire.PhaseClosing)
	if archiveCommitHook != nil {
		archiveCommitHook(id)
	}

	r.mu.Lock()
	// Re-resolve the entry — the world may have changed while we were
	// running the dirty check.
	e, ok = r.entries[id]
	if !ok {
		r.mu.Unlock()
		return ErrNotFound
	}
	// Asked again: the lock was released since the first check, and a
	// takeover that started in that gap must still win.
	if err := archiveGuardLocked(e, archive, g); err != nil {
		r.mu.Unlock()
		// Only our own Closing: a SetKind that won the gap has moved the phase on (Restarting).
		r.setPhaseIf(id, wire.PhaseClosing, wire.PhaseReady)
		return err
	}
	// Record the close before anything is destroyed — in memory or on
	// disk — so a crash anywhere below still leaves an undoable trace.
	// Under r.mu, alongside the index persist a few lines down: it is
	// one small atomic write, and the entry it describes must not
	// change between reading it and writing it.
	if archive {
		if err := r.writeArchiveLocked(e); err != nil {
			r.mu.Unlock()
			r.setPhase(id, wire.PhaseReady)
			return fmt.Errorf("archive %s: %w", id, err)
		}
	} else {
		r.writeTombstoneLocked(e, tomb)
	}
	if e.planReview != nil {
		e.planReview.finish(wire.PlanReviewDecision{Status: wire.PlanReviewCancelled})
		e.planReview = nil
	}
	e.dropSendStateLocked()
	delete(r.entries, id)
	r.closing[id] = true
	for i, sid := range r.order {
		if sid == id {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
	// Re-check sibling count after removing this entry, in case the
	// world changed during the dirty check. Cleanup only runs when
	// nobody else lives in the worktree.
	if wtPath != "" {
		worktreeShared = false
		for _, other := range r.entries {
			if other.WorktreePath == wtPath {
				worktreeShared = true
				break
			}
		}
	}
	// Removing an entry shifts every later one down a slot, so Order
	// has to follow — it IS the index into r.order, and both GUI
	// reorder paths hand that index straight back to moveInOrder. The
	// survivors are broadcast at the tail of this function so clients
	// don't keep the stale values and misplace the next move.
	r.reindexLocked()
	r.persistIndexLoggedLocked("kill")
	// Snapshot the PTY under the lock. Reading e.sess after the unlock
	// races the create tail, which binds it under r.mu.
	sess := e.sess
	ac := e.acp
	// Rendered under the lock too: an ACP adapter closing below still
	// resolves its pending permission, which writes e's state under r.mu.
	removed := e.Info()
	r.mu.Unlock()

	// Past the point of no return: the entry is out of r.entries. Stop
	// every pin change and carry the pins beside the record, before the
	// session directory they live in is removed below.
	pinsTo := ClosedDir(r.stateDir)
	if archive {
		pinsTo = ArchivedDir(r.stateDir)
	}
	r.closePins(e, pinsTo)

	// The entry is already gone from r.entries, so watchACPExit no-ops.
	if ac != nil {
		ac.agent.Close()
	}
	// Order: PTY first (releases any FD/cwd handles into the
	// worktree, and lets Windows rename it aside), worktree second,
	// metadata last (so a crash mid-cleanup leaves a recoverable
	// orphan that the next daemon-startup scan reclaims).
	if sess != nil {
		_ = sess.Close()
	}
	if wtPath != "" && !worktreeShared && !archive {
		r.disposeWorktree(id, projectID, projectCwd, wtPath, wtBranch, removeWorktree)
	}
	if testHookKillTeardown != nil {
		testHookKillTeardown(id)
	}
	r.removeSessionDir(id)
	// Only now may the session be reopened: its directory is gone, so a
	// restore writes a fresh one nothing will delete.
	r.mu.Lock()
	delete(r.closing, id)
	r.mu.Unlock()
	r.broadcast(wire.SessionEventRemoved, removed)
	// Re-read the survivors HERE rather than snapshotting them back
	// under the lock above: the worktree teardown between the two can
	// take seconds, and anything that ran meanwhile — a create
	// splicing mid-list, a rename, a phase change — would be clobbered
	// by a stale SessionInfo. Duplicate .order on the client is the
	// exact failure this function exists to prevent.
	for _, info := range r.List() {
		r.broadcast(wire.SessionEventUpdated, info)
	}
	// Last, and outside every lock: enforce the tombstone retention
	// bounds. Doing it after the broadcast keeps the close's visible
	// latency independent of how many old records need sweeping.
	if !archive {
		r.pruneTombstones()
	}
	return nil
}

// rootOfProject is worktree.Root for a project's cwd, where an empty cwd
// is a failure: the project is gone (KillProject removes it before it
// kills the sessions), and git -C "" would resolve whatever repo the
// daemon itself happens to run in.
func rootOfProject(cwd string) (string, error) {
	if cwd == "" {
		return "", errors.New("project no longer exists")
	}
	return worktree.Root(cwd)
}

// disposeWorktree decides what happens to a killed session's worktree
// and carries it out. Extracted from kill, which was 164 lines: this
// is the half that can delete a directory on someone's disk, so it is
// worth reading — and testing — on its own.
//
// The caller has already established that this session was the last
// one living in wtPath. Every branch below is a refusal except two:
// an explicit remove-the-worktree request, and a worktree that holds
// nothing (no uncommitted changes, no unpushed commits). Closing a
// session must never be the thing that destroys work.
func (r *Registry) disposeWorktree(id, projectID, projectCwd, wtPath, wtBranch string, removeWorktree bool) {
	r.gitMu.Lock()
	defer r.gitMu.Unlock()
	root, err := rootOfProject(projectCwd)
	switch {
	case err != nil:
		// Without the repo root hive can neither prove it manages
		// wtPath nor inspect it, and the failure may be transient (git
		// timeout, permissions). Keep the directory — and its label —
		// even for an explicit removeWorktree: the worktree browser's
		// removal can retry once the project resolves again.
		log.Printf("registry: kill %s: cannot resolve the git root of project cwd %q (%v); leaving worktree %s on disk", id, projectCwd, err, wtPath)
	case !worktree.IsManaged(root, wtPath):
		// Second guard, independent of whatever set WorktreePath:
		// only ever delete a worktree hive owns. An entry pointing
		// at the user's own checkout — their main clone, or a
		// worktree they created themselves — is left strictly
		// alone. Teardown is the last place a bug upstream can
		// still cost someone their working directory, so it does
		// not trust the field it was handed.
		log.Printf("registry: kill %s: worktree %s is not a hive-managed worktree of %s; leaving it on disk", id, wtPath, root)
	default:
		// Prune only a pristine worktree. Anything holding
		// uncommitted changes or unpushed commits outlives the
		// session and shows up in the worktree browser, where
		// removing it is an explicit, confirmed act. Closing a
		// session must never be the thing that destroys work.
		st, ierr := worktree.Inspect(root, wtPath)
		switch {
		case removeWorktree:
			// Asked for explicitly: delete regardless of what it
			// holds. The confirmation that produced this named the
			// work at stake.
			if err := worktree.Cleanup(root, wtPath); err != nil {
				log.Printf("registry: worktree cleanup failed for %s: %v (branch=%s)", id, err, wtBranch)
			} else {
				r.pruneWorktreeLabel(projectID, wtPath)
			}
		case ierr != nil:
			log.Printf("registry: kill %s: cannot inspect worktree %s (%v); keeping it", id, wtPath, ierr)
		case !st.Pristine():
			log.Printf("registry: kill %s: keeping worktree %s (branch=%s, uncommitted=%v unpushed=%d unknown=%v)",
				id, wtPath, wtBranch, st.Uncommitted, st.Unpushed, st.Unknown)
		default:
			if err := worktree.Cleanup(root, wtPath); err != nil {
				log.Printf("registry: worktree cleanup failed for %s: %v (branch=%s)", id, err, wtBranch)
			} else {
				r.pruneWorktreeLabel(projectID, wtPath)
			}
		}
	}
}

// Update mutates name / color / order. Pointer fields opt in. When
// Order is set, ALL sessions whose Order shifted are broadcast as
// updated events so the GUI's state stays in sync (otherwise the
// other sessions keep stale .order values, and the relative sort
// can flip on the next render).
func (r *Registry) Update(req wire.UpdateSessionReq) (*Entry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[req.SessionID]
	if !ok {
		return nil, ErrNotFound
	}
	if req.Name != nil {
		e.Name = *req.Name
	}
	if req.Color != nil {
		e.Color = *req.Color
	}
	if req.NotifyWhenIdle != nil {
		// Arming a session with no process would never fire; ignore it
		// rather than leave a bell that looks set.
		e.notifyWhenIdle = *req.NotifyWhenIdle && e.Alive()
	}
	if req.Orchestrator != nil {
		e.Orchestrator = *req.Orchestrator
	}
	orderChanged := req.Order != nil
	if orderChanged {
		r.moveLocked(e.ID, *req.Order)
	}
	// The bell lives in memory only: arming it costs no disk write, and
	// a failing disk must not swallow the broadcast clients wait on.
	bellOnly := req.NotifyWhenIdle != nil && req.Name == nil && req.Color == nil &&
		req.Order == nil && req.ProjectID == nil && req.Orchestrator == nil
	if !bellOnly {
		if err := r.persistEntryLocked(e); err != nil {
			return e, err
		}
		if err := r.persistIndexLocked(); err != nil {
			return e, err
		}
	}
	if orderChanged {
		// Notify clients of every session, since reindexLocked
		// touched all of them. Cheap: a few entries times one
		// channel send each.
		for _, sid := range r.order {
			if other := r.entries[sid]; other != nil && other.ID != e.ID {
				r.broadcastLocked(wire.SessionEventUpdated, other.Info())
			}
		}
	}
	defer r.broadcastLocked(wire.SessionEventUpdated, e.Info())
	return e, nil
}

// Close terminates every live session and clears listeners. The on-disk
// metadata is preserved.
func (r *Registry) Close() error {
	// Nil for a Registry built literally rather than through Open; a
	// close(nil) would panic where the old Close simply worked.
	if r.tickStop != nil {
		r.tickOnce.Do(func() { close(r.tickStop) })
	}
	// Before r.mu: an in-flight classification re-takes the lock to
	// apply its result, and it must never broadcast into listeners
	// Close is about to close.
	r.stopClassifier()
	r.stopDrainTimers()
	r.mu.Lock()
	for ch := range r.listeners {
		close(ch)
	}
	for ch := range r.projectListeners {
		close(ch)
	}
	for ch := range r.ideaListeners {
		close(ch)
	}
	for ch := range r.activityListeners {
		close(ch)
	}
	for ch := range r.acpListeners {
		close(ch)
	}
	for ch := range r.pinsListeners {
		close(ch)
	}
	r.pinsListeners = nil
	r.acpListeners = nil
	r.listeners = nil
	r.projectListeners = nil
	r.ideaListeners = nil
	r.activityListeners = nil
	entries := r.entries
	r.entries = nil
	r.order = nil
	r.projects = nil
	r.projectOrder = nil
	r.ideas = nil
	r.mu.Unlock()
	for _, e := range entries {
		if e.sess != nil {
			_ = e.sess.Close()
		}
		if e.acp != nil {
			e.acp.agent.Close()
		}
	}
	return nil
}

// --- internal helpers below ---

// moveInOrder relocates id within order to newOrder, clamping to
// [0, len(order)] after removal. No-op if id isn't present. Shared by
// Registry's session-order and project-order slices, which use
// identical reorder semantics.
func moveInOrder(order []string, id string, newOrder int) []string {
	cur := slices.Index(order, id)
	if cur < 0 {
		return order
	}
	order = slices.Delete(order, cur, cur+1)
	newOrder = min(max(newOrder, 0), len(order))
	return slices.Insert(order, newOrder, id)
}

func (r *Registry) moveLocked(id string, newOrder int) {
	if slices.Index(r.order, id) < 0 {
		return
	}
	r.order = moveInOrder(r.order, id, newOrder)
	r.reindexLocked()
}

// reindexLocked re-derives every entry's Order from its position in
// r.order. Call it after ANY mutation of r.order — insert, delete, or
// move. Order is not independent state: both GUI reorder paths (drag
// and keyboard, frontend lib/worktree-groups.ts) convert a display
// position into a global index and hand it back as
// UpdateSessionReq.Order, which moveInOrder splices at positionally. The moment Order stops equalling the index, every
// move lands in the wrong slot (or clamps to the end), and an append
// can even hand out an Order another entry already holds, which makes
// the frontend's sort-by-order ambiguous.
//
// In-memory only. index.json's id slice is the persisted authority and
// is what load() re-derives Order from, so a stale Order in a
// session.json nobody rewrote is harmless.
func (r *Registry) reindexLocked() {
	for i, id := range r.order {
		if e := r.entries[id]; e != nil {
			e.Order = i
		}
	}
}

func (r *Registry) persistEntryLocked(e *Entry) error {
	path := filepath.Join(SessionsDir(r.stateDir), e.ID, "session.json")
	return writeJSONDurable(path, metaFromEntry(e))
}

// metaFromEntry and entryFromMeta are the two halves of the session.json
// round trip. load() builds every Entry through entryFromMeta, so a
// field cannot be restored on one load path and dropped on the other.
// TestEntryMetaRoundTripCoversEveryField fails when MetaFile gains a
// field that does not survive the trip.
func metaFromEntry(e *Entry) MetaFile {
	return MetaFile{
		ID: e.ID, Name: e.Name, Color: e.Color,
		Order: e.Order, Created: e.Created, Agent: e.Agent,
		ProjectID:      e.ProjectID,
		WorktreePath:   e.WorktreePath,
		WorktreeBranch: e.WorktreeBranch,
		AgentSessionID: e.AgentSessionID,
		// See Entry.awaitingChoice: the one create-time bit that has to
		// survive a restart, so boot can tell a parked entry from an
		// ordinary session instead of reviving it into a plain one.
		AwaitingWorktreeChoice: e.awaitingChoice,
		Kind:                   e.Kind,
		SpawnedBy:              e.SpawnedBy,
		ACPMode:                e.ACPMode,
		ResultSchema:           e.ResultSchema,
		Orchestrator:           e.Orchestrator,
		UntrustedConfigOK:      new(e.UntrustedConfigOK),
	}
}

// entryFromMeta rebuilds an Entry from its session.json. Order is left
// zero: callers set it from the index position, never from meta.Order
// (the per-session copy is advisory and goes stale whenever a sibling
// is killed or moved).
func entryFromMeta(meta MetaFile) *Entry {
	return &Entry{
		ID: meta.ID, Name: meta.Name, Color: meta.Color,
		Created: meta.Created, Agent: meta.Agent,
		ProjectID:         meta.ProjectID,
		WorktreePath:      meta.WorktreePath,
		WorktreeBranch:    meta.WorktreeBranch,
		AgentSessionID:    meta.AgentSessionID,
		awaitingChoice:    meta.AwaitingWorktreeChoice,
		Kind:              meta.Kind,
		SpawnedBy:         meta.SpawnedBy,
		ACPMode:           meta.ACPMode,
		UntrustedConfigOK: meta.UntrustedConfigOK != nil && *meta.UntrustedConfigOK,
		preTrust:          meta.UntrustedConfigOK == nil,
		ResultSchema:      meta.ResultSchema,
		Orchestrator:      meta.Orchestrator,
	}
}

func (r *Registry) persistProjectLocked(p *Project) error {
	path := filepath.Join(ProjectsDir(r.stateDir), p.ID, "project.json")
	return writeJSONDurable(path, ProjectMetaFile{
		ID: p.ID, Name: p.Name, Color: p.Color, Cwd: p.Cwd,
		Order: p.Order, Created: p.Created,
		WorktreeLabels: p.WorktreeLabels, RunWorktreeHooks: p.RunWorktreeHooks,
		FolderTrust: p.FolderTrust, TrustedCommits: p.TrustedCommits,
		RevokedWorktrees: p.RevokedWorktrees, RevokedHeads: p.RevokedHeads,
	})
}

func (r *Registry) persistProjectIndexLocked() error {
	idx := ProjectIndexFile{Order: append([]string(nil), r.projectOrder...)}
	return writeJSONDurable(filepath.Join(ProjectsDir(r.stateDir), "index.json"), idx)
}

func (r *Registry) persistIndexLocked() error {
	idx := IndexFile{Order: append([]string(nil), r.order...)}
	return writeJSONDurable(filepath.Join(SessionsDir(r.stateDir), "index.json"), idx)
}

// persistEntryLoggedLocked persists e, logging (rather than returning)
// any failure. For mutation paths that must proceed regardless: the
// in-memory registry stays authoritative, but a failed write means the
// on-disk copy is stale until the next successful persist, so the
// failure must at least leave a trace in the log.
func (r *Registry) persistEntryLoggedLocked(e *Entry, op string) {
	if err := r.persistEntryLocked(e); err != nil {
		log.Printf("registry: %s: persist session %s failed (on-disk metadata now stale): %v", op, e.ID, err)
	}
}

func (r *Registry) persistIndexLoggedLocked(op string) {
	if err := r.persistIndexLocked(); err != nil {
		log.Printf("registry: %s: persist session index failed (on-disk order now stale): %v", op, err)
	}
}

func (r *Registry) persistProjectLoggedLocked(p *Project, op string) {
	if err := r.persistProjectLocked(p); err != nil {
		log.Printf("registry: %s: persist project %s failed (on-disk metadata now stale): %v", op, p.ID, err)
	}
}

func (r *Registry) persistProjectIndexLoggedLocked(op string) {
	if err := r.persistProjectIndexLocked(); err != nil {
		log.Printf("registry: %s: persist project index failed (on-disk order now stale): %v", op, err)
	}
}

// NoteBellForTest rings the bell on a session from another package's
// test. The daemon's control-frame tests need a session that is
// genuinely asking for the user, and since needs_attention is derived
// from the state there is no field for them to set.
func (r *Registry) NoteBellForTest(id string) { r.noteBell(id) }
