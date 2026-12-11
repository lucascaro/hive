// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package registry

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lucascaro/hive/internal/wire"
)

// fillAll sets every exported field of v (a struct pointer) to a
// non-zero value, recursing into nothing: MetaFile fields are scalars,
// time.Time and *T/[]T of scalars.
func fillAll(t *testing.T, v any) {
	t.Helper()
	rv := reflect.ValueOf(v).Elem()
	for i := 0; i < rv.NumField(); i++ {
		f := rv.Field(i)
		switch f.Kind() {
		case reflect.String:
			f.SetString("x-" + rv.Type().Field(i).Name)
		case reflect.Int, reflect.Int64:
			f.SetInt(7)
		case reflect.Bool:
			f.SetBool(true)
		case reflect.Struct:
			if f.Type() == reflect.TypeOf(time.Time{}) {
				f.Set(reflect.ValueOf(time.Unix(1700000000, 0).UTC()))
				continue
			}
			t.Fatalf("fillAll: unsupported struct field %s", rv.Type().Field(i).Name)
		case reflect.Slice:
			f.Set(reflect.MakeSlice(f.Type(), 1, 1))
			if f.Type().Elem().Kind() == reflect.String {
				f.Index(0).SetString("s")
			}
		case reflect.Ptr:
			if f.Type().Elem().Kind() != reflect.Bool {
				t.Fatalf("fillAll: unsupported pointer field %s; extend fillAll", rv.Type().Field(i).Name)
			}
			p := reflect.New(f.Type().Elem())
			p.Elem().SetBool(true)
			f.Set(p)
		case reflect.Map, reflect.Interface:
			t.Fatalf("fillAll: unsupported kind %s for %s; extend fillAll", f.Kind(), rv.Type().Field(i).Name)
		default:
			t.Fatalf("fillAll: unsupported kind %s for %s; extend fillAll", f.Kind(), rv.Type().Field(i).Name)
		}
	}
}

// A MetaFile field that entryFromMeta (or metaFromEntry) does not carry
// is silently dropped on every restart. Fill every field, round-trip,
// and compare: a new field fails here until both halves handle it.
func TestEntryMetaRoundTripCoversEveryField(t *testing.T) {
	var meta MetaFile
	fillAll(t, &meta)
	e := entryFromMeta(meta)
	e.Order = meta.Order // load sets Order from the index; meta.Order is advisory
	got := metaFromEntry(e)
	if !reflect.DeepEqual(got, meta) {
		t.Fatalf("MetaFile does not survive entryFromMeta/metaFromEntry:\n got %+v\nwant %+v", got, meta)
	}
}

func writeSessionOnDisk(t *testing.T, stateDir string, meta MetaFile) {
	t.Helper()
	if err := writeJSON(filepath.Join(SessionsDir(stateDir), meta.ID, "session.json"), meta); err != nil {
		t.Fatal(err)
	}
}

func TestLoadKeepsParkedWhenIndexMissingOrCorrupt(t *testing.T) {
	for name, mutate := range map[string]func(t *testing.T, idx string){
		"missing": func(t *testing.T, idx string) {
			if err := os.Remove(idx); err != nil {
				t.Fatal(err)
			}
		},
		"corrupt": func(t *testing.T, idx string) {
			if err := os.WriteFile(idx, []byte("{not json"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			stateDir := t.TempDir()
			writeSessionOnDisk(t, stateDir, MetaFile{ID: "parked1", Name: "p", AwaitingWorktreeChoice: true, Created: time.Now().UTC()})
			idx := filepath.Join(SessionsDir(stateDir), "index.json")
			if err := writeJSON(idx, IndexFile{Order: []string{"parked1"}}); err != nil {
				t.Fatal(err)
			}
			mutate(t, idx)

			r := &Registry{stateDir: stateDir, entries: map[string]*Entry{}, projects: map[string]*Project{}, ideas: map[string]*IdeaFile{}}
			captureLog(t)
			if err := r.load(); err != nil {
				t.Fatal(err)
			}
			e := r.entries["parked1"]
			if e == nil {
				t.Fatal("session not adopted by the directory scan")
			}
			if !e.awaitingChoice {
				t.Fatal("parked session revived as an ordinary one: awaitingChoice lost")
			}
		})
	}
}

func TestLoadQuarantinesCorruptProjectAndLogs(t *testing.T) {
	stateDir := t.TempDir()
	pdir := ProjectsDir(stateDir)
	good := filepath.Join(pdir, "good", "project.json")
	bad := filepath.Join(pdir, "bad", "project.json")
	if err := writeJSON(good, ProjectMetaFile{ID: "good", Name: "good"}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(bad), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeSessionOnDisk(t, stateDir, MetaFile{ID: "s1", ProjectID: "bad", Created: time.Now().UTC()})

	buf := captureLog(t)
	r := &Registry{stateDir: stateDir, entries: map[string]*Entry{}, projects: map[string]*Project{}, ideas: map[string]*IdeaFile{}}
	if err := r.load(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatalf("corrupt project.json still in place: %v", err)
	}
	matches, _ := filepath.Glob(bad + ".corrupt-*")
	if len(matches) != 1 {
		t.Fatalf("want one quarantined file, got %v", matches)
	}
	if b, _ := os.ReadFile(matches[0]); string(b) != "garbage" {
		t.Fatalf("quarantined file lost its content: %q", b)
	}
	if !strings.Contains(buf.String(), bad) {
		t.Fatalf("log does not name the file: %q", buf.String())
	}
	if r.QuarantinedCount() != 1 {
		t.Fatalf("QuarantinedCount = %d, want 1", r.QuarantinedCount())
	}
	if _, ok := r.projects["good"]; !ok {
		t.Fatal("healthy project lost")
	}
	// The sidebar lists sessions only under known projects, so a session
	// of the quarantined project is moved to the default one, loudly.
	r.MigrateOrphanSessions()
	if got := r.entries["s1"].ProjectID; got != "good" {
		t.Fatalf("session left on missing project: %q", got)
	}
	if l := buf.String(); !strings.Contains(l, "session s1 names missing project bad") {
		t.Fatalf("reassignment not logged with session and project ids: %q", l)
	}
}

func TestLoadSweepsStaleTemps(t *testing.T) {
	stateDir := t.TempDir()
	stale := []string{
		filepath.Join(SessionsDir(stateDir), "s1", "session.json.tmp-123"),
		filepath.Join(SessionsDir(stateDir), "index.json.tmp-456"),
		filepath.Join(ProjectsDir(stateDir), "p1", "project.json.tmp-789"),
		filepath.Join(ProjectsDir(stateDir), "index.json.tmp-1"),
	}
	keep := filepath.Join(SessionsDir(stateDir), "s1", "session.json")
	for _, p := range append(stale, keep) {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := &Registry{stateDir: stateDir, entries: map[string]*Entry{}, projects: map[string]*Project{}, ideas: map[string]*IdeaFile{}}
	captureLog(t)
	if err := r.load(); err != nil {
		t.Fatal(err)
	}
	for _, p := range stale {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("stale temp survived: %s (%v)", p, err)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("real state file removed: %v", err)
	}
}

func TestLoadQuarantinesCorruptSessionAndIndex(t *testing.T) {
	stateDir := t.TempDir()
	bad := filepath.Join(SessionsDir(stateDir), "s1", "session.json")
	if err := os.MkdirAll(filepath.Dir(bad), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	idx := filepath.Join(SessionsDir(stateDir), "index.json")
	if err := os.WriteFile(idx, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	captureLog(t)
	r := &Registry{stateDir: stateDir, entries: map[string]*Entry{}, projects: map[string]*Project{}, ideas: map[string]*IdeaFile{}}
	if err := r.load(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{bad, idx} {
		if m, _ := filepath.Glob(p + ".corrupt-*"); len(m) != 1 {
			t.Errorf("%s: want one quarantined copy, got %v", p, m)
		}
	}
	if r.QuarantinedCount() != 2 {
		t.Fatalf("QuarantinedCount = %d, want 2", r.QuarantinedCount())
	}
}

// Every session/project/index write is fsynced: file before rename,
// directory after.
func TestRegistryStateWritesAreDurable(t *testing.T) {
	var files, dirs int
	origF, origD := syncFile, syncDir
	syncFile = func(f *os.File) error { files++; return origF(f) }
	syncDir = func(d string) error { dirs++; return origD(d) }
	t.Cleanup(func() { syncFile, syncDir = origF, origD })

	r := &Registry{stateDir: t.TempDir()}
	cases := map[string]func() error{
		"session":       func() error { return r.persistEntryLocked(&Entry{ID: "a"}) },
		"project":       func() error { return r.persistProjectLocked(&Project{ID: "p"}) },
		"session index": r.persistIndexLocked,
		"project index": r.persistProjectIndexLocked,
	}
	for name, fn := range cases {
		files, dirs = 0, 0
		if err := fn(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if files != 1 || dirs != 1 {
			t.Errorf("%s: syncFile=%d syncDir=%d, want 1 and 1", name, files, dirs)
		}
	}
	// Tombstones and other cheap records keep the no-fsync path.
	files, dirs = 0, 0
	if err := writeJSON(filepath.Join(r.stateDir, "x.json"), 1); err != nil {
		t.Fatal(err)
	}
	if files != 0 || dirs != 0 {
		t.Errorf("writeJSON must not fsync, got syncFile=%d syncDir=%d", files, dirs)
	}
}

func TestWriteAtomicLeavesNoTempAndUsesUniqueNames(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.json")
	for i := 0; i < 3; i++ {
		if err := writeAtomic(p, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Fatalf("temp files left behind: %v", ents)
	}
}

// A create that fails after session.json was written must not be
// re-adopted by the next load.
func TestFailedCreateIsNotReadoptedAtLoad(t *testing.T) {
	stateDir := t.TempDir()
	r, err := Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	// A non-empty directory where index.json belongs makes the index
	// write (the step after session.json) fail.
	idx := filepath.Join(SessionsDir(stateDir), "index.json")
	if err := os.RemoveAll(idx); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(idx, "blocker"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Create(t.Context(), wire.CreateSpec{Name: "doomed", Shell: "/bin/sh"}); err == nil {
		t.Fatal("create unexpectedly succeeded")
	}
	ents, _ := os.ReadDir(SessionsDir(stateDir))
	for _, d := range ents {
		if d.IsDir() && d.Name() != "index.json" {
			if _, err := os.Stat(filepath.Join(SessionsDir(stateDir), d.Name(), "session.json")); err == nil {
				t.Fatalf("failed create left %s/session.json behind", d.Name())
			}
		}
	}
	r2 := &Registry{stateDir: stateDir, entries: map[string]*Entry{}, projects: map[string]*Project{}, ideas: map[string]*IdeaFile{}}
	_ = os.RemoveAll(idx)
	captureLog(t)
	if err := r2.load(); err != nil {
		t.Fatal(err)
	}
	if len(r2.entries) != 0 {
		t.Fatalf("failed create re-adopted at load: %d entries", len(r2.entries))
	}
}
