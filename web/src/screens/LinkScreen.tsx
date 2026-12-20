import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { useParams } from "react-router-dom";
import { apiClient } from "../api/client";
import { useAuth } from "../auth/session";
import { errorMessage } from "./errorMessage";

// LinkScreen is the phone's half of the Device authorization grant (ADR-0036):
// the page a QR code on a TV sends you to. It sits behind RequireAuth, which is
// the entire reason the "sign in first, then approve" behaviour needs no code
// here — the guard bounces an anonymous visitor to /login and returns them.
//
// The code arrives as a PATH parameter (/link/:code), never a query string, and
// that is load-bearing rather than stylistic: LoginScreen restores only
// `location.state.from.pathname` after a bounce, so `/link?code=K7R9` would come
// back from the login screen as a bare `/link` with the code silently gone. A
// path segment survives the round trip. If that ever changes, this screen still
// works — it just makes the user type what the QR already knew.
//
// A code in the URL is a HINT, never consent: it only prefills the input. The
// URL is something anyone can mint (POST /auth/device/code takes no credential)
// and get a signed-in person's browser to open, so approving from it would let a
// stranger's device be signed in as whoever clicks a link. Approval takes two
// deliberate acts: submit the code, which PREVIEWS it (the server names the
// requesting device's declared name and platform and approves nothing), then
// confirm on a screen that shows that device and the account it will be signed
// in as. The recourse for a mistake is still Devices -> revoke (ADR-0015); the
// confirm step is what makes it rare. See ADR-0036's 2026-12-04 amendment.

type Phase =
  | { kind: "entering" }
  | { kind: "checking" }
  | { kind: "confirming"; code: string; deviceName: string; platform: string }
  | { kind: "approving" }
  | { kind: "approved"; deviceName: string }
  | { kind: "failed"; message: string };

export default function LinkScreen() {
  const { code: codeFromUrl } = useParams<{ code?: string }>();
  const { session } = useAuth();
  const [typed, setTyped] = useState(codeFromUrl ?? "");
  const [phase, setPhase] = useState<Phase>({ kind: "entering" });

  // Latest wins: a slow response for an earlier code must not overwrite what the
  // screen shows for a later one.
  const latest = useRef(0);

  // Prefill only. A different code arriving on the mounted screen (history, typed
  // URL) replaces the input and drops any confirm view for the old one.
  useEffect(() => {
    latest.current++;
    setTyped(codeFromUrl ?? "");
    setPhase({ kind: "entering" });
  }, [codeFromUrl]);

  const preview = useCallback(async (code: string) => {
    const mine = ++latest.current;
    setPhase({ kind: "checking" });
    try {
      const res = await apiClient.previewDeviceCode(code);
      if (mine !== latest.current) return;
      setPhase({
        kind: "confirming",
        code,
        deviceName: res.device.name,
        platform: res.device.platform,
      });
    } catch (err) {
      if (mine !== latest.current) return;
      setPhase({ kind: "failed", message: errorMessage(err) });
    }
  }, []);

  const approve = useCallback(async (code: string) => {
    const mine = ++latest.current;
    setPhase({ kind: "approving" });
    try {
      const res = await apiClient.approveDeviceCode(code);
      if (mine !== latest.current) return;
      setPhase({ kind: "approved", deviceName: res.device.name });
    } catch (err) {
      if (mine !== latest.current) return;
      setPhase({ kind: "failed", message: errorMessage(err) });
    }
  }, []);

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    void preview(typed);
  }

  if (phase.kind === "checking") {
    return (
      <Shell testId="link-checking">
        <div className="auth-card">
          <h1 className="auth-title">Checking the code&hellip;</h1>
        </div>
      </Shell>
    );
  }

  if (phase.kind === "confirming") {
    const confirmed = phase;
    return (
      <Shell testId="link-confirm">
        <div className="auth-card">
          <h1 className="auth-title">Sign in this device?</h1>
          <p className="auth-subtitle" data-testid="link-confirm-device">
            <strong>{confirmed.deviceName}</strong> ({confirmed.platform}) is
            asking to be signed in as{" "}
            <strong data-testid="link-confirm-account">
              {session?.user.username}
            </strong>
            . Only continue if you started this on a screen in front of you.
          </p>
          <button
            className="auth-submit"
            data-testid="link-confirm-approve"
            type="button"
            onClick={() => void approve(confirmed.code)}
          >
            Sign in {confirmed.deviceName}
          </button>
          <button
            className="auth-submit"
            data-testid="link-confirm-cancel"
            type="button"
            onClick={() => setPhase({ kind: "entering" })}
          >
            Cancel
          </button>
        </div>
      </Shell>
    );
  }

  if (phase.kind === "approving") {
    return (
      <Shell testId="link-approving">
        <div className="auth-card">
          <h1 className="auth-title">Signing in your TV&hellip;</h1>
        </div>
      </Shell>
    );
  }

  if (phase.kind === "approved") {
    return (
      <Shell testId="link-approved">
        <div className="auth-card">
          <h1 className="auth-title">You&rsquo;re all set</h1>
          <p className="auth-subtitle" data-testid="link-approved-device">
            <strong>{phase.deviceName}</strong> is now signed in. You can put
            your phone down and keep going on the TV.
          </p>
        </div>
      </Shell>
    );
  }

  return (
    <Shell testId="link-screen">
      <form className="auth-card" onSubmit={onSubmit}>
        <h1 className="auth-title">Sign in your TV</h1>
        <p className="auth-subtitle">
          Enter the 4-character code shown on your TV screen.
        </p>

        <label className="field">
          <span className="field-label">Code from your TV</span>
          <input
            data-testid="link-code"
            className="field-input"
            type="text"
            // A 4-char code is short enough that autocorrect and autocapitalize
            // do more harm than good: iOS will happily "fix" K7R9 into a word.
            autoCapitalize="characters"
            autoCorrect="off"
            autoComplete="off"
            spellCheck={false}
            inputMode="text"
            maxLength={8}
            value={typed}
            onChange={(e) => setTyped(e.target.value)}
            required
          />
        </label>

        {phase.kind === "failed" && (
          <p className="auth-error" data-testid="link-error" role="alert">
            {phase.message}
          </p>
        )}

        <button className="auth-submit" data-testid="link-submit" type="submit">
          Continue
        </button>
      </form>
    </Shell>
  );
}

// Shell is only the page frame; each state supplies its own .auth-card, because
// the entry state's card IS the <form> and a card wrapping a card would collect
// the padding and border twice.
function Shell({
  testId,
  children,
}: {
  testId: string;
  children: React.ReactNode;
}) {
  return (
    <div className="auth-shell" data-testid={testId}>
      {children}
    </div>
  );
}
