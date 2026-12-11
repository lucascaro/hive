// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// ---------- Workflows (spec 530) ----------
//
// One blocking `xl` modal for a project's workflows: the list, the trust
// view, review-and-start, and a run. The engine is the `workflows` plugin;
// everything is a request over PLUGIN_MESSAGE (app/workflows.ts). Every
// string that came from a workflow file, an agent or the engine renders as
// React text through lib/workflow-text.ts, never as markup.
//
// The trust view is a view in this modal, not a stacked dialog: its
// y/n/Esc keys live in the `workflow-trust` key scope, which is active
// only while this view is up (no text input is on screen then). Enter is
// native: it activates the focused button, and focus starts on Cancel.

import {
  type FormEvent,
  type ReactNode,
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from 'react';
import { useShortcutLabel } from '../../app/bindings.js';
import { openChoiceDialog } from '../../app/modals/choice-dialog.js';
import { ListAgents } from '../../bridge.js';
import {
  START_TIMEOUT_MS,
  WorkflowError,
  closeWorkflows,
  loadRunState,
  rememberRuns,
  request,
  selectNode,
  setTrustConfirm,
  startWorkflowsPlugin,
  workflowsBack,
} from '../../app/workflows.js';
import type { PluginInfo } from '../../app/state.js';
import { describe, initialRaw, toValue } from '../../lib/schema-form.js';
import { displayRunState, waitingKeys } from '../../lib/workflow-overlay.js';
import {
  ago,
  formatBytes,
  plainText,
  showControls,
} from '../../lib/workflow-text.js';
import { isWindows } from '../../lib/platform.js';
import {
  type AgentChoice,
  type PickableAgent,
  type Split,
  agentChoices,
  blockedOnWindows,
  splitCommand,
  startProblems,
} from '../../lib/workflow-start.js';
import type {
  BundledWorkflow,
  RunSummary,
  TrustDescribe,
  WorkflowsList,
} from '../../lib/workflow-types.js';
import { useAppStore } from '../../store/store.js';
import {
  type StartForm,
  dropDraft,
  dropStartForm,
  setDraft,
  setStartForm,
  setView,
  startDraftId,
  useWorkflows,
  workflowsStore,
} from '../../store/workflows.js';
import { Button } from '../Button.js';
import { Kbd } from '../Kbd.js';
import { NodeDetail } from '../workflows/NodeDetail.js';
import { SchemaForm } from '../workflows/SchemaForm.js';
import { StateMark } from '../workflows/StateMark.js';
import { WorkflowGraph } from '../workflows/WorkflowGraph.js';
import { ModalShell, type ModalHint } from './ModalShell.js';

export function Workflows({ root }: { root: HTMLElement | null }): ReactNode {
  const entry = useAppStore((s) => s.modals.find((m) => m.id === 'workflows'));
  // #workflows sits outside React's tree: its open/closed class is applied
  // here as a layout effect so every keyboard gate sees it in the frame
  // the panel first paints (Worktrees.tsx does the same).
  useLayoutEffect(() => {
    root?.classList.toggle('hidden', !entry);
  }, [root, entry]);
  if (entry?.id !== 'workflows' || !root) return null;
  return (
    <WorkflowsPanel
      key={entry.seq}
      root={root}
      projectId={entry.projectId}
      projectName={entry.projectName}
    />
  );
}

const CRUMB: Record<string, string> = {
  trust: 'Trust',
  review: 'Review',
  run: 'Run',
};

function WorkflowsPanel({
  root,
  projectId,
  projectName,
}: {
  root: HTMLElement;
  projectId: string;
  projectName: string;
}): ReactNode {
  const view = useWorkflows((s) => s.view);
  const plugin = useAppStore((s) =>
    s.plugins.find((p) => p.id === 'workflows'),
  );
  const hint = useShortcutLabel('workflows');
  const running = !!plugin && plugin.enabled && plugin.status === 'running';

  // Focus lands on the close button, as in every other dialog; the trust
  // view moves it to Cancel itself.
  useEffect(() => {
    document.getElementById('workflows-close')?.focus();
  }, []);

  // patterns.md > Keyboard hints: `[...]` for symbols, `(...)` for letters.
  const hints: ModalHint[] =
    running && view === 'trust'
      ? [
          { keys: '(y)', label: 'trust' },
          { keys: '(n)/[esc]', label: 'cancel' },
        ]
      : running && view !== 'list'
        ? [{ keys: '[esc]', label: 'back' }]
        : [{ keys: '[esc]', label: 'close' }];

  return (
    <ModalShell
      id="workflows"
      root={root}
      title="Workflows"
      titleSuffix={
        <>
          <span id="workflows-project">
            {projectName ? ` · ${projectName}` : ''}
            {running && CRUMB[view] ? ` › ${CRUMB[view]}` : ''}
          </span>
          {hint ? <Kbd>{hint}</Kbd> : null}
        </>
      }
      size="xl"
      onClose={closeWorkflows}
      onEscape={workflowsBack}
      hints={hints}
    >
      {!running ? (
        <PluginGate plugin={plugin} />
      ) : view === 'trust' ? (
        <TrustView projectId={projectId} />
      ) : view === 'review' ? (
        <ReviewView projectId={projectId} />
      ) : view === 'run' ? (
        <RunView />
      ) : (
        <ListView projectId={projectId} />
      )}
    </ModalShell>
  );
}

// ---------- plugin gate ----------

function PluginGate({ plugin }: { plugin: PluginInfo | undefined }): ReactNode {
  if (!plugin) {
    return (
      <Notice title="This Hive has no workflow engine.">
        Update Hive to use workflows.
      </Notice>
    );
  }
  if (plugin.status === 'refused') {
    return (
      <Notice
        title="The workflow engine cannot start."
        action={<Button label="Restart" onClick={startWorkflowsPlugin} />}
      >
        {plainText(plugin.status_detail ?? 'It refused to start.')}
      </Notice>
    );
  }
  if (plugin.status === 'failed' || plugin.status === 'crashed') {
    return (
      <Notice
        title="The workflow engine stopped."
        action={<Button label="Restart" onClick={startWorkflowsPlugin} />}
      >
        {plainText(plugin.status_detail ?? '')}
      </Notice>
    );
  }
  if (!plugin.enabled) {
    return (
      <Notice
        title="Workflows are off."
        action={
          <Button
            label="Turn on"
            kind="primary"
            onClick={startWorkflowsPlugin}
          />
        }
      >
        Workflows run agents on your project, one step at a time, with the
        agents and check command you choose.
      </Notice>
    );
  }
  return (
    <div className="hv-wf-center">
      <span className="phase-spinner" />
      <p>Starting the workflow engine...</p>
    </div>
  );
}

function Notice({
  title,
  children,
  action,
}: {
  title: string;
  children?: ReactNode;
  action?: ReactNode;
}): ReactNode {
  return (
    <div className="hv-wf-notice" role="status">
      <p className="hv-wf-notice__title">{title}</p>
      {children ? <p className="hv-wf-notice__body">{children}</p> : null}
      {action ?? null}
    </div>
  );
}

function ErrorLine({ error }: { error: unknown }): ReactNode {
  const msg = error instanceof Error ? error.message : String(error);
  return (
    <p className="hv-wf-error" role="alert">
      {plainText(msg)}
    </p>
  );
}

// ---------- list ----------

function ListView({ projectId }: { projectId: string }): ReactNode {
  const [list, setList] = useState<WorkflowsList | null>(null);
  const [runs, setRuns] = useState<RunSummary[]>([]);
  const [error, setError] = useState<unknown>(null);
  const [tick, setTick] = useState(0);

  useEffect(() => {
    void tick; // a Refresh re-runs the load
    let live = true;
    setError(null);
    request<WorkflowsList>('workflows.list')
      .then((l) => live && setList(l))
      .catch((e: unknown) => live && setError(e));
    request<{ runs: RunSummary[] }>('runs.list', {
      project_id: projectId,
      limit: 20,
    })
      .then((r) => {
        rememberRuns(r.runs);
        if (live) setRuns(r.runs);
      })
      .catch(() => {
        /* the recent-runs list is a convenience; workflows.list reports */
      });
    return () => {
      live = false;
    };
  }, [projectId, tick]);

  return (
    <div className="hv-wf-list">
      <div className="hv-wf-list__head">
        <h5 className="hv-wf-section">Start a workflow</h5>
        <Button label="Refresh" onClick={() => setTick(tick + 1)} />
      </div>
      {error ? <ErrorLine error={error} /> : null}
      {!list && !error ? (
        <div className="hv-wf-center">
          <span className="phase-spinner" />
        </div>
      ) : null}
      {list ? (
        <ul className="hv-wf-files" aria-label="Workflows">
          {list.workflows.length === 0 ? (
            <li className="hv-wf-muted">No workflows are available.</li>
          ) : null}
          {list.workflows.map((w) => {
            const blocked = unsupportedHere(w);
            return (
              <li key={w.id}>
                <button
                  type="button"
                  className="hv-wf-row"
                  disabled={blocked}
                  data-workflow={w.id}
                  onClick={() => setView('review', { file: w.id })}
                >
                  <span className="hv-wf-row__main">{plainText(w.title)}</span>
                  <span className="hv-wf-row__sub">
                    {blocked ? CHECK_ON_WINDOWS : plainText(w.description)}
                  </span>
                </button>
              </li>
            );
          })}
        </ul>
      ) : null}
      <h5 className="hv-wf-section">Recent runs</h5>
      {runs.length === 0 ? (
        <p className="hv-wf-muted">No runs yet.</p>
      ) : (
        <ul className="hv-wf-files" aria-label="Recent runs">
          {runs.map((r) => (
            <li key={r.run_id}>
              <button
                type="button"
                className="hv-wf-row"
                data-run-id={r.run_id}
                onClick={() => {
                  void loadRunState(r.run_id);
                  setView('run', { runId: r.run_id, selectedKey: null });
                }}
              >
                <StateMark state={r.state} />
                <span className="hv-wf-row__main">{plainText(r.workflow)}</span>
                <span className="hv-wf-row__sub">
                  {ago(r.created_at)}
                  {r.source_changed ? ' (source changed)' : ''}
                </span>
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

const CHECK_ON_WINDOWS =
  'Needs a check step, which is not supported on Windows yet.';

/** The engine refuses it too; the list says so up front. */
const unsupportedHere = (w: BundledWorkflow): boolean =>
  blockedOnWindows(w, isWindows);

// ---------- trust ----------

type TrustLoad =
  | { status: 'loading' }
  | { status: 'ready'; d: TrustDescribe }
  | { status: 'error'; code: string; message: string };

function TrustView({ projectId }: { projectId: string }): ReactNode {
  const file = useWorkflows((s) => s.file);
  const [load, setLoad] = useState<TrustLoad>({ status: 'loading' });
  const [notice, setNotice] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [tick, setTick] = useState(0);

  useEffect(() => {
    void tick; // a changed-files answer re-describes
    let live = true;
    setLoad({ status: 'loading' });
    request<TrustDescribe>('workflow.trust.describe', { project_id: projectId })
      .then((d) => live && setLoad({ status: 'ready', d }))
      .catch((e: unknown) => {
        if (!live) return;
        setLoad({
          status: 'error',
          code: e instanceof WorkflowError ? e.code : 'error',
          message: e instanceof Error ? e.message : String(e),
        });
      });
    return () => {
      live = false;
    };
  }, [projectId, tick]);

  // Focus starts on Cancel: Enter must never trust by reflex.
  useEffect(() => {
    document.getElementById('workflow-trust-cancel')?.focus();
  }, []);

  const hash = load.status === 'ready' ? load.d.hash : '';
  // A reply that lands after the view closed (or the modal reopened on
  // another project) must not navigate the new one.
  const alive = useRef(true);
  useEffect(
    () => () => {
      alive.current = false;
    },
    [],
  );
  const confirm = useCallback(() => {
    if (!hash || busy) return;
    setBusy(true);
    request('workflow.trust.confirm', { project_id: projectId, hash })
      .then(() => {
        if (!alive.current) return;
        if (file) setView('review', { file });
        else setView('list', { file: null });
      })
      .catch((e: unknown) => {
        if (!alive.current) return;
        if (e instanceof WorkflowError && e.code === 'changed') {
          setNotice(
            'The files changed while you were reading. Review them again.',
          );
          setTick((t) => t + 1);
        } else {
          setLoad({
            status: 'error',
            code: e instanceof WorkflowError ? e.code : 'error',
            message: e instanceof Error ? e.message : String(e),
          });
        }
      })
      .finally(() => setBusy(false));
  }, [hash, busy, projectId, file]);

  // The `y` key (scope workflow-trust) reaches confirm through here.
  useEffect(() => {
    setTrustConfirm(load.status === 'ready' ? confirm : null);
    return () => setTrustConfirm(null);
  }, [load.status, confirm]);

  return (
    <div className="hv-wf-trust">
      {load.status === 'loading' ? (
        <div className="hv-wf-center">
          <span className="phase-spinner" />
        </div>
      ) : null}
      {notice ? (
        <p className="hv-wf-error" role="alert">
          {notice}
        </p>
      ) : null}
      {load.status === 'error' ? (
        <p className="hv-wf-error" role="alert">
          {trustProblem(load.code, load.message)}
        </p>
      ) : null}
      {load.status === 'ready' ? (
        <>
          <p className="hv-wf-trust__q">
            Trust the workflows in <code>{showControls(load.d.folder)}</code>?
          </p>
          <p className="hv-wf-muted">
            Contents <code>{load.d.hash.slice(0, 12)}</code>
          </p>
          <ul className="hv-wf-trust__files" aria-label="Files">
            {load.d.files.map((f) => (
              <li key={f.path}>
                <span>{showControls(f.path)}</span>
                <span className="hv-wf-muted">{formatBytes(f.bytes)}</span>
              </li>
            ))}
          </ul>
          <p>
            Building a workflow runs these files as you, inside Node's
            permission sandbox. The sandbox is defence in depth, not a security
            boundary. Hive asks again whenever any file here changes. Nothing
            has been built yet.
          </p>
        </>
      ) : null}
      <div className="hv-wf-actions">
        <Button
          id="workflow-trust-cancel"
          label="Cancel"
          onClick={workflowsBack}
        />
        {load.status === 'ready' ? (
          <Button
            id="workflow-trust-confirm"
            label="Trust and continue"
            kind="danger"
            disabled={busy}
            onClick={confirm}
          />
        ) : null}
      </div>
    </div>
  );
}

function trustProblem(code: string, message: string): string {
  switch (code) {
    case 'symlink':
      return 'A file in the workflows folder is a symbolic link. Hive will not trust folders that contain one.';
    case 'too_large':
      return 'The workflows folder is too large to review here.';
    case 'missing':
      return 'There is no workflows folder in this project.';
    default:
      return plainText(message);
  }
}

// ---------- review & start ----------

const NO_FORM: StartForm = { agents: {}, check: '' };

function ReviewView({ projectId }: { projectId: string }): ReactNode {
  const id = useWorkflows((s) => s.file) ?? '';
  const [list, setList] = useState<WorkflowsList | null>(null);
  const [agents, setAgents] = useState<PickableAgent[] | null>(null);
  const [loadError, setLoadError] = useState<unknown>(null);
  const [problem, setProblem] = useState<string | null>(null);
  const [starting, setStarting] = useState(false);
  const alive = useRef(true);
  useEffect(
    () => () => {
      alive.current = false;
    },
    [],
  );

  useEffect(() => {
    let live = true;
    request<WorkflowsList>('workflows.list')
      .then((l) => live && setList(l))
      .catch((e: unknown) => live && setLoadError(e));
    ListAgents()
      .then((a) => live && setAgents(a as unknown as PickableAgent[]))
      .catch((e: unknown) => live && setLoadError(e));
    return () => {
      live = false;
    };
  }, []);

  const w = list?.workflows.find((x) => x.id === id);
  const draftId = startDraftId(projectId, id);
  const draft = useWorkflows((s) => s.drafts[draftId]);
  const form = useWorkflows((s) => s.startForms[draftId]) ?? NO_FORM;
  const choices = agents ? agentChoices(agents) : [];
  const problems = w
    ? startProblems({
        roles: w.roles,
        picks: form.agents,
        choices,
        hasCheck: w.has_check,
        check: form.check,
      })
    : [];

  const start = (ev: FormEvent) => {
    ev.preventDefault();
    if (!w) return;
    const { value, errors } = toValue(
      w.input_schema,
      draft ?? initialRaw(describe(w.input_schema)),
    );
    const all = [...problems, ...errors];
    if (all.length) {
      setProblem(all.join('\n'));
      return;
    }
    const cmd = w.has_check ? splitCommand(form.check) : null;
    setProblem(null);
    setStarting(true);
    request<{ run_id: string }>(
      'run.start',
      {
        project_id: projectId,
        workflow: w.id,
        input: value,
        agents: form.agents,
        ...(cmd && 'argv' in cmd ? { check: cmd.argv } : {}),
      },
      { timeoutMs: START_TIMEOUT_MS },
    )
      .then((r) => {
        // Clear what was submitted, not edits made since (the modal may have
        // been reopened on the same workflow while the engine answered).
        const now = workflowsStore.getState();
        if (now.startForms[draftId] === form) dropStartForm(draftId);
        if (now.drafts[draftId] === draft) dropDraft(draftId);
        if (!alive.current) return;
        void loadRunState(r.run_id);
        setView('run', { runId: r.run_id, selectedKey: null });
      })
      .catch((e: unknown) => {
        setProblem(e instanceof Error ? e.message : String(e));
      })
      .finally(() => setStarting(false));
  };

  if (loadError) return <ErrorLine error={loadError} />;
  if (!list || !agents) {
    return (
      <div className="hv-wf-center">
        <span className="phase-spinner" />
      </div>
    );
  }
  if (!w) {
    return <p className="hv-wf-muted">That workflow is not available.</p>;
  }
  const blocked = unsupportedHere(w);
  const cmd = w.has_check ? splitCommand(form.check) : null;
  return (
    <form
      className="hv-wf-review"
      onSubmit={start}
      aria-label="Review and start"
    >
      <div className="hv-wf-review__graph">
        <h4 className="hv-wf-section">{plainText(w.title)}</h4>
        <p className="hv-wf-muted">{plainText(w.description)}</p>
        <WorkflowGraph ir={w.ir} />
      </div>
      <div className="hv-wf-review__form">
        <h5 className="hv-wf-section">Input</h5>
        <SchemaForm
          schema={w.input_schema}
          value={draft}
          onChange={(v) => setDraft(draftId, v)}
        />
        <h5 className="hv-wf-section">Agents</h5>
        {w.roles.map((r) => (
          <RolePicker
            key={r.id}
            role={r}
            choices={choices}
            value={form.agents[r.id] ?? ''}
            onChange={(a) =>
              setStartForm(draftId, {
                ...form,
                agents: { ...form.agents, [r.id]: a },
              })
            }
          />
        ))}
        {w.has_check ? (
          <CheckField
            value={form.check}
            parsed={cmd}
            onChange={(c) => setStartForm(draftId, { ...form, check: c })}
          />
        ) : null}
        {blocked ? (
          <p className="hv-wf-error" role="alert">
            {CHECK_ON_WINDOWS}
          </p>
        ) : null}
        {problem ? (
          <p className="hv-wf-error" role="alert">
            {plainText(problem)}
          </p>
        ) : null}
        <div className="hv-wf-actions">
          <button
            type="submit"
            className="hv-button"
            data-kind="primary"
            disabled={starting || blocked}
          >
            <span className="hv-button__label">Start run</span>
          </button>
        </div>
      </div>
    </form>
  );
}

function RolePicker({
  role,
  choices,
  value,
  onChange,
}: {
  role: { id: string; writes: boolean };
  choices: AgentChoice[];
  value: string;
  onChange: (agent: string) => void;
}): ReactNode {
  const id = useId();
  return (
    <div className="hv-field">
      <label className="hv-field__label" htmlFor={id}>
        {plainText(role.id)} *
      </label>
      <select
        id={id}
        className="hv-input"
        value={value}
        onChange={(e) => onChange(e.target.value)}
      >
        <option value="">-</option>
        {choices.map((c) => (
          <option key={c.id} value={c.id} disabled={!!c.disabled}>
            {plainText(c.label)}
            {c.disabled ? ` (${plainText(c.disabled)})` : ''}
          </option>
        ))}
      </select>
      <span className="hv-field__hint">
        {role.writes
          ? 'Edits files in its own worktree, up to the permission level you allow this agent in Settings.'
          : 'Starts in the agent’s least permissive mode; not every agent enforces one.'}
      </span>
    </div>
  );
}

function CheckField({
  value,
  parsed,
  onChange,
}: {
  value: string;
  parsed: Split | null;
  onChange: (v: string) => void;
}): ReactNode {
  const id = useId();
  return (
    <div className="hv-field">
      <label className="hv-field__label" htmlFor={id}>
        Check command *
      </label>
      <input
        id={id}
        className="hv-input hv-input--mono"
        type="text"
        value={value}
        spellCheck={false}
        autoComplete="off"
        onChange={(e) => onChange(e.target.value)}
      />
      <span className="hv-field__hint">
        Runs in the finished worktree, with no shell: <code>$VAR</code>,{' '}
        <code>|</code> and <code>&amp;&amp;</code> are passed as plain text.
      </span>
      {parsed && 'argv' in parsed ? (
        <p className="hv-wf-argv">
          <span className="hv-wf-muted">Will run exactly:</span>
          {parsed.argv.map((a, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: the argv is a positional list that can repeat a word
            <code key={i} className="hv-wf-arg">
              {showControls(a)}
            </code>
          ))}
        </p>
      ) : null}
    </div>
  );
}

// ---------- run ----------

function RunView(): ReactNode {
  const runId = useWorkflows((s) => s.runId);
  const run = useWorkflows((s) => s.run);
  const selectedKey = useWorkflows((s) => s.selectedKey);
  // A refused cancel or retry (`recovering`, a catalog refusal) would
  // otherwise do nothing visible.
  const [actionError, setActionError] = useState<unknown>(null);

  useEffect(() => {
    if (runId && run?.runId !== runId) void loadRunState(runId);
    setActionError(null);
  }, [runId, run?.runId]);

  // A run that opens on a wait shows the node that is waiting.
  const waiting =
    run?.status === 'ready' ? (waitingKeys(run.overlay)[0] ?? null) : null;
  useEffect(() => {
    if (waiting && !selectedKey) selectNode(waiting);
  }, [waiting, selectedKey]);

  if (!runId || !run || run.runId !== runId || run.status === 'loading') {
    return (
      <div className="hv-wf-center">
        <span className="phase-spinner" />
        <p>Loading the run...</p>
      </div>
    );
  }
  if (run.status === 'error' || !run.detail || !run.ir) {
    return (
      <div className="hv-wf-notice">
        <ErrorLine error={run.error ?? 'Could not load the run.'} />
        <Button label="Try again" onClick={() => void loadRunState(runId)} />
      </div>
    );
  }
  const { detail, ir, overlay } = run;
  const state = displayRunState(overlay) ?? detail.state;
  const active = state === 'running' || state === 'waiting';

  const cancel = async () => {
    const choice = await openChoiceDialog({
      title: 'Cancel this run?',
      detail: plainText(detail.workflow),
      note: 'Running agents are stopped. Worktrees with changes are kept.',
      choices: [
        { label: 'Keep running', value: 'keep' },
        { label: 'Cancel run', value: 'cancel', danger: true },
      ],
      // The user asked for this, so Enter answers it (AGENTS.md, Feedback
      // on Action); Retry undoes it.
      defaultValue: 'cancel',
    });
    if (choice === 'cancel') {
      setActionError(null);
      request('run.cancel', { run_id: runId }).catch(setActionError);
    }
  };

  return (
    <div className="hv-wf-run">
      <header className="hv-wf-run__head">
        <StateMark state={state} />
        <span className="hv-wf-run__name">{plainText(detail.workflow)}</span>
        <span className="hv-wf-muted">started {ago(detail.created_at)}</span>
        {detail.source_changed ? (
          <span className="hv-wf-chip" data-trust="changed">
            source changed since this run started
          </span>
        ) : null}
        <span className="hv-wf-run__spacer" />
        {active ? <Button label="Cancel run" onClick={cancel} /> : null}
        {state === 'failed' || state === 'cancelled' ? (
          <Button
            label="Retry"
            onClick={() => {
              setActionError(null);
              request('run.retry', { run_id: runId }).catch(setActionError);
            }}
          />
        ) : null}
      </header>
      {detail.error ? (
        <p className="hv-wf-error" role="alert">
          {plainText(detail.error)}
        </p>
      ) : null}
      {actionError ? <ErrorLine error={actionError} /> : null}
      {detail.kept_worktrees?.length ? (
        <p className="hv-wf-muted">
          Kept worktrees with changes:{' '}
          {detail.kept_worktrees.map((w) => showControls(w)).join(', ')}
          {detail.kept_worktrees_total &&
          detail.kept_worktrees_total > detail.kept_worktrees.length
            ? ` and ${detail.kept_worktrees_total - detail.kept_worktrees.length} more`
            : ''}
        </p>
      ) : null}
      <div className="hv-wf-run__body">
        <div className="hv-wf-run__graph">
          <WorkflowGraph
            ir={ir}
            overlay={overlay}
            selectedKey={selectedKey}
            onSelect={selectNode}
          />
        </div>
        <div className="hv-wf-run__detail">
          {selectedKey ? (
            <NodeDetail
              key={`${runId}:${selectedKey}`}
              runId={runId}
              nodeKey={selectedKey}
              ir={ir}
              overlay={overlay}
            />
          ) : (
            <p className="hv-wf-muted">Select a node to see its details.</p>
          )}
        </div>
      </div>
    </div>
  );
}
