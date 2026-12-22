// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package session

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultShellPrefersPowerShell(t *testing.T) {
	const comSpec = `C:\Windows\System32\cmd.exe`
	for _, c := range []struct {
		name, shellEnv string
		installed      []string
		want           string // a name in installed, or a full value
	}{
		{"PowerShell 7 first", "", []string{"pwsh.exe", "powershell.exe"}, "pwsh.exe"},
		{"then Windows PowerShell", "", []string{"powershell.exe"}, "powershell.exe"},
		{"then ComSpec", "", nil, comSpec},
		{"SHELL still wins", `C:\bin\bash.exe`, []string{"pwsh.exe"}, `C:\bin\bash.exe`},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			want := c.want
			for _, exe := range c.installed {
				p := filepath.Join(dir, exe)
				if err := os.WriteFile(p, nil, 0o755); err != nil {
					t.Fatal(err)
				}
				if exe == c.want {
					want = p
				}
			}
			t.Setenv("PATH", dir)
			t.Setenv("SHELL", c.shellEnv)
			t.Setenv("ComSpec", comSpec)
			if got := defaultShell(); got != want {
				t.Errorf("defaultShell() = %q, want %q", got, want)
			}
		})
	}
}
