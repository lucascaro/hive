// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// ---------- settings (agents, appearance, shortcuts, menu bar, plugins, updates) ----------
//
// The body is tabbed panels. All of them stay mounted and the
// inactive ones are hidden: that is what keeps the agent draft, the
// theme state, the update:progress subscription and the source-repo
// debounce alive across a switch, and `display: none` takes their
// controls out of the tab order for free. The error slot deliberately
// sits OUTSIDE the panels — see #settings-error below.
//
// React port of src/app/modals/settings.ts. The ids the keyboard
// pipeline and the e2e specs key off are set explicitly here and are
// part of this component's contract.
//
// The agent list is edited as a local draft and written in one
// SaveCustomAgents call. Go owns validation and ID assignment — new rows
// are saved with an empty id and come back slugged. IDs are deliberately
// not editable: registry entries persist only the agent id, so changing
// one would break revive for every session already created with it.
//
// Appearance is NOT part of that draft. It is a local preference with no
// round-trip and nothing to validate, so it applies and persists on
// change — you cannot choose a theme you are not allowed to look at.
// Cancel therefore does not revert it, and the section says so.
//
// Per-open state resets by construction: the body is mounted only while
// the modal is open, so the staleness tokens the imperative version
// needed (openToken) are now the unmount guard on each request.

import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from 'react';
import {
  EventsOn,
  GetAgentSettings,
  GetUpdateSettings,
  ListAgents,
  ListCustomAgents,
  HandyInstalled,
  MenuBarLoginItemStatus,
  SetHandyAutoStart,
  PickDirectory,
  SetMenuBarLoginItem,
  SaveAgentSettings,
  TestLayaConnection,
  SaveCustomAgents,
  SaveUpdateSettings,
  SourceRepoStatusFor,
  StartUpdate,
  UpdateStatus,
  GetEditorSettings,
  SaveEditorSettings,
  GetKeymap,
  SaveKeymap,
} from '../../bridge.js';
import type { Keymap } from '../../lib/bindings.js';
import {
  canonicalKeymap,
  keymapFromJSON,
  sameKeymap,
} from '../../lib/keymap-edit.js';
import { type EditorDraft, EditorSettings } from './EditorSettings.js';
import { isMac, isWindows } from '../../lib/platform.js';
import {
  CHANNEL_LATEST,
  CHANNEL_RELEASE,
  updateButtonState,
} from '../../lib/update-state.js';
import {
  applyOverrides,
  applyTheme,
  PRESETS,
  readOverrides,
  readTheme,
  readPair,
  THEME_DARK_KEY,
  THEME_LIGHT_KEY,
  type SystemPair,
  type StampableTheme,
  sanitizeOverrides,
  THEME_KEY,
  writeOverrides,
  type ThemeName,
} from '../../theme/theme.js';
import {
  DENSITIES,
  DENSITY_KEY,
  applyDensity,
  readDensity,
  type Density,
} from '../../theme/density.js';
import {
  SNOW_KEY,
  SNOW_PREFS,
  readSnow,
  type SnowPref,
} from '../../theme/snow-pref.js';
import { setSnow } from '../../app/snow.js';
import { applyUpdateAndRestart } from '../../app/banners.js';
import { applyXtermTheme } from '../../app/session-term.js';
import {
  closeSettings,
  dismissSettings,
  splitCommand,
} from '../../app/modals/settings.js';
import {
  type AgentPrefs,
  loadAgentPrefs,
  saveAgentPrefs,
} from '../../lib/agent-order.js';
import { LauncherAgents } from './LauncherAgents.js';
import { PluginsPanel } from './PluginsPanel.js';
import { type ShortcutsBlock, ShortcutsPanel } from './ShortcutsPanel.js';
import {
  setGridSelectMode,
  setKeymap,
  useAppStore,
} from '../../store/store.js';
import { useShortcutLabel } from '../../app/bindings.js';
import {
  getHandyAutoStart,
  subscribeHandyAutoStart,
} from '../../app/global-hotkey.js';
import { Button } from '../Button.js';
import { Tabs } from '../Tabs.js';
import { Icon } from '../Icon.js';
import { IconButton } from '../IconButton.js';
import { ModalShell } from './ModalShell.js';
// Type-only, so the generated module is erased before Vite resolves it.
import type { main } from '../../../wailsjs/go/models';

const DEFAULT_COLOR = '#64748b';

type TabId =
  | 'agents'
  | 'appearance'
  | 'shortcuts'
  | 'menubar'
  | 'dictation'
  | 'plugins'
  | 'updates';
// Menu bar is macOS-only and needs a login item the build can actually
// register, so its tab is absent — not disabled — everywhere else, which
// is what the section it replaced did with the same guard.
// Dictation is Windows-only (spec 575): there is no menu bar to hold the
// Handy switch, so it gets a tab of its own, present only when there is
// a switch to show.
function tabsFor(
  showMenuBar: boolean,
  showDictation: boolean,
): { id: TabId; label: string }[] {
  return [
    { id: 'agents', label: 'Agents' },
    { id: 'appearance', label: 'Appearance' },
    { id: 'shortcuts', label: 'Shortcuts' },
    ...(showMenuBar ? [{ id: 'menubar' as TabId, label: 'Menu bar' }] : []),
    ...(showDictation
      ? [{ id: 'dictation' as TabId, label: 'Dictation' }]
      : []),
    { id: 'plugins', label: 'Plugins' },
    { id: 'updates', label: 'Updates' },
  ];
}

// Applying overrides is not free: a style invalidation, then a
// getComputedStyle and a palette rebuild on EVERY live terminal, then a
// synchronous localStorage write. applyXtermTheme's own comment says
// "not per frame"; a keystroke is the per-frame case, so the work trails
// the typing by one short pause instead of riding every character.
const OVERRIDES_DEBOUNCE_MS = 150;
// SourceRepoStatusFor stats its way up a directory tree, so firing it per
// keystroke is both wasteful and unordered.
const SOURCE_REPO_DEBOUNCE_MS = 250;

// Mirrors agent.DefaultLayaURL (internal/agent/settings.go).
const LAYA_DEFAULT_URL = 'http://127.0.0.1:8000';

// Whether a Laya URL points off this machine. Unparseable text is not
// flagged: it will fail the connection test, which says why.
export function isRemoteUrl(raw: string): boolean {
  const s = raw.trim();
  if (!s) return false;
  let host: string;
  try {
    host = new URL(s).hostname;
  } catch {
    return false;
  }
  // An address, not a prefix: "127.0.0.1.example.com" is a hostname
  // that resolves anywhere. URL normalises IPv4 forms (127.1, 0x7f.1)
  // to dotted quads and brackets IPv6.
  if (host === 'localhost' || host === '[::1]') return false;
  const quad = host.match(/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/);
  return !(quad && quad[1] === '127');
}

export function Settings({ root }: { root: HTMLElement | null }): ReactNode {
  const entry = useAppStore((s) => s.modals.find((m) => m.id === 'settings'));

  // #settings sits outside React's tree, so its open/closed class is
  // applied here. The `hidden` class is load-bearing: registry.ts's
  // anyModalOpen(), keyboard.ts's per-modal gate and every e2e
  // visibility assertion read it.
  useLayoutEffect(() => {
    root?.classList.toggle('hidden', !entry);
  }, [root, entry]);

  if (!entry || !root) return null;
  // Remounted per opening, which is what resets the draft, the load
  // flags and the two debounces — the openToken the imperative version
  // carried is now this key plus a per-request unmount guard.
  return <SettingsDialog key={entry.seq} root={root} />;
}

function SettingsDialog({ root }: { root: HTMLElement }): ReactNode {
  // draft is the in-progress edit; discarded on cancel (this component
  // unmounts). Rows are plain objects, not main.CustomAgent instances —
  // the generated class is a data shape and Go re-slugs the ids on save.
  // cmdText is the command as typed. Splitting it on every keystroke and
  // rendering the join back ate a trailing space before the next word
  // could be typed; it is split once, on save.
  type AgentDraft = main.CustomAgent & { cmdText: string };
  const [draft, setDraft] = useState<AgentDraft[]>([]);
  // loading distinguishes "still fetching" from "genuinely empty" so the
  // empty state never renders over a list that is about to arrive.
  const [loading, setLoading] = useState(true);
  // loadFailed blocks Save after a failed read. Go cannot tell a
  // deliberate "delete every agent" from a draft that is empty only
  // because agents.json would not parse, so the refusal has to live here,
  // where that distinction is still known.
  const [loadFailed, setLoadFailed] = useState(false);
  // agent-settings.json. Defaults to on, matching the Go default, so a
  // slow read never flashes the box unchecked first.
  const [claudeTaskTools, setClaudeTaskTools] = useState(true);
  const [piTodoTool, setPiTodoTool] = useState(true);
  const [pinTool, setPinTool] = useState(true);
  // Per-agent ACP mode ceiling (spec 496). Only the agents the user has
  // set are keys; a missing one is the agent's acpDefaultMode, as in Go.
  const [acpCeiling, setAcpCeiling] = useState<Record<string, string>>({});
  // Laya state detection (spec 458): off by default, because turning it
  // on sends screen text to layaUrl. An empty URL means the Go default.
  const [layaEnabled, setLayaEnabled] = useState(false);
  const [layaUrl, setLayaUrl] = useState('');
  const [layaModel, setLayaModel] = useState('');
  // The last "Test connection" result: null untested, '' healthy, else
  // the reason it failed.
  const [layaTest, setLayaTest] = useState<string | null>(null);
  // Only the latest test may report: a slow answer for a URL the user
  // has since edited, or re-tested, is about the wrong server.
  const layaTestSeq = useRef(0);
  // A test can take up to 20s on a cold server; say so, and don't
  // stack a second request on top of it.
  const [layaTesting, setLayaTesting] = useState(false);
  const [agentSettingsFailed, setAgentSettingsFailed] = useState(false);
  // editor.json, loaded and saved like agent-settings.json: a file
  // that will not parse disables the section rather than being
  // silently overwritten on the next save.
  const [editorDraft, setEditorDraft] = useState<EditorDraft>({
    kind: '',
    command: '',
    app: '',
  });
  const [editorFailed, setEditorFailed] = useState(false);
  const [editorLoaded, setEditorLoaded] = useState(false);
  // keymap.json (spec 477), the same way: read fresh rather than taken
  // from the store, whose keymap falls back to the defaults when the file
  // will not parse — saving that would overwrite the user's file.
  const [keymapDraft, setKeymapDraft] = useState<Keymap>({});
  const [keymapSaved, setKeymapSaved] = useState<Keymap>({});
  const [keymapLoaded, setKeymapLoaded] = useState(false);
  const [keymapFailed, setKeymapFailed] = useState(false);
  // Why Save waits on Settings › Shortcuts: a captured shortcut another
  // command holds, waiting for Reassign or Cancel (spec 477 criterion 3),
  // or an import preview waiting for Confirm or Cancel (criterion 9).
  const [shortcutBlock, setShortcutBlock] = useState<ShortcutsBlock>(null);
  const shortcutBlocked = shortcutBlock !== null;
  // Set by the footer's link: once the Shortcuts tab is showing, put
  // focus on what is waiting — the conflict's Reassign, or the import.
  const focusConflict = useRef(false);
  // Save must never write agent settings it has not read: the checkbox's
  // initial `true` is a display default, not the user's value, and saving
  // it before the read lands would overwrite a saved `false`. The box
  // stays disabled until then, so it cannot be changed early either.
  const [agentSettingsLoaded, setAgentSettingsLoaded] = useState(false);
  // Launcher visibility (hive.agentPrefs): the full agent catalog, null
  // until ListAgents answers, and the hidden/pinned draft over it. Like
  // agents.json, the prefs are never written from a list that failed to
  // load — a draft built over nothing would wipe the stored choices.
  const [catalog, setCatalog] = useState<main.AgentInfo[] | null>(null);
  const [catalogFailed, setCatalogFailed] = useState(false);
  const [launcherPrefs, setLauncherPrefs] = useState<AgentPrefs>(() =>
    loadAgentPrefs(),
  );
  const [error, setError] = useState('');
  const [theme, setTheme] = useState<ThemeName>(() => readTheme());
  const [pair, setPair] = useState<SystemPair>(() => readPair());
  const [density, setDensity] = useState<Density>(() => readDensity());
  const [snow, setSnowPref] = useState<SnowPref>(() => readSnow());
  // Applies on change, like density: it is a view preference, not a draft.
  const gridSelectMode = useAppStore((s) => s.gridSelectMode);
  const projectGridKey = useShortcutLabel('toggle-project-grid');
  const dictateKey = useShortcutLabel('dictate-hud');
  const [overrides, setOverrides] = useState(() =>
    readOverrides().replace(/\n\s*/g, '\n'),
  );
  const [overridesError, setOverridesError] = useState('');
  // updateDraft mirrors the two saved update fields while the modal is
  // open; Cancel discards them like any other draft.
  const [channel, setChannel] = useState(CHANNEL_RELEASE);
  const [sourceRepo, setSourceRepo] = useState('');
  const [sourceRepoHint, setSourceRepoHint] = useState('');
  const [updateInfo, setUpdateInfo] = useState<main.UpdateInfo | null>(null);
  // Covers the gap between the click and the first progress event only.
  // Every progress event clears it: staging succeeding turns the button
  // into "Restart" (and an error into "Retry"), and a latch that outlived
  // the event would leave the user staring at a greyed-out button with no
  // way to apply the update but closing and reopening Settings. The
  // imperative version got this for free — renderUpdateAction reassigned
  // .disabled on every event.
  const [updateBusy, setUpdateBusy] = useState(false);
  // Always opens on Agents: it is the section people open Settings to
  // edit, and the one that grows. Deliberately not persisted.
  const [tab, setTab] = useState<TabId>('agents');

  // Menu-bar login item. Status is re-read on open rather than tracked
  // while the modal is closed: the user can add or remove the login
  // item from System Settings, so anything cached here would be a
  // guess.
  const [menuBarStatus, setMenuBarStatus] = useState('unsupported');
  const [menuBarBusy, setMenuBarBusy] = useState(false);
  const [menuBarError, setMenuBarError] = useState('');

  useEffect(() => {
    let live = true;
    MenuBarLoginItemStatus()
      .then((s) => {
        if (live) setMenuBarStatus(s);
      })
      .catch(() => {
        if (live) setMenuBarStatus('unsupported');
      });
    return () => {
      live = false;
    };
  }, []);

  // Handy auto-start (spec 573). Offered only when Handy is installed and
  // the daemon has said what the switch is: a daemon too old to carry it
  // would ignore the write. Re-checked on open, like the login item.
  const [handyInstalled, setHandyInstalled] = useState(false);
  const [handyError, setHandyError] = useState('');
  const handyAutoStart = useSyncExternalStore(
    subscribeHandyAutoStart,
    getHandyAutoStart,
  );
  useEffect(() => {
    let live = true;
    HandyInstalled()
      .then((yes) => {
        if (live) setHandyInstalled(yes);
      })
      .catch(() => {
        if (live) setHandyInstalled(false);
      });
    return () => {
      live = false;
    };
  }, []);

  async function setHandy(on: boolean) {
    setHandyError('');
    try {
      await SetHandyAutoStart(on);
    } catch (err) {
      setHandyError(String(err));
    }
  }

  async function toggleMenuBarLoginItem() {
    const enable = menuBarStatus !== 'enabled';
    setMenuBarBusy(true);
    setMenuBarError('');
    try {
      await SetMenuBarLoginItem(enable);
      setMenuBarStatus(await MenuBarLoginItemStatus());
    } catch (err) {
      // Verbatim, not flattened into "could not enable": on the builds
      // Hive currently ships this fails with a code-signing error, and
      // that is the only thing telling the user it is not their fault
      // and not fixable from here.
      setMenuBarError(String(err));
    } finally {
      setMenuBarBusy(false);
    }
  }

  const menuBarHint = menuBarError
    ? `Could not change the login item: ${menuBarError}`
    : menuBarStatus === 'enabled'
      ? 'macOS starts the Hive menu bar at login.'
      : menuBarStatus === 'requires-approval'
        ? 'Waiting for approval in System Settings ▸ General ▸ Login Items.'
        : 'Off by default. The menu bar already appears whenever the daemon ' +
          'or a window starts; this adds it at login before either has run.';

  // Staging runs in Go and outlives this modal, so the button follows
  // the same progress events the banner does rather than any local
  // state. The state it starts from is re-read on open (UpdateStatus
  // below) rather than tracked while the dialog is closed.
  useEffect(
    () =>
      EventsOn('update:progress', (info: main.UpdateInfo | null) => {
        setUpdateInfo(info);
        setUpdateBusy(false);
      }),
    [],
  );

  const listRef = useRef<HTMLDivElement | null>(null);
  // The row index whose delete button took the last click. render()
  // destroyed the button that had focus, dropping it to <body> — from
  // there the Tab trap has no boundary to wrap and the next Tab walks
  // behind the backdrop. Put focus back on the row that took this one's
  // place, or on "Add agent".
  const refocusDelete = useRef<number | null>(null);
  // Focus the newly added row's name box, once it exists.
  const focusLastName = useRef(false);

  const editingEnabled = !loading && !loadFailed;

  // ---------- the load, and the focus it lands with ----------

  // Mount-only: this effect IS the open, and re-running it would refetch
  // under an edited draft.
  // biome-ignore lint/correctness/useExhaustiveDependencies: see above
  useEffect(() => {
    let live = true;
    // Drop the active tile's visual focus and pull focus into the
    // dialog — same discipline as the help overlay. Without this, focus
    // stays on the terminal and keystrokes leak behind the backdrop.
    document.getElementById('settings-close')?.focus();

    ListCustomAgents()
      .then((list) => {
        if (!live) return; // closed and reopened; stale
        setLoading(false);
        setDraft(
          (list || []).map((a) => ({
            id: a.id || '',
            name: a.name || '',
            cmd: a.cmd || [],
            cmdText: (a.cmd || []).join(' '),
            color: a.color || DEFAULT_COLOR,
          })) as AgentDraft[],
        );
      })
      .catch((err) => {
        if (!live) return;
        setLoading(false);
        // Editing stays disabled: the draft is empty only because the
        // read failed, and saving it would destroy agents.json.
        setLoadFailed(true);
        showError(
          `Could not read agents.json — fix or move the file, then reopen Settings. (${String(err?.message || err)})`,
        );
      });

    ListAgents()
      .then((list) => {
        if (!live) return;
        const all = list || [];
        // Ids of agents that no longer exist (a deleted custom agent)
        // are dropped here, so the next Save clears them out.
        const known = new Set(all.map((a) => a.id));
        setLauncherPrefs((p) => ({
          hidden: p.hidden.filter((id) => known.has(id)),
          pinned: p.pinned.filter((id) => known.has(id)),
        }));
        setCatalog(all);
      })
      .catch(() => {
        if (live) setCatalogFailed(true);
      });

    GetAgentSettings()
      .then((s) => {
        if (!live) return;
        setClaudeTaskTools(s?.claude_task_tools ?? true);
        setPiTodoTool(s?.pi_todo_tool ?? true);
        setPinTool(s?.pin_tool ?? true);
        setAcpCeiling(s?.acp_mode_ceiling ?? {});
        setLayaEnabled(s?.laya_enabled ?? false);
        setLayaUrl(s?.laya_url ?? '');
        setLayaModel(s?.laya_model ?? '');
        setAgentSettingsFailed(false);
        setAgentSettingsLoaded(true);
      })
      // Same rule as agents.json and update.json: a file that will not
      // parse must not be silently replaced by the defaults on the next
      // save. The toggle is disabled and the save skips it.
      .catch((err) => {
        if (!live) return;
        setAgentSettingsFailed(true);
        showError(
          `Could not read agent-settings.json — fix or move the file, then reopen Settings. (${String(err?.message || err)})`,
        );
      });

    GetKeymap()
      .then((k) => {
        if (!live) return;
        // A malformed entry (a hand-typed null) is dropped on its own,
        // as the boot load does; the rest stays editable.
        const km = canonicalKeymap(keymapFromJSON(k).keymap);
        setKeymapDraft(km);
        setKeymapSaved(km);
        setKeymapLoaded(true);
      })
      .catch((err) => {
        if (!live) return;
        setKeymapFailed(true);
        showError(
          `Could not read keymap.json — fix or move the file, then reopen Settings. (${String(err?.message || err)})`,
        );
      });

    GetEditorSettings()
      .then((s) => {
        if (!live) return;
        setEditorDraft({
          kind: (s?.kind ?? '') as EditorDraft['kind'],
          command: s?.command ?? '',
          app: s?.app ?? '',
        });
        setEditorFailed(false);
        setEditorLoaded(true);
      })
      .catch((err) => {
        if (!live) return;
        setEditorFailed(true);
        showError(
          `Could not read editor.json — fix or move the file, then reopen Settings. (${String(err?.message || err)})`,
        );
      });

    GetUpdateSettings()
      .then((s) => {
        if (!live) return;
        setChannel(
          s?.channel === CHANNEL_LATEST ? CHANNEL_LATEST : CHANNEL_RELEASE,
        );
        setSourceRepo(s?.source_repo || '');
      })
      // A corrupt update.json must not be silently replaced by defaults
      // on the next save, so surface it the way a bad agents.json is.
      .catch((err) => {
        if (!live) return;
        showError(String(err?.message || err));
      });

    // Read back from Go rather than tracked here, which is what keeps
    // the button in agreement with the banner.
    UpdateStatus()
      .then((info) => live && setUpdateInfo(info))
      .catch(() => live && setUpdateInfo(null));

    return () => {
      live = false;
    };
  }, []);

  // ---------- errors ----------

  function showError(msg: string) {
    setError(msg);
  }

  // ---------- appearance ----------

  // One place stamps the theme, so the three things that must happen
  // together cannot drift apart: the attribute, the terminals (xterm
  // caches its palette; a CSS change alone leaves every open session on
  // the old colours), and the stored choice.
  function selectDensity(d: Density) {
    setDensity(d);
    applyDensity(d);
    try {
      localStorage.setItem(DENSITY_KEY, d);
    } catch {
      // Denied storage: applied for this session, not remembered.
    }
  }

  function selectSnow(p: SnowPref) {
    setSnowPref(p);
    setSnow(p);
    try {
      localStorage.setItem(SNOW_KEY, p);
    } catch {
      // Denied storage: applied for this session, not remembered.
    }
  }

  function selectPreset(name: ThemeName) {
    setTheme(name);
    applyTheme(name);
    applyXtermTheme();
    try {
      localStorage.setItem(THEME_KEY, name);
    } catch {
      // Denied storage: applied for this session, not remembered.
    }
  }

  // One half of the System pair. Same trio as selectPreset, but the
  // stored CHOICE ('system') is untouched — only what it resolves to
  // changes. The new pair is handed to applyTheme rather than read back
  // out of storage, so a denied store still repaints for this session.
  function selectHalf(half: keyof SystemPair, name: StampableTheme) {
    const next = { ...pair, [half]: name };
    setPair(next);
    try {
      localStorage.setItem(
        half === 'dark' ? THEME_DARK_KEY : THEME_LIGHT_KEY,
        name,
      );
    } catch {
      // Denied storage: applied for this session, not remembered.
    }
    applyTheme('system', document, next);
    applyXtermTheme();
  }

  // Debounced, and cancelled on close by the cleanup: a pending timer
  // would otherwise fire after the dialog is gone with the text as it
  // was, and on a reopen inside the window write that back over what the
  // box now shows.
  const firstOverrides = useRef(true);
  useEffect(() => {
    if (firstOverrides.current) {
      // The mount value is what is already applied; re-applying it would
      // rewrite storage for a dialog the user only looked at.
      firstOverrides.current = false;
      return;
    }
    const t = setTimeout(() => {
      // Rejected lines are reported; accepted ones apply. Typing "--acc"
      // reports one rejected line and changes nothing, which is the
      // honest answer.
      const { css, rejected } = sanitizeOverrides(overrides);
      applyOverrides(css);
      applyXtermTheme();
      writeOverrides(css);
      setOverridesError(
        rejected.length === 0
          ? ''
          : `Ignored ${rejected.length} line(s) — only "--token: value;" declarations are allowed: ${rejected.join(' / ')}`,
      );
    }, OVERRIDES_DEBOUNCE_MS);
    return () => clearTimeout(t);
  }, [overrides]);

  // ---------- updates ----------

  const isLatest = channel === CHANNEL_LATEST;
  useEffect(() => {
    if (!isLatest) {
      setSourceRepoHint('');
      return;
    }
    let live = true;
    const t = setTimeout(() => {
      SourceRepoStatusFor(sourceRepo)
        .then((st) => {
          if (!live || !st) return;
          if (st.error) {
            setSourceRepoHint(st.error);
            return;
          }
          setSourceRepoHint(
            st.detected ? `Detected ${st.path}` : `Using ${st.path}`,
          );
        })
        .catch((err) => {
          if (!live) return;
          setSourceRepoHint(String(err?.message || err));
        });
    }, SOURCE_REPO_DEBOUNCE_MS);
    return () => {
      live = false;
      clearTimeout(t);
    };
  }, [isLatest, sourceRepo]);

  function browseSourceRepo() {
    PickDirectory(sourceRepo)
      .then((dir) => {
        if (!dir) return; // cancelled
        setSourceRepo(dir);
      })
      .catch((err) => showError(String(err?.message || err)));
  }

  const updateBtn = updateButtonState(updateInfo);

  // MenuBarLoginItemStatus resolves after mount, so the strip gains its
  // Menu bar tab once the answer arrives — and toggleMenuBarLoginItem
  // re-reads the status after every toggle, so the tab can leave the
  // strip too. "unsupported" is Go's default: branch (loginitem_darwin.go),
  // not just macOS 12 and earlier, so an unexpected status code is enough
  // to lose the tab under the user mid-session. activeTab is what keeps
  // that from rendering as a strip with no selected tab, no visible panel,
  // and — because Tabs resolves the active id by index — dead arrow keys.
  const showMenuBar = isMac && menuBarStatus !== 'unsupported';
  const showHandy = handyInstalled && handyAutoStart !== null;
  const showDictation = isWindows && showHandy;
  const blockedMsg =
    shortcutBlock === 'import'
      ? 'Finish the shortcut import to save.'
      : 'Resolve the shortcut conflict to save.';
  const tabs = tabsFor(showMenuBar, showDictation);
  // The Handy switch (spec 573): in the Menu bar tab on macOS, in the
  // Dictation tab on Windows (spec 575).
  const handySwitch = (
    <>
      <label className="settings-check">
        <input
          id="settings-handy-auto-start"
          type="checkbox"
          checked={handyAutoStart === true}
          aria-describedby="settings-handy-auto-start-hint"
          onChange={(e) => setHandy(e.target.checked)}
        />
        <span>Start Handy recording when the dictation box opens</span>
      </label>
      <p id="settings-handy-auto-start-hint" className="settings-hint">
        {handyError
          ? `Could not change it: ${handyError}`
          : 'One key to dictate: ' +
            (dictateKey ? `${dictateKey} ` : 'the dictation shortcut ') +
            `opens the box and Handy starts listening. ${isMac ? '↩' : 'Enter'} stops Handy ` +
            `and sends the text; ${isMac ? 'esc' : 'Esc'} cancels. Handy must be running. ` +
            'If Handy is already recording, the shortcut stops it ' +
            'instead.'}
      </p>
    </>
  );
  const activeTab = tabs.some((t) => t.id === tab) ? tab : 'agents';

  useEffect(() => {
    if (!focusConflict.current || activeTab !== 'shortcuts') return;
    focusConflict.current = false;
    const q = (sel: string) =>
      root.querySelector<HTMLElement>(`#settings-panel-shortcuts ${sel}`);
    // An import: its first unsettled conflict, else Confirm once a mode is
    // chosen, else the mode choice.
    (
      q('[data-action="reassign"]') ??
      q('[data-action="reassign-import"]') ??
      (q('input[name="shortcut-import-mode"]:checked')
        ? q('[data-action="confirm-import"]')
        : q('input[name="shortcut-import-mode"]'))
    )?.focus();
  }, [activeTab, root]);

  function runUpdate() {
    if (updateBtn.action === 'restart' || updateBtn.action === 'reload') {
      // Shared with the banner: confirm overlay + re-entrancy guard +
      // the daemon-restart flag live there, and applying is exactly as
      // destructive from here as it is from the banner.
      void applyUpdateAndRestart(
        updateInfo?.latest || '',
        updateBtn.action === 'reload' ? 'gui' : 'full',
      );
      return;
    }
    if (updateBtn.action === 'start') {
      setUpdateBusy(true);
      // A synchronous refusal from StartUpdate emits no update:progress
      // event, so re-enable the button here rather than leaving it dead.
      StartUpdate().catch((err) => {
        setUpdateBusy(false);
        showError(String(err?.message || err));
      });
    }
  }

  // ---------- agents ----------

  function addAgentRow() {
    setDraft((cur) => [
      ...cur,
      {
        id: '',
        name: '',
        cmd: [],
        cmdText: '',
        color: DEFAULT_COLOR,
      } as AgentDraft,
    ]);
    showError('');
    focusLastName.current = true;
  }

  function deleteAgentRow(i: number) {
    setDraft((cur) => cur.filter((_, idx) => idx !== i));
    showError('');
    refocusDelete.current = i;
  }

  function patchAgent(i: number, patch: Partial<AgentDraft>) {
    setDraft((cur) =>
      cur.map((a, idx) => (idx === i ? { ...a, ...patch } : a)),
    );
  }

  // The refs are read, never subscribed to: this effect exists to put
  // focus back after the list re-rendered, so `draft` is the whole
  // dependency.
  // biome-ignore lint/correctness/useExhaustiveDependencies: see above
  useEffect(() => {
    if (focusLastName.current) {
      focusLastName.current = false;
      listRef.current
        ?.querySelector<HTMLElement>(
          '.settings-agent-row:last-child .settings-agent-name',
        )
        ?.focus();
      return;
    }
    const i = refocusDelete.current;
    if (i == null) return;
    refocusDelete.current = null;
    const dels =
      listRef.current?.querySelectorAll<HTMLElement>(
        '.settings-agent-delete',
      ) ?? [];
    (
      dels[Math.min(i, dels.length - 1)] ??
      document.getElementById('settings-agent-add')
    )?.focus();
  }, [draft]);

  // ---------- save ----------

  function saveSettings() {
    // A draft that is empty because the file would not parse must never
    // be written back over it.
    if (loading || loadFailed || shortcutBlocked) return;
    // Drop fully-blank rows so an accidental "+ Add agent" doesn't block
    // the save with a validation error.
    const payload = draft
      .map(
        ({ cmdText, ...a }) =>
          ({ ...a, cmd: splitCommand(cmdText) }) as main.CustomAgent,
      )
      .filter((a) => a.name.trim() || a.cmd.length);
    // Both writes are validated Go-side and either can be rejected, so
    // one of them is going to be the "partial save" on failure. Agents go
    // first because that is the recoverable order: a rejected channel
    // leaves the modal open on the row that caused it, with the agent
    // edits already durable. The reverse strands a saved channel behind a
    // Cancel that no longer discards it.
    SaveCustomAgents(payload)
      .then(() =>
        !agentSettingsLoaded || agentSettingsFailed
          ? undefined
          : SaveAgentSettings({
              claude_task_tools: claudeTaskTools,
              pi_todo_tool: piTodoTool,
              pin_tool: pinTool,
              acp_mode_ceiling: acpCeiling,
              laya_enabled: layaEnabled,
              laya_url: layaUrl.trim(),
              laya_model: layaModel.trim(),
            } as main.AgentSettings),
      )
      .then(() =>
        SaveUpdateSettings({
          channel,
          source_repo: sourceRepo,
        } as main.UpdateSettings),
      )
      .then(() =>
        !editorLoaded || editorFailed
          ? undefined
          : SaveEditorSettings(editorDraft as main.EditorSettings),
      )
      .then(() => {
        if (catalog && !catalogFailed) saveAgentPrefs(launcherPrefs);
      })
      .then(() => {
        if (!keymapLoaded || keymapFailed) return;
        if (sameKeymap(keymapDraft, keymapSaved)) return;
        const km = canonicalKeymap(keymapDraft);
        // The store drives dispatch, every label and the native menu, so
        // the new keys work as soon as the file is written.
        return SaveKeymap(km as main.Keymap).then(() => setKeymap(km));
      })
      .then(closeSettings)
      // Go returns one joined error naming every rejected entry; show it
      // verbatim rather than paraphrasing it into something vaguer.
      .catch((err) => showError(String(err?.message || err)));
  }

  // Enter confirms the dialog — AGENTS.md lists dialog confirm/cancel
  // (Enter / Esc) as a hard-coded, non-rebindable binding, and the
  // footer hint says so. Two exclusions:
  //   * the Appearance textarea, where Enter is a newline (turning
  //     "next line of overrides" into "save and close" is the bug this
  //     started as),
  //   * buttons, where Enter is the button's own activation — Cancel
  //     would otherwise close AND save on the same keystroke.
  //
  // Pre-Phase-3 this fired only from `input[type=text]`, which is why
  // the hint was inaccurate the moment it was added: Enter did nothing
  // from the selects or the panel itself.
  //
  // On the root element, not on a wrapper: the body's children are the
  // tab strip, one panel per tab and the error slot, so there is no
  // single element covering the fields to hang a React handler on.
  // Re-attached each render so it closes over the current draft.
  useEffect(() => {
    function onKeyDown(e: KeyboardEvent) {
      if (e.key !== 'Enter') return;
      const target = e.target as HTMLElement | null;
      if (
        target instanceof HTMLTextAreaElement ||
        target instanceof HTMLButtonElement
      ) {
        return;
      }
      // The Plugins tab has no draft to save: its controls act at once,
      // and Enter in its source field installs. This listener sits on
      // #settings and so runs before React's own handler (delegated at
      // the app root) could preventDefault — hence a check by place, not
      // by defaultPrevented. Without it Enter would also save and close
      // the dialog mid-install.
      if (target?.closest('#settings-panel-plugins')) return;
      e.preventDefault();
      saveSettings();
    }
    root.addEventListener('keydown', onKeyDown);
    return () => root.removeEventListener('keydown', onKeyDown);
  });

  return (
    <ModalShell
      id="settings"
      root={root}
      title="Settings"
      size="md"
      onClose={closeSettings}
      onEscape={dismissSettings}
      hints={[
        { keys: '[esc]', label: 'cancel' },
        { keys: '[enter]', label: 'save' },
      ]}
      actions={
        <>
          {/* Save is disabled while a conflict waits, and the conflict
              itself may be on a tab the user has left, so the footer —
              visible from every tab — says why and leads back to it. */}
          {shortcutBlocked ? (
            <p
              id="settings-save-blocked"
              className="settings-save-blocked"
              role="status"
            >
              <Icon name="state-error" size={12} />
              {/* Off the Shortcuts tab the words themselves lead back to
                  the conflict: a separate button would wrap Save. */}
              {activeTab === 'shortcuts' ? (
                <span>{blockedMsg}</span>
              ) : (
                <button
                  type="button"
                  id="settings-show-conflict"
                  className="settings-save-blocked__link"
                  onClick={() => {
                    focusConflict.current = true;
                    setTab('shortcuts');
                  }}
                >
                  {blockedMsg}
                </button>
              )}
            </p>
          ) : null}
          <Button id="settings-cancel" label="Cancel" onClick={closeSettings} />
          <Button
            id="settings-save"
            label="Save"
            kind="primary"
            disabled={!editingEnabled || shortcutBlocked}
            extra={{
              'aria-describedby': shortcutBlocked
                ? 'settings-save-blocked'
                : undefined,
            }}
            onClick={saveSettings}
          />
        </>
      }
    >
      <Tabs
        id="settings"
        label="Settings sections"
        tabs={tabs}
        active={activeTab}
        onChange={setTab}
      />
      <Panel tab="agents" active={activeTab}>
        {/* No <h4>: the selected tab is this section's heading, and the
            panel is aria-labelledby it. */}
        <p className="settings-hint">
          Define your own tools — a command and its arguments. They appear in
          the new-session menu alongside the built-ins.
        </p>
        <label className="settings-check">
          <input
            id="settings-claude-task-tools"
            type="checkbox"
            checked={claudeTaskTools}
            disabled={!agentSettingsLoaded || agentSettingsFailed}
            aria-describedby="settings-claude-task-tools-hint"
            onChange={(e) => setClaudeTaskTools(e.target.checked)}
          />
          <span>Show Claude's plan progress in the sidebar</span>
        </label>
        <p id="settings-claude-task-tools-hint" className="settings-hint">
          Turns on Claude Code's task list for sessions Hive starts, so the
          sidebar can show how far each one is through its plan. It uses some of
          the model's context, and applies to newly started sessions only. If
          you set <code>CLAUDE_CODE_ENABLE_TODO_TOOLS</code> yourself, Hive
          leaves it alone.
        </p>
        <label className="settings-check">
          <input
            id="settings-pi-todo-tool"
            type="checkbox"
            checked={piTodoTool}
            disabled={!agentSettingsLoaded || agentSettingsFailed}
            aria-describedby="settings-pi-todo-tool-hint"
            onChange={(e) => setPiTodoTool(e.target.checked)}
          />
          <span>Show Pi's plan progress in the sidebar</span>
        </label>
        <p id="settings-pi-todo-tool-hint" className="settings-hint">
          Pi has no task list of its own, so Hive adds a <code>hive_todo</code>{' '}
          tool to the Pi sessions it starts, and the sidebar shows how far each
          one is through its plan. It uses some of the model's context, and
          applies to newly started sessions only.
        </p>
        <label className="settings-check">
          <input
            id="settings-pin-tool"
            type="checkbox"
            checked={pinTool}
            disabled={!agentSettingsLoaded || agentSettingsFailed}
            aria-describedby="settings-pin-tool-hint"
            onChange={(e) => setPinTool(e.target.checked)}
          />
          <span>Let agents pin important responses (Claude, Pi)</span>
        </label>
        <p id="settings-pin-tool-hint" className="settings-hint">
          Gives Claude and Pi sessions a tool to pin answers worth keeping — a
          decision, a root cause, a recipe — and asks them to use it. Pins show
          in the session's inspector and survive restarts. It uses some of the
          model's context, and applies to newly started sessions only.
        </p>
        {(catalog ?? []).some((a) => a.acpModes?.length) && (
          <>
            <p id="settings-acp-ceiling-hint" className="settings-hint">
              The most an ACP session may do without asking. Hive starts each
              ACP session in this mode, or a stricter one a workflow asks for,
              and switches it back if the agent tries to go further on its own.
              Applies when a session starts.
            </p>
            {(catalog ?? [])
              .filter((a) => a.acpModes?.length)
              .map((a) => (
                <label className="hv-field" key={a.id}>
                  <span className="hv-field__label">{a.name} ACP mode</span>
                  <select
                    id={`settings-acp-ceiling-${a.id}`}
                    className="hv-input"
                    aria-describedby="settings-acp-ceiling-hint"
                    value={acpCeiling[a.id] ?? a.acpDefaultMode ?? ''}
                    disabled={!agentSettingsLoaded || agentSettingsFailed}
                    onChange={(e) => {
                      const mode = e.target.value;
                      setAcpCeiling((c) => ({ ...c, [a.id]: mode }));
                    }}
                  >
                    {(a.acpModes ?? []).map((m) => (
                      <option key={m.id} value={m.id}>
                        {m.id === a.acpDefaultMode
                          ? `${m.label} (default)`
                          : m.label}
                      </option>
                    ))}
                  </select>
                </label>
              ))}
          </>
        )}
        <div id="settings-agents-list" ref={listRef}>
          {loading ? (
            <p className="settings-hint">Loading…</p>
          ) : draft.length === 0 ? (
            <p className="settings-hint">No custom agents yet.</p>
          ) : (
            draft.map((a, i) => (
              // Index keys on purpose: a new row has no id at all until
              // Go assigns one on save, and the position IS the identity
              // here — every edit and the delete address a row by index.
              // biome-ignore lint/suspicious/noArrayIndexKey: see above
              <div className="settings-agent-row" key={i}>
                <span
                  className="hv-swatch"
                  style={{ ['--swatch' as string]: a.color || DEFAULT_COLOR }}
                >
                  <input
                    type="color"
                    aria-label="Agent color"
                    value={a.color || DEFAULT_COLOR}
                    onChange={(e) => patchAgent(i, { color: e.target.value })}
                  />
                </span>
                <input
                  type="text"
                  className="hv-input settings-agent-name"
                  autoComplete="off"
                  autoCorrect="off"
                  autoCapitalize="off"
                  spellCheck={false}
                  aria-label="Agent name"
                  placeholder="Name (e.g. Claude Lite)"
                  value={a.name || ''}
                  onChange={(e) => patchAgent(i, { name: e.target.value })}
                />
                <input
                  type="text"
                  className="hv-input settings-agent-cmd"
                  autoComplete="off"
                  // macOS text substitution runs inside the webview and
                  // turned `--model` into an em dash. WebKit honours
                  // autocorrect="off" on macOS (webkit.org/b/151019).
                  autoCorrect="off"
                  autoCapitalize="off"
                  spellCheck={false}
                  aria-label="Agent command"
                  placeholder="Command (e.g. claude --model haiku)"
                  value={a.cmdText}
                  onChange={(e) => patchAgent(i, { cmdText: e.target.value })}
                />
                <IconButton
                  icon="x"
                  label={`Delete ${a.name || 'agent'}`}
                  className="settings-agent-delete"
                  onClick={() => deleteAgentRow(i)}
                />
              </div>
            ))
          )}
        </div>
        <Button
          id="settings-agent-add"
          label="Add agent"
          icon="plus"
          disabled={!editingEnabled}
          onClick={addAgentRow}
        />
        <h4>In the new-session menu</h4>
        {catalogFailed ? (
          <p className="settings-hint" id="settings-launcher-failed">
            Could not load the agent list, so launcher visibility cannot be
            edited right now. Your saved choices are unchanged.
          </p>
        ) : catalog === null ? (
          <p className="settings-hint">Loading…</p>
        ) : (
          <LauncherAgents
            catalog={catalog}
            prefs={launcherPrefs}
            onChange={setLauncherPrefs}
          />
        )}
        {/* Below the agent list, not above it: the list is what people
            open Settings to edit, and it must be on screen at open
            (test/e2e/settings.spec.ts). */}
        <h4>Agent state detection</h4>
        <label className="settings-check">
          <input
            id="settings-laya-enabled"
            type="checkbox"
            checked={layaEnabled}
            disabled={!agentSettingsLoaded || agentSettingsFailed}
            aria-describedby="settings-laya-hint"
            onChange={(e) => setLayaEnabled(e.target.checked)}
          />
          <span>Ask a local Laya model what quiet sessions are doing</span>
        </label>
        <p id="settings-laya-hint" className="settings-hint">
          For sessions without agent hooks — and hooked ones that have gone
          quiet — Hive sends the visible screen to your Laya server to tell
          working, idle, waiting and failed apart. You run the server; set{' '}
          <code>HIVE_LAYA_API_KEY</code> in Hive's environment if it needs a
          key. Applies at once.
        </p>
        <label className="hv-field">
          <span className="hv-field__label">Server URL</span>
          <input
            id="settings-laya-url"
            type="text"
            className="hv-input"
            autoComplete="off"
            autoCorrect="off"
            autoCapitalize="off"
            spellCheck={false}
            placeholder={LAYA_DEFAULT_URL}
            value={layaUrl}
            disabled={!agentSettingsLoaded || agentSettingsFailed}
            onChange={(e) => {
              setLayaUrl(e.target.value);
              layaTestSeq.current++;
              setLayaTest(null);
            }}
          />
        </label>
        {isRemoteUrl(layaUrl) ? (
          <p
            id="settings-laya-remote-warning"
            className="settings-hint settings-warning"
          >
            This is not your machine: session screens, which can include
            anything a program printed, will be sent to that host.
          </p>
        ) : null}
        <label className="hv-field">
          <span className="hv-field__label">Model (optional)</span>
          <input
            id="settings-laya-model"
            type="text"
            className="hv-input"
            autoComplete="off"
            autoCorrect="off"
            autoCapitalize="off"
            spellCheck={false}
            placeholder="server default"
            value={layaModel}
            disabled={!agentSettingsLoaded || agentSettingsFailed}
            onChange={(e) => {
              // A test result is about a URL and a model; either edit
              // makes it, and any test still in flight, stale. The stale
              // probe keeps the button disabled until it settles, so two
              // probes never queue on a single-worker server.
              setLayaModel(e.target.value);
              layaTestSeq.current++;
              setLayaTest(null);
            }}
          />
        </label>
        <Button
          id="settings-laya-test"
          label={layaTesting ? 'Testing…' : 'Test connection'}
          disabled={!agentSettingsLoaded || agentSettingsFailed || layaTesting}
          onClick={() => {
            setLayaTest(null);
            setLayaTesting(true);
            const seq = ++layaTestSeq.current;
            const settle = (reason: string) => {
              setLayaTesting(false);
              if (seq === layaTestSeq.current) setLayaTest(reason);
            };
            TestLayaConnection(layaUrl.trim(), layaModel.trim()).then(
              settle,
              (err) => settle(String(err?.message || err)),
            );
          }}
        />
        {layaTest === null ? null : (
          <p
            id="settings-laya-test-result"
            role="status"
            className={
              layaTest ? 'settings-hint settings-warning' : 'settings-hint'
            }
          >
            {layaTest ? `Connection test failed: ${layaTest}` : 'Connected.'}
          </p>
        )}
      </Panel>

      <Panel tab="appearance" active={activeTab}>
        <p className="settings-hint">
          Applies as you change it, and is remembered. Cancel does not undo it.
        </p>
        <label className="hv-field">
          <span className="hv-field__label">Theme</span>
          <select
            id="settings-theme"
            className="hv-input"
            aria-label="Theme"
            value={theme}
            onChange={(e) => selectPreset(e.target.value as ThemeName)}
          >
            <PresetOptions presets={PRESETS} />
          </select>
        </label>
        {theme === 'system' && (
          <div className="settings-pair">
            <label className="hv-field">
              <span className="hv-field__label">When the OS is dark</span>
              <select
                id="settings-theme-dark"
                className="hv-input"
                aria-label="Theme when the OS is dark"
                value={pair.dark}
                onChange={(e) =>
                  selectHalf('dark', e.target.value as StampableTheme)
                }
              >
                <PresetOptions presets={STAMPABLE_PRESETS} />
              </select>
            </label>
            <label className="hv-field">
              <span className="hv-field__label">When the OS is light</span>
              <select
                id="settings-theme-light"
                className="hv-input"
                aria-label="Theme when the OS is light"
                value={pair.light}
                onChange={(e) =>
                  selectHalf('light', e.target.value as StampableTheme)
                }
              >
                <PresetOptions presets={STAMPABLE_PRESETS} />
              </select>
            </label>
          </div>
        )}
        <label className="hv-field">
          <span className="hv-field__label">Sidebar density</span>
          <select
            id="settings-density"
            className="hv-input"
            aria-label="Sidebar density"
            value={density}
            onChange={(e) => selectDensity(e.target.value as Density)}
          >
            {DENSITIES.map((d) => (
              <option key={d.id} value={d.id}>
                {d.label}
              </option>
            ))}
          </select>
        </label>
        <label className="hv-field">
          <span className="hv-field__label">Festive snow</span>
          <select
            id="settings-snow"
            className="hv-input"
            aria-label="Festive snow"
            aria-describedby="settings-snow-hint"
            value={snow}
            onChange={(e) => selectSnow(e.target.value as SnowPref)}
          >
            {SNOW_PREFS.map((p) => (
              <option key={p.id} value={p.id}>
                {p.label}
              </option>
            ))}
          </select>
        </label>
        <p id="settings-snow-hint" className="settings-hint">
          Snow drifts behind your text while Hive is the window in front. It
          stays off if your system is set to reduce motion.
        </p>
        <label className="settings-check">
          <input
            id="settings-grid-select-auto"
            type="checkbox"
            checked={gridSelectMode === 'auto'}
            aria-describedby="settings-grid-select-auto-hint"
            onChange={(e) =>
              setGridSelectMode(e.target.checked ? 'auto' : 'manual')
            }
          />
          <span>Open a grid as soon as I select a second session</span>
        </label>
        <p id="settings-grid-select-auto-hint" className="settings-hint">
          {isMac ? '⌘' : 'Ctrl'}-click sidebar sessions to tile just those.
          {projectGridKey
            ? ` Turn this off to only mark them, then press ${projectGridKey} to open the grid — with two or more marked, that key opens them until you click a session normally.`
            : ' Turn this off to only mark them and open the grid yourself.'}
        </p>
        <p className="settings-hint">
          Override any design token, one declaration per line. Fonts must
          already be installed on this machine.
        </p>
        <label className="hv-field">
          <span className="hv-field__label">Custom tokens</span>
          <textarea
            id="settings-overrides"
            className="hv-input hv-input--mono"
            aria-label="Custom tokens"
            // Programmatic link to the slot this box writes its
            // rejections into: without it a screen reader never hears why
            // a line was ignored.
            aria-describedby="settings-overrides-error"
            rows={4}
            spellCheck={false}
            placeholder="--accent: #7aa2f7;"
            value={overrides}
            onChange={(e) => setOverrides(e.target.value)}
          />
        </label>
        <p
          id="settings-overrides-error"
          role="alert"
          className={
            overridesError ? 'hv-field-error' : 'hv-field-error hidden'
          }
        >
          {overridesError}
        </p>
        <EditorSettings
          draft={editorDraft}
          onChange={setEditorDraft}
          status={editorFailed ? 'failed' : editorLoaded ? 'ready' : 'loading'}
        />
      </Panel>

      <Panel tab="shortcuts" active={activeTab}>
        <ShortcutsPanel
          draft={keymapDraft}
          onChange={setKeymapDraft}
          status={keymapFailed ? 'failed' : keymapLoaded ? 'ready' : 'loading'}
          onBlockedChange={setShortcutBlock}
          onError={showError}
        />
      </Panel>

      {showMenuBar ? (
        <Panel tab="menubar" active={activeTab}>
          {/* The menu bar is macOS-only and starts itself whenever hived or
            a window does, so this tab is about ONE thing: whether launchd
            should start it at login too. Unsigned builds cannot register
            a login item, and the error says so rather than the toggle
            springing silently back. The tab itself is absent wherever the
            section would have been (see TABS below), so this panel only
            ever renders on a Mac that supports the login item. */}
          <p className="settings-hint">
            The Hive menu bar shows the daemon's version and sessions, and keeps
            working when every window is closed. It starts on its own whenever
            Hive does.
          </p>
          <div className="settings-field">
            <Button
              id="settings-menubar-login-item"
              label={
                menuBarStatus === 'enabled'
                  ? 'Stop starting at login'
                  : 'Start at login'
              }
              disabled={menuBarBusy}
              onClick={toggleMenuBarLoginItem}
            />
          </div>
          <p id="settings-menubar-hint" className="settings-hint">
            {menuBarHint}
          </p>
          {showHandy ? handySwitch : null}
        </Panel>
      ) : null}

      {showDictation ? (
        <Panel tab="dictation" active={activeTab}>
          {handySwitch}
        </Panel>
      ) : null}

      <Panel tab="plugins" active={activeTab}>
        <PluginsPanel active={activeTab === 'plugins'} onError={showError} />
      </Panel>

      <Panel tab="updates" active={activeTab}>
        <p className="settings-hint">
          Hive checks for updates in the background. Nothing is downloaded or
          built until you press Update.
        </p>
        <label className="hv-field">
          <span className="hv-field__label">Channel</span>
          <select
            id="settings-update-channel"
            className="hv-input"
            aria-label="Update channel"
            value={channel}
            onChange={(e) =>
              setChannel(
                e.target.value === CHANNEL_LATEST
                  ? CHANNEL_LATEST
                  : CHANNEL_RELEASE,
              )
            }
          >
            <option value={CHANNEL_RELEASE}>Release — tagged versions</option>
            <option value={CHANNEL_LATEST}>
              Latest — tip of your checkout
            </option>
          </select>
        </label>
        {/* A container, not a field: it holds the labelled input and the
            Browse button on one line, and is hidden wholesale on the
            release channel. */}
        <div
          id="settings-source-repo-row"
          className={isLatest ? 'settings-field' : 'settings-field hidden'}
        >
          <label className="hv-field">
            <span className="hv-field__label">Source repo</span>
            <input
              id="settings-source-repo"
              type="text"
              className="hv-input"
              autoComplete="off"
              aria-label="Source repo"
              aria-describedby="settings-source-repo-hint"
              placeholder="Detected automatically"
              value={sourceRepo}
              onChange={(e) => setSourceRepo(e.target.value)}
            />
          </label>
          <Button
            id="settings-source-repo-browse"
            label="Browse…"
            onClick={browseSourceRepo}
          />
        </div>
        <p id="settings-source-repo-hint" className="settings-hint">
          {sourceRepoHint}
        </p>
        <div className="settings-field">
          <Button
            id="settings-update-action"
            label={updateBtn.label}
            hidden={!updateBtn.label}
            disabled={updateBtn.disabled || updateBusy}
            onClick={runUpdate}
            extra={{
              'data-action': updateBtn.action,
              'data-version': updateInfo?.latest || '',
            }}
          />
          <span
            id="settings-update-status"
            className="settings-hint"
            role="status"
          >
            {updateBtn.status}
          </span>
        </div>
      </Panel>

      {/* Outside the panels on purpose. This is the slot for EVERY error
          the dialog raises, and half of them come from the Updates
          section (a rejected SaveUpdateSettings, a failed PickDirectory —
          test/dom/settings-updates.test.tsx). Inside the agents panel it
          would render invisibly whenever another tab is active. Being
          outside the scrolling region is also why it no longer needs a
          scrollIntoView to be seen. */}
      <p
        id="settings-error"
        role="alert"
        className={
          error
            ? 'hv-field-error settings-error'
            : 'hv-field-error settings-error hidden'
        }
      >
        {error}
      </p>
    </ModalShell>
  );
}

// A hidden panel is `display: none` (settings.css), which is what keeps
// its controls out of the Tab order while its React state stays alive.
// `role="tabpanel"` is not tabbable itself — every panel here contains
// its own focusable controls, so the pattern's "make the panel tabbable
// when it has none" case does not apply.
function Panel({
  tab,
  active,
  children,
}: {
  tab: TabId;
  active: TabId;
  children: ReactNode;
}): ReactNode {
  return (
    <section
      id={`settings-panel-${tab}`}
      className={tab === active ? 'settings-panel' : 'settings-panel hidden'}
      role="tabpanel"
      aria-labelledby={`settings-tab-${tab}`}
      hidden={tab !== active}
    >
      {children}
    </section>
  );
}

// Consecutive presets sharing a group land in one <optgroup>, per-run
// rather than per-name so the array order is the rendered order.
function groupPresets(
  presets: typeof PRESETS,
): { group: string | null; options: typeof PRESETS }[] {
  const runs: { group: string | null; options: (typeof PRESETS)[number][] }[] =
    [];
  for (const p of presets) {
    const last = runs[runs.length - 1];
    if (last && last.group === (p.group ?? null)) last.options.push(p);
    else runs.push({ group: p.group ?? null, options: [p] });
  }
  return runs;
}

// The System pair pickers offer everything the main picker does except
// System itself — a half that said "follow the OS" would resolve back
// into the pair.
const STAMPABLE_PRESETS = PRESETS.filter((p) => p.id !== 'system');

function PresetOptions({ presets }: { presets: typeof PRESETS }) {
  return groupPresets(presets).map((g) =>
    g.group ? (
      <optgroup key={g.group} label={g.group}>
        {g.options.map((p) => (
          <option key={p.id} value={p.id}>
            {p.label}
          </option>
        ))}
      </optgroup>
    ) : (
      g.options.map((p) => (
        <option key={p.id} value={p.id}>
          {p.label}
        </option>
      ))
    ),
  );
}
