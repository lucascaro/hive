// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// The single React root's tree. Phase 6 of the React rewrite replaced
// the fifteen island roots the composition root used to mount with
// this one component.
//
// Every region is a portal into the element index.html already owns,
// rather than markup this tree emits, and that is deliberate:
//
//   1. #terms must not be React's. Its children are SessionTerm hosts —
//      each holding an xterm, a WebGL slot (8 process-wide) and a live
//      PTY attachment — and unmount/remount of a mounted terminal is the
//      bug the whole migration exists to avoid (master plan, Invariant
//      5). A tree that emitted #app's children would have to emit #terms
//      among them.
//   2. #boot-state's card is painted from index.html before any module
//      script runs, because a cold daemon can take seconds and a black
//      pane reads as a broken app. A tree that owned #app would blank
//      and rebuild that card at mount, one frame of flash.
//   3. Every id, grid-row placement and aria attribute in index.html
//      survives untouched, which is what keeps the 30 Playwright specs
//      passing unmodified (Invariant 1).
//
// What the single root buys over the islands it replaces: one
// reconciler and one commit, so every region lands in the same frame
// and in this file's order, instead of fifteen commits whose relative
// timing had to be reasoned about (the version footer's subscription
// used to have to be mounted ahead of the modals to win a race with the
// control handshake — with one commit there is no gap to lose).
//
// The containers' own classes (.hidden, .error, .mismatch) are still
// applied by each component's layout effect: they sit on the portal
// target, outside this tree.
import { ActivityPanelHost } from './activity/ActivityPanelHost.js';
import { createPortal } from 'react-dom';
import { PendingPrompt } from './PendingPrompt.js';
import { PluginBanner, PluginSurfaces } from './PluginSurfaces.js';
import type { ReactNode } from 'react';
import { ArchivedSection } from './ArchivedSection.js';
import { mustEl } from '../app/el.js';
import { confirmAndDeleteProject } from '../app/actions.js';
import { refocusActiveTerm, setFocusedTile } from '../app/focus.js';
import {
  minimizeProject,
  minimizeSession,
  restoreProject,
  restoreSession,
  selectSession,
  toggleGridSelection,
  switchToProject,
} from '../app/view.js';
import { Banners } from './Banners.js';
import { BootState } from './BootState.js';
import { EmptyState } from './EmptyState.js';
import { GridView } from './GridView.js';
import { TileChromeHost } from './TileChrome.js';
import { MinimizedTray } from './MinimizedTray.js';
import {
  Sidebar,
  SidebarHeaderControls,
  type SidebarProps,
} from './Sidebar.js';
import { StatusBar } from './StatusBar.js';
import { VersionFooter } from './VersionFooter.js';
import { ChoiceDialog } from './modals/ChoiceDialog.js';
import { CommandPalette } from './modals/CommandPalette.js';
import { Help } from './modals/Help.js';
import { HelpOverlay } from './modals/HelpOverlay.js';
import { IdeaInbox } from './modals/IdeaInbox.js';
import { QuickIdea } from './modals/QuickIdea.js';
import { ArchivedSessions } from './modals/ArchivedSessions.js';
import { MessageSession } from './modals/MessageSession.js';
import { Launcher } from './modals/Launcher.js';
import { ProjectEditor } from './modals/ProjectEditor.js';
import { Settings } from './modals/Settings.js';
import { Worktrees } from './modals/Worktrees.js';
import { Workflows } from './modals/Workflows.js';
import { WhatsNew } from './modals/WhatsNew.js';
import { BuildLog } from './modals/BuildLog.js';

// Built once, at module scope, not per render: SessionItem memoises on
// this object's identity, so a fresh bag each render would defeat the
// memo that is where the phase's performance goal is collected.
const sidebarCallbacks: Omit<SidebarProps, 'trayEl'> = {
  selectSession,
  toggleGridSelection,
  switchToProject,
  minimizeProject,
  restoreProject,
  minimizeSession,
  restoreSession,
  confirmAndDeleteProject,
  refocusActiveTerm,
};

export function App(): ReactNode {
  // getElementById per render rather than a module-scope lookup: a
  // module-scope handle would pin whichever document was loaded when this
  // module was first imported, which the dom tests (each of which builds
  // its own markup) would get wrong. The lookups are cheap and return the
  // same node, so the `root` props stay referentially stable.
  //
  // mustEl, not pageEl: pageEl is a cast that yields null for a missing id,
  // and createPortal(node, null) throws — which, with one root, takes the
  // whole tree down instead of the one island that used to be skipped.
  // Failing here names the id that went missing.
  const projects = mustEl('projects');
  const status = mustEl('status');
  const bootState = mustEl('boot-state');
  const emptyState = mustEl('empty-state');
  const minimizedTray = mustEl('minimized-tray');
  const sidebarHints = mustEl('sidebar-hints');
  const launcher = mustEl('launcher');
  const settings = mustEl('settings');
  const worktrees = mustEl('worktrees');
  const workflows = mustEl('workflows');
  const projectEditor = mustEl('project-editor');
  const helpOverlay = mustEl('help-overlay');
  const helpModal = mustEl('help-modal');
  const quickIdea = mustEl('quick-idea');
  const messageSession = mustEl('message-session');
  const archivedSessions = mustEl('archived-sessions');
  const ideaInbox = mustEl('idea-inbox');
  const choiceDialog = mustEl('choice-dialog');
  const commandPalette = mustEl('command-palette');
  const whatsNew = mustEl('whats-new');
  const buildLog = mustEl('build-log');

  return (
    <>
      {createPortal(
        <Sidebar {...sidebarCallbacks} trayEl={mustEl('minimized-projects')} />,
        projects,
      )}
      {createPortal(<ArchivedSection />, mustEl('archived-sessions-sidebar'))}
      {/* The sidebar header's three icon controls. Portals of its own
          rather than props of the tree above: they land in index.html's
          <header>, a sibling of #projects. Renders null when there is no
          header, which is how the dom-test scaffolds get away with
          omitting it. */}
      <SidebarHeaderControls />
      {/* Renders nothing. Its whole job is a layout effect against
          app/grid-layout.ts when the view, active tile or grid scope
          moves — which is why it needs no portal at all. */}
      <GridView />
      {/* One portal per live terminal tile, into hosts app/session-term.ts
          owns. Renders no layout of its own — see TileChrome.tsx. */}
      <TileChromeHost />
      {/* The inspector panel beside the terminal (spec 416). */}
      <ActivityPanelHost />
      {/* #banners is `display: contents` (layout.css), so the three
          banners stay direct children of the #app grid and keep their
          row placement. */}
      {createPortal(<Banners />, mustEl('banners'))}
      {/* Into #banners too: it is `display: contents` and is the
          full-width notice slot above the grid, which is exactly what
          this is. App's other children are portals, so a bare element
          here would have no layout host at all. */}
      {/* A UI plugin's session banner (spec 471). Before PendingPrompt:
          plugin-surfaces.css stacks that bar above this one with a
          sibling selector. */}
      {createPortal(<PluginBanner />, mustEl('banners'))}
      {createPortal(<PendingPrompt />, mustEl('banners'))}
      {createPortal(<StatusBar root={status} />, status)}
      {createPortal(<BootState root={bootState} />, bootState)}
      {createPortal(<EmptyState root={emptyState} />, emptyState)}
      {createPortal(
        <MinimizedTray root={minimizedTray} restoreSession={restoreSession} />,
        minimizedTray,
      )}
      {/* Sidebar footer: hive/hived version + build. Takes its own
          "daemon:stale" subscription, live from this commit. */}
      {createPortal(<VersionFooter root={sidebarHints} />, sidebarHints)}
      {/* The modals. Each stays mounted on the root its region owns; the
          store decides whether anything renders inside, and the
          component toggles the root's `hidden` class. */}
      {createPortal(
        <Launcher root={launcher} setFocusedTile={setFocusedTile} />,
        launcher,
      )}
      {createPortal(<Settings root={settings} />, settings)}
      {createPortal(<Worktrees root={worktrees} />, worktrees)}
      {createPortal(<Workflows root={workflows} />, workflows)}
      {createPortal(<ProjectEditor root={projectEditor} />, projectEditor)}
      {createPortal(<HelpOverlay root={helpOverlay} />, helpOverlay)}
      {createPortal(<Help root={helpModal} />, helpModal)}
      {createPortal(<QuickIdea root={quickIdea} />, quickIdea)}
      {createPortal(<MessageSession root={messageSession} />, messageSession)}
      {createPortal(
        <ArchivedSessions root={archivedSessions} />,
        archivedSessions,
      )}
      {createPortal(<IdeaInbox root={ideaInbox} />, ideaInbox)}
      {createPortal(<ChoiceDialog root={choiceDialog} />, choiceDialog)}
      {createPortal(<CommandPalette root={commandPalette} />, commandPalette)}
      {createPortal(<WhatsNew root={whatsNew} />, whatsNew)}
      {createPortal(<BuildLog root={buildLog} />, buildLog)}
      {/* UI plugins' session view (modal + side panel), spec 471. Each
          portals itself into its own host. */}
      <PluginSurfaces />
    </>
  );
}
