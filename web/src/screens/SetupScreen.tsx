import { useRef, useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { apiClient } from "../api/client";
import { useAuth } from "../auth/session";
import { USERNAME_RULE } from "../auth/usernameRule";
import { useOptionalServerState, useServerInfoRefresh } from "../serverInfoContext";
import type { Library, MetadataCredentialSource } from "../api/types";
import {
  CONSENT_DECLINE_LABEL,
  CONSENT_ENABLE_LABEL,
  consentExplanation,
  consentReversibleNote,
  credentialNote,
} from "../admin/metadataConsentCopy";
import AddLibraryForm from "../admin/AddLibraryForm";
import { useRefreshLibraries } from "../browse/librariesContext";
import { LibraryKindIcon } from "../browse/kindIcons";
import { errorMessage } from "./errorMessage";

// First-run setup (PRD user stories 1–2). Shown when the handshake reports
// setupRequired. Three steps:
//
//   1. credentials — a username/password to create the first Admin, then
//      auto-login. From outside the local network the claim token (printed in the
//      server logs) is also needed; the handshake's setupClaimRequired says
//      whether it is (ADR-0072, superseding ADR-0013).
//   2. metadata    — decide whether this server may contact TMDB / fanart.tv
//      (the ADR-0032 consent gate), before it ever has. Skipped automatically if
//      pre-seeded (OBELO_ENRICHMENT_CONSENT) or unreadable.
//   3. libraries   — optionally add one or more media libraries (starting a
//      background scan for each) before entering the app via "Done".
//
// We auto-login after step 1 (rather than dumping the user back at a login form)
// because they just chose those exact credentials a second ago — a friendlier
// first run. The token comes from the login call, not setup (setup returns only
// the user). Steps 2 and 3 need that token: consent and library creation are
// Admin-scope endpoints.
//
// WHY STEP 2 IS PART OF SETUP rather than a prompt after landing on Home: official
// binaries and Docker images ship with working metadata credentials (ADR-0032), so
// without an explicit ask, a fresh install would be one step away from making
// outbound calls with a key the operator never registered. Setting up the server
// IS the moment the operator is deciding what this server may do, so the question
// belongs here, in the flow they are already giving their attention to — not in a
// modal that appears after they think they are finished. EnrichmentConsentGate
// remains mounted in the app for the servers this step cannot reach: one that was
// set up before this step existed, or a browser closed mid-wizard.

type Step = "credentials" | "metadata" | "libraries";

export default function SetupScreen() {
  const navigate = useNavigate();
  const { login } = useAuth();
  const [step, setStep] = useState<Step>("credentials");
  const [claimToken, setClaimToken] = useState("");
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  // What the server says it would enrich WITH — bundled default keys, the
  // operator's own, or none. Undefined until the consent GET answers (or when
  // the metadata credential wiring is absent), which the copy handles as
  // "unknown".
  const [credentialSource, setCredentialSource] = useState<
    MetadataCredentialSource | undefined
  >(undefined);
  const [addedLibraries, setAddedLibraries] = useState<Library[]>([]);

  // The credentials the admin was created with, once setup has succeeded. A
  // resubmit after a failed auto-login must retry only the login: the server
  // refuses a second setup.
  const created = useRef<{ username: string; password: string } | null>(null);
  const refreshServerInfo = useServerInfoRefresh();
  const refreshLibraries = useRefreshLibraries();
  // Show the token field unless the handshake affirmatively says it is waived: an
  // unread handshake or an older server (field absent) still needs the token.
  const serverState = useOptionalServerState();
  const claimRequired =
    serverState?.status !== "ready" || serverState.info.setupClaimRequired !== false;

  const enterLibrariesStep = () => {
    setError(null);
    setSubmitting(false);
    setStep("libraries");
  };

  // Re-read the handshake and the shared Libraries list as the wizard ends:
  // `setupRequired` is now false (a stale true would send a later /login back to
  // /setup), and any libraries added in step 3 should populate the header nav
  // immediately without a reload. Not earlier — calling refreshServerInfo()
  // mid-wizard would let SetupGate unmount this screen before step 3 finishes.
  const finish = () => {
    refreshServerInfo();
    refreshLibraries();
    navigate("/", { replace: true });
  };

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    setError(null);
    setSubmitting(true);
    try {
      if (!created.current) {
        await apiClient.setup(
          claimRequired ? { claimToken, username, password } : { username, password },
        );
        created.current = { username, password };
      }
      // Auto-login with the just-created credentials; every call after this one is
      // authenticated as the new Admin.
      await login(created.current.username, created.current.password);
    } catch (err) {
      setError(errorMessage(err));
      setSubmitting(false);
      return;
    }

    // The admin exists — from here on, nothing may bounce the operator back to a
    // form they already completed. Read the current consent decision: a headless
    // deploy can pre-seed it (OBELO_ENRICHMENT_CONSENT), and a question already
    // answered must not be asked again. Anything unexpected (a failed read) skips
    // straight to the libraries step rather than blocking setup on a secondary
    // concern — the consent gate still holds server-side, so skipping the ask can
    // only ever leave enrichment OFF.
    try {
      const consent = await apiClient.getEnrichmentConsent();
      if (consent.state !== "unset") {
        enterLibrariesStep();
        return;
      }
      setCredentialSource(consent.credentialSource);
      setStep("metadata");
      setSubmitting(false);
    } catch {
      enterLibrariesStep();
    }
  }

  // Record the metadata decision and advance to the libraries step. A failed save
  // is shown rather than swallowed — but "Continue anyway" is always available,
  // because an unrecorded decision is the same as an unanswered one (enrichment
  // stays off) and nobody should be trapped in setup by it.
  async function decide(granted: boolean) {
    setError(null);
    setSubmitting(true);
    try {
      await apiClient.setEnrichmentConsent(granted);
      enterLibrariesStep();
    } catch {
      setError("Couldn't save your choice. Metadata stays off until it is saved.");
      setSubmitting(false);
    }
  }

  if (step === "libraries") {
    return (
      <div className="auth-shell" data-testid="setup-screen">
        <div
          className="auth-card setup-libraries-card"
          data-testid="setup-libraries-step"
        >
          <h1 className="auth-title">Add your media libraries</h1>
          <p className="auth-subtitle">
            Choose the folders Obelo should scan for movies, TV shows, or music.
            You can add more or change them later in Admin.
          </p>

          {addedLibraries.length > 0 && (
            <div className="setup-added-section">
              <p className="setup-added-heading">
                Added libraries — scanning has started
              </p>
              <ul
                className="setup-added-libraries"
                data-testid="setup-added-libraries"
              >
                {addedLibraries.map((lib) => (
                  <li
                    key={lib.id}
                    className="setup-added-library"
                    data-testid="setup-added-library"
                  >
                    <LibraryKindIcon
                      kind={lib.kind}
                      className="setup-added-library-icon"
                    />
                    <div className="setup-added-library-body">
                      <span className="setup-added-library-name">{lib.name}</span>
                      {lib.rootFolders.length > 0 && (
                        <span className="setup-added-library-paths">
                          {lib.rootFolders.map((r) => r.path).join(", ")}
                        </span>
                      )}
                    </div>
                  </li>
                ))}
              </ul>
            </div>
          )}

          <AddLibraryForm
            existingNames={addedLibraries.map((lib) => lib.name)}
            resetOnCreated
            onCreated={(lib) => setAddedLibraries((prev) => [...prev, lib])}
          />

          <div className="setup-libraries-footer">
            <button
              className={addedLibraries.length > 0 ? "auth-submit" : "nav-link"}
              data-testid="setup-libraries-done"
              type="button"
              onClick={finish}
            >
              Done
            </button>
          </div>
        </div>
      </div>
    );
  }

  if (step === "metadata") {
    return (
      <div className="auth-shell" data-testid="setup-screen">
        <div className="auth-card" data-testid="setup-metadata-step">
          <h1 className="auth-title">Enable metadata services?</h1>
          <p className="auth-subtitle" data-testid="setup-metadata-explanation">
            {consentExplanation}
          </p>
          <p
            className="auth-subtitle"
            data-testid="setup-metadata-credentials"
            data-source={credentialSource ?? "unknown"}
          >
            {credentialNote(credentialSource)}
          </p>
          <p className="auth-subtitle" data-testid="setup-metadata-reversible">
            {consentReversibleNote}
          </p>

          {error && (
            <p className="auth-error" data-testid="setup-error" role="alert">
              {error}
            </p>
          )}

          <button
            className="auth-submit"
            data-testid="setup-metadata-enable"
            type="button"
            onClick={() => void decide(true)}
            disabled={submitting}
          >
            {CONSENT_ENABLE_LABEL}
          </button>
          <button
            className="nav-link"
            data-testid="setup-metadata-decline"
            type="button"
            onClick={() => void decide(false)}
            disabled={submitting}
          >
            {CONSENT_DECLINE_LABEL}
          </button>
          {error && (
            <button
              className="nav-link"
              data-testid="setup-metadata-skip"
              type="button"
              onClick={enterLibrariesStep}
            >
              Continue anyway
            </button>
          )}
        </div>
      </div>
    );
  }

  return (
    <div className="auth-shell" data-testid="setup-screen">
      <form className="auth-card" onSubmit={onSubmit}>
        <h1 className="auth-title">Set up your server</h1>
        <p className="auth-subtitle">
          {claimRequired
            ? "This server has no admin yet. Paste the claim token from the server logs and choose your admin credentials."
            : "This server has no admin yet. Choose your admin credentials."}
        </p>

        {claimRequired && (
          <label className="field">
            <span className="field-label">Claim token</span>
            <input
              data-testid="setup-claim-token"
              className="field-input"
              type="text"
              autoComplete="off"
              value={claimToken}
              onChange={(e) => setClaimToken(e.target.value)}
              required
            />
          </label>
        )}

        <label className="field">
          <span className="field-label">Username</span>
          <input
            data-testid="setup-username"
            className="field-input"
            type="text"
            autoComplete="username"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            required
          />
          <span className="field-hint" data-testid="setup-username-rule">
            {USERNAME_RULE}
          </span>
        </label>

        <label className="field">
          <span className="field-label">Password</span>
          <input
            data-testid="setup-password"
            className="field-input"
            type="password"
            autoComplete="new-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            required
          />
        </label>

        {error && (
          <p className="auth-error" data-testid="setup-error" role="alert">
            {error}
          </p>
        )}

        <button
          className="auth-submit"
          data-testid="setup-submit"
          type="submit"
          disabled={submitting}
        >
          {submitting ? "Creating admin…" : "Create admin & continue"}
        </button>
      </form>
    </div>
  );
}
