import type { StartupStatus } from "../api/types";

/** The label for a startup state: "Preparing…" until the encode reports progress,
 * "Transcoding NN%" while it does, "Buffering…" once the first segments exist but no
 * frame has played yet. */
export function startupLabel(status: StartupStatus): string {
  if (status.state === "encoding") return `Transcoding ${startupPercent(status)}%`;
  if (status.state === "ready") return "Buffering…";
  return "Preparing…";
}

function startupPercent(status: StartupStatus): number {
  return Math.round(Math.min(Math.max(status.progress, 0), 1) * 100);
}

/** The startup overlay over the video (ADR-0073): shown from session-ready until the
 * first frame. Only `encoding` is determinate (an ARIA progressbar); the other
 * states are an indeterminate spinner. It never reports an error of its own. */
export default function StartupOverlay({ status }: { status: StartupStatus }) {
  const determinate = status.state === "encoding";
  return (
    <div className="startup-overlay" data-testid="startup-overlay" data-state={status.state}>
      {determinate ? (
        <div
          className="startup-overlay-track"
          role="progressbar"
          aria-label="Transcoding progress"
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={startupPercent(status)}
        >
          <div
            className="startup-overlay-fill"
            data-testid="startup-overlay-fill"
            style={{ width: `${startupPercent(status)}%` }}
          />
        </div>
      ) : (
        <span className="startup-overlay-spinner" aria-hidden="true" />
      )}
      <span className="startup-overlay-label" role="status">
        {startupLabel(status)}
      </span>
    </div>
  );
}
