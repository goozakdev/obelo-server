import { useCallback, useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { apiClient } from "../api/client";
import { errorMessage } from "../screens/errorMessage";
import type {
  MetadataProvider,
  MetadataProvidersView,
  UpdateMetadataProvidersInput,
} from "../api/types";
import EnrichmentConsentControl from "./EnrichmentConsentControl";
import ProviderConfigDialog from "./ProviderConfigDialog";

// The Metadata Providers admin screen (metadata-providers redesign). Behind
// RequireAdmin (App.tsx) and still server-enforced (the /settings API is Admin
// scope regardless of the client gate). An Admin sees every external metadata
// source the server knows about, grouped by the media kind it serves (Video,
// Music). Within a group the authoritative source is pinned to the top and
// labeled; the rest follow. Each source is a compact row with:
//   - an Enabled checkbox that persists IMMEDIATELY (save-per-action), and
//   - an Edit icon that opens a per-provider configuration dialog (API key,
//     base-URL overrides, Test connection) which saves just that provider.
// The stored API key is never shown — only a "configured"/"not set" indicator.
// Saving takes effect at runtime with no restart (the server rebuilds + hot-swaps
// the active provider).
//
// Server-wide knobs that are NOT per-provider — the metadata language and the
// enrichment-behavior trio — keep their own explicit "Save settings" button at
// the bottom, since a number field shouldn't persist mid-typing.

// The coarse kind groups, in display order (video first).
const KIND_GROUPS: { kind: string; label: string }[] = [
  { kind: "video", label: "Video" },
  { kind: "music", label: "Music" },
];

/** Local edits for the server-wide settings block (the only draft the screen
 * still holds; per-provider edits live in the config dialog — including the
 * MusicBrainz throttle, which lives in that provider's dialog). The interval is
 * edited in MINUTES (converted to/from the API's enrichIntervalSeconds); it is
 * held as a string so the controlled input can be cleared. */
interface SettingsDraft {
  language: string;
  autoEnrichAfterScan: boolean;
  enrichIntervalMinutes: string;
}

/** kindStatus is what the per-kind badge says, built from the TWO server fields
 * rather than one. `enablement` is the server's gated answer — what it will
 * actually do — so it alone decides "on". When it is off but the kind IS
 * configured, the reason is the consent decision (ADR-0032), and saying so is far
 * more useful than "off": the consent control is at the top of this same screen.
 * Never re-derive "on" from the provider rows; that is what made this screen
 * announce "Enabled" while the server was correctly calling nothing. */
function kindStatus(
  view: MetadataProvidersView,
  kind: string,
): { on: boolean; blocked: boolean; label: string } {
  const on = kind === "video" ? view.enablement.video : view.enablement.music;
  const configured =
    kind === "video" ? view.configuredEnablement.video : view.configuredEnablement.music;
  const blocked = !on && configured && view.consentState !== "granted";
  if (on) return { on, blocked: false, label: "Enabled" };
  if (blocked) {
    return {
      on,
      blocked,
      label:
        view.consentState === "declined"
          ? "Configured — Disabled"
          : "Configured — waiting on consent",
    };
  }
  return { on, blocked: false, label: "Disabled" };
}

function settingsDraftFromView(view: MetadataProvidersView): SettingsDraft {
  return {
    language: view.metadataLanguage,
    autoEnrichAfterScan: view.autoEnrichAfterScan,
    enrichIntervalMinutes: String(view.enrichIntervalSeconds / 60),
  };
}

// PencilIcon is the Edit affordance on each provider row — a plain stroke glyph
// that inherits the row's text color (theme-aware, no asset).
function PencilIcon() {
  return (
    <svg
      viewBox="0 0 16 16"
      width="15"
      height="15"
      aria-hidden="true"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.4"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <path d="M11.2 2.3l2.5 2.5" />
      <path d="M12.4 1.1a1.2 1.2 0 0 1 1.7 1.7L4.9 12l-3 .8.8-3z" />
    </svg>
  );
}

export default function AdminProvidersScreen() {
  const [view, setView] = useState<MetadataProvidersView | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [settings, setSettings] = useState<SettingsDraft | null>(null);
  // Whether ANY write (a toggle, Save settings, a dialog save, the consent re-read)
  // is in flight — it disables every write control — and the last inline error for
  // a row whose immediate save was refused.
  const [busy, setBusy] = useState(false);
  const [rowError, setRowError] = useState<Record<string, string | null>>({});
  // The provider whose configuration dialog is open (null = none).
  const [editing, setEditing] = useState<MetadataProvider | null>(null);
  // Server-wide settings Save state.
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);

  // Writes are serialized screen-wide (D002 extended): while one is in flight every
  // toggle, Save settings and the dialog Save are disabled, so its response (the
  // whole view) is authoritative and no stale response can overwrite a newer one.
  // The ref guards a second event arriving before the disabled state has rendered;
  // `alive` stops a response that lands after unmount from touching state. A consent
  // decision that lands mid-write only sets `pendingReread`; the re-read is sent
  // once the slot frees, so it can never be answered before a write it overlaps.
  const writeBusy = useRef(false);
  const pendingReread = useRef(false);
  const alive = useRef(true);

  // `keepDraft` re-reads the view without re-seeding the server-wide settings draft,
  // so a reload (the consent decision) never reverts edits the Admin has not saved.
  const load = useCallback(async (signal?: AbortSignal, keepDraft = false) => {
    setLoadError(null);
    try {
      const v = await apiClient.getMetadataProviders(signal);
      if (signal?.aborted) return;
      setView(v);
      if (!keepDraft) setSettings(settingsDraftFromView(v));
    } catch (err) {
      if (signal?.aborted) return;
      setLoadError(errorMessage(err));
    }
  }, []);

  useEffect(() => {
    const ctrl = new AbortController();
    alive.current = true;
    void load(ctrl.signal);
    return () => {
      alive.current = false;
      ctrl.abort();
    };
  }, [load]);

  // beginWrite claims the one write slot: null when a write is already in flight,
  // otherwise a release function the caller must call when its request settles.
  function beginWrite(): (() => void) | null {
    if (writeBusy.current) return null;
    writeBusy.current = true;
    setBusy(true);
    return () => {
      writeBusy.current = false;
      if (alive.current) setBusy(false);
      if (pendingReread.current && alive.current) {
        pendingReread.current = false;
        void rereadAfterConsent();
      }
    };
  }

  // The consent decision's re-read of the view. It holds the write slot while in
  // flight (so no write starts during it), or waits for the slot if one is taken.
  async function rereadAfterConsent() {
    const release = beginWrite();
    if (!release) {
      pendingReread.current = true;
      return;
    }
    try {
      await load(undefined, true);
    } finally {
      release();
    }
  }

  function patchSettings(update: (d: SettingsDraft) => SettingsDraft) {
    setSettings((prev) => (prev ? update(prev) : prev));
    setSaved(false);
  }

  // Toggling a provider's Enabled checkbox persists immediately (save-per-action).
  // The checkbox is driven by the loaded view, so on a refused save the view is
  // untouched and the box simply stays where it was — we only surface the error.
  async function onToggle(p: MetadataProvider, enabled: boolean) {
    const release = beginWrite();
    if (!release) return;
    setRowError((prev) => ({ ...prev, [p.slug]: null }));
    try {
      const next = await apiClient.updateMetadataProviders({
        providers: [{ slug: p.slug, enabled }],
      });
      if (alive.current) setView(next);
    } catch (err) {
      if (alive.current) setRowError((prev) => ({ ...prev, [p.slug]: errorMessage(err) }));
    } finally {
      release();
    }
  }

  // A per-provider dialog save returns the fresh masked view; adopt it and clear
  // any stale row error for that provider.
  function onProviderSaved(next: MetadataProvidersView) {
    setView(next);
    if (editing) setRowError((prev) => ({ ...prev, [editing.slug]: null }));
  }

  // Build the server-wide settings payload (language + behavior) from what changed.
  function buildSettingsPayload(
    v: MetadataProvidersView,
    d: SettingsDraft,
  ): UpdateMetadataProvidersInput {
    const payload: UpdateMetadataProvidersInput = {};
    if (d.language !== v.metadataLanguage) payload.metadataLanguage = d.language;
    if (d.autoEnrichAfterScan !== v.autoEnrichAfterScan) {
      payload.autoEnrichAfterScan = d.autoEnrichAfterScan;
    }
    const minutes = Number(d.enrichIntervalMinutes);
    if (d.enrichIntervalMinutes.trim() !== "" && Number.isFinite(minutes)) {
      const seconds = Math.round(minutes * 60);
      if (seconds !== v.enrichIntervalSeconds) payload.enrichIntervalSeconds = seconds;
    }
    return payload;
  }

  async function onSaveSettings() {
    if (!view || !settings || saving) return;
    const release = beginWrite();
    if (!release) return;
    setSaving(true);
    setSaveError(null);
    setSaved(false);
    try {
      const next = await apiClient.updateMetadataProviders(
        buildSettingsPayload(view, settings),
      );
      setView(next);
      setSettings(settingsDraftFromView(next));
      setSaved(true);
    } catch (err) {
      setSaveError(errorMessage(err));
    } finally {
      setSaving(false);
      release();
    }
  }

  if (loadError) {
    return (
      <section className="admin-providers" data-testid="admin-providers">
        <p
          className="status status-error"
          data-testid="admin-providers-error"
          role="alert"
        >
          <span className="dot dot-error" aria-hidden="true" />
          {loadError}{" "}
          <button
            className="nav-link"
            type="button"
            data-testid="admin-providers-retry"
            onClick={() => void load()}
          >
            Retry
          </button>
        </p>
      </section>
    );
  }

  if (!view || !settings) {
    return (
      <section className="admin-providers" data-testid="admin-providers">
        <p className="status status-loading" data-testid="admin-providers-loading">
          Loading providers&hellip;
        </p>
      </section>
    );
  }

  return (
    <section className="admin-providers" data-testid="admin-providers">
      <p className="admin-providers-intro">
        Configure which external metadata sources decorate your library. Enabling a
        source and editing its settings take effect immediately — no restart. Keys
        are stored on the server and never shown again. Provider attributions and
        licenses are listed on the{" "}
        <Link to="/about" data-testid="providers-about-link">
          About
        </Link>{" "}
        page.
      </p>

      {/* The master consent switch (ADR-0032): the operator's off switch for all
          outbound metadata calls, above the per-provider configuration. */}
      {/* Re-read the settings after a consent decision: the per-kind badges below
          are the server's GATED enablement, so they change the moment this switch
          does — with no restart and no page reload. */}
      <EnrichmentConsentControl onDecision={() => void rereadAfterConsent()} />

      {KIND_GROUPS.map(({ kind, label }) => {
        const inGroup = view.providers.filter((p) => p.kinds.includes(kind));
        if (inGroup.length === 0) return null;
        // The single authoritative source for the kind is the first provider whose
        // role is authoritative (registry order → TMDB for video, MusicBrainz for
        // music); pin it to the top, the rest follow in their existing order.
        const authIdx = inGroup.findIndex((p) => p.role === "authoritative");
        const authSlug = authIdx >= 0 ? inGroup[authIdx].slug : null;
        const ordered =
          authIdx > 0
            ? [inGroup[authIdx], ...inGroup.filter((_, i) => i !== authIdx)]
            : inGroup;
        const status = kindStatus(view, kind);
        return (
          <div
            key={kind}
            className="provider-group card"
            data-testid={`provider-group-${kind}`}
          >
            <div className="provider-group-head">
              <h2 className="section-title">{label}</h2>
              <span
                className="provider-kind-status"
                data-testid={`provider-kind-status-${kind}`}
                data-enabled={status.on ? "true" : "false"}
                data-consent-blocked={status.blocked ? "true" : undefined}
              >
                {status.label}
              </span>
            </div>

            <ul className="provider-list">
              {ordered.map((p) => {
                const isAuth = p.slug === authSlug;
                return (
                  <li
                    className="provider-row"
                    data-testid="provider-row"
                    data-slug={p.slug}
                    data-authoritative={isAuth ? "true" : undefined}
                    key={p.slug}
                  >
                    <div className="provider-row-main">
                      <input
                        type="checkbox"
                        className="provider-enable"
                        data-testid={`provider-toggle-${p.slug}`}
                        aria-label={`Enable ${p.name}`}
                        checked={p.enabled}
                        onChange={(e) => void onToggle(p, e.target.checked)}
                        disabled={busy}
                      />
                      <span
                        className="provider-name"
                        data-testid={`provider-name-${p.slug}`}
                      >
                        {p.name}
                      </span>
                      {isAuth && (
                        <span
                          className="provider-role-badge"
                          data-testid={`provider-role-${p.slug}`}
                          data-role="authoritative"
                        >
                          Authoritative
                        </span>
                      )}
                      <button
                        className="provider-edit"
                        type="button"
                        data-testid={`provider-edit-${p.slug}`}
                        aria-label={`Configure ${p.name}`}
                        onClick={() => setEditing(p)}
                      >
                        <PencilIcon />
                      </button>
                    </div>
                    {rowError[p.slug] && (
                      <p
                        className="status status-error provider-row-error"
                        data-testid={`provider-row-error-${p.slug}`}
                        role="alert"
                      >
                        <span className="dot dot-error" aria-hidden="true" />
                        {rowError[p.slug]}
                      </p>
                    )}
                  </li>
                );
              })}
            </ul>
          </div>
        );
      })}

      <div className="field provider-language card">
        <label className="field-label" htmlFor="metadata-language-input">
          Metadata language
        </label>
        <input
          id="metadata-language-input"
          className="field-input"
          data-testid="metadata-language-input"
          type="text"
          value={settings.language}
          placeholder="en-US"
          onChange={(e) => patchSettings((d) => ({ ...d, language: e.target.value }))}
          disabled={saving}
        />
      </div>

      <div className="provider-behavior card" data-testid="provider-behavior">
        <h2 className="section-title">Enrichment behavior</h2>
        <label className="provider-toggle">
          <input
            type="checkbox"
            data-testid="auto-enrich-after-scan-input"
            checked={settings.autoEnrichAfterScan}
            onChange={(e) =>
              patchSettings((d) => ({ ...d, autoEnrichAfterScan: e.target.checked }))
            }
            disabled={saving}
          />{" "}
          Auto-enrich after a scan completes
        </label>
        <div className="field">
          <label className="field-label" htmlFor="enrich-interval-minutes-input">
            Scheduled sweep interval (minutes)
          </label>
          <input
            id="enrich-interval-minutes-input"
            className="field-input"
            data-testid="enrich-interval-minutes-input"
            type="number"
            min={0}
            value={settings.enrichIntervalMinutes}
            onChange={(e) =>
              patchSettings((d) => ({ ...d, enrichIntervalMinutes: e.target.value }))
            }
            disabled={saving}
          />
          <span className="field-hint">0 disables the scheduled sweep.</span>
        </div>
      </div>

      <div className="provider-save-bar">
        <button
          className="auth-submit"
          type="button"
          data-testid="save-providers-button"
          onClick={() => void onSaveSettings()}
          disabled={saving || busy}
        >
          {saving ? "Saving…" : "Save settings"}
        </button>
        {saved && (
          <span
            className="status status-ok"
            data-testid="save-providers-success"
            role="status"
          >
            Settings saved.
          </span>
        )}
        {saveError && (
          <p
            className="status status-error"
            data-testid="save-providers-error"
            role="alert"
          >
            <span className="dot dot-error" aria-hidden="true" />
            {saveError}
          </p>
        )}
      </div>

      {editing && (
        <ProviderConfigDialog
          key={editing.slug}
          provider={editing}
          musicBrainzRateLimitMs={view.musicBrainzRateLimitMs}
          writeBusy={busy}
          beginWrite={beginWrite}
          onSaved={onProviderSaved}
          onClose={() => setEditing(null)}
        />
      )}
    </section>
  );
}
