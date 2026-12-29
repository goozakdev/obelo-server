import { useId, useState, type FormEvent, type ReactNode } from "react";
import { ApiError, apiClient } from "../api/client";
import type { Library } from "../api/types";
import { LIBRARY_KIND_META, libraryKindLabel } from "../browse/kindIcons";
import { errorMessage } from "../screens/errorMessage";
import FolderBrowserDialog from "./FolderBrowserDialog";

// Reusable single-page Add Library form with progressive disclosure:
//   1. Initially shows only the library kind picker (Music / Movies / TV).
//   2. Once a kind is selected, reveals the Library Name input (auto-filled
//      from the kind label with collision-avoiding numbering) and Root Folder
//      Path input with a Browse button (opening FolderBrowserDialog).
//   3. The Add button remains disabled until kind, non-empty name, and a
//      syntactically valid absolute path are all provided.
//   4. On submit, POSTs /libraries and fires a best-effort background scan
//      (`scanLibrary`) so the new library begins indexing immediately without
//      a transient scan-start failure ever failing creation.
//
// Embedded inside both AddLibraryWizard (the Admin <dialog> modal, via
// `variant="dialog"`) and the first-run onboarding card (`variant="inline"`
// with `resetOnCreated`).

const OVERLAP_CODE = "FOLDER_OVERLAP";

const WINDOWS_DRIVE_ABS_RE = /^[A-Za-z]:[\\/]/;
const WINDOWS_UNC_ABS_RE = /^\\\\[^\\/\s]+\\[^\\/\s][^\\/]*/;

/** Computes the default display name for a newly selected library kind,
 * avoiding case-insensitive collisions with trimmed `existingNames` by
 * appending the lowest unused integer starting at 2 (e.g. "TV", "TV 2", "TV 3"). */
export function defaultLibraryName(
  kind: string,
  existingNames: readonly string[],
): string {
  const base = libraryKindLabel(kind).trim() || kind;
  const taken = new Set(
    existingNames.map((n) => n.trim().toLowerCase()).filter(Boolean),
  );
  if (!taken.has(base.toLowerCase())) {
    return base;
  }
  for (let n = 2; ; n += 1) {
    const candidate = `${base} ${n}`;
    if (!taken.has(candidate.toLowerCase())) {
      return candidate;
    }
  }
}

/** Reports whether `p` is a syntactically valid absolute server path (POSIX
 * `/...`, Windows drive `C:\...` / `C:/...`, or UNC `\\server\share...`),
 * rejecting empty and relative paths. Does not require the path to exist yet
 * on disk (matching `internal/library/service.go`). */
export function isValidAbsolutePath(p: string): boolean {
  const trimmed = p.trim();
  if (trimmed === "") return false;
  if (trimmed.startsWith("/")) return true;
  if (WINDOWS_DRIVE_ABS_RE.test(trimmed)) return true;
  if (WINDOWS_UNC_ABS_RE.test(trimmed)) return true;
  return false;
}

function pathPlaceholder(kind: string): string {
  switch (kind) {
    case "music":
      return "/media/music";
    case "tv":
      return "/media/tv";
    default:
      return "/media/movies";
  }
}

export interface AddLibraryFormProps {
  /** Existing library names (local + linked, or previously added in onboarding)
   * used to avoid default-name collisions when auto-filling the name input. */
  existingNames?: readonly string[];
  /** Called with the created Library after POST /libraries succeeds and the
   * best-effort background scan has been triggered. */
  onCreated: (library: Library) => void;
  /** When true, resets the form back to its initial state after each successful
   * creation so the caller can add multiple libraries in sequence (onboarding).
   * Defaults to false (the Admin modal closes on create). */
  resetOnCreated?: boolean;
  /** Layout chrome: "dialog" wraps fields in `.library-dialog-body` and the
   * submit row in `.library-dialog-footer`; "inline" renders a compact vertical
   * stack for cards like SetupScreen. Defaults to "inline". */
  variant?: "inline" | "dialog";
  /** Optional leading action(s) placed opposite the submit button in the footer
   * row (e.g. "Skip for now" or "Cancel"). */
  footerStart?: ReactNode;
  /** Submit button label. Defaults to "Add". */
  submitLabel?: string;
  /** Submit button label while the create request is in flight. Defaults to "Adding…". */
  submittingLabel?: string;
}

export default function AddLibraryForm({
  existingNames = [],
  onCreated,
  resetOnCreated = false,
  variant = "inline",
  footerStart,
  submitLabel = "Add",
  submittingLabel = "Adding…",
}: AddLibraryFormProps) {
  const nameId = useId();
  const pathId = useId();

  const [kind, setKind] = useState<string | null>(null);
  const [name, setName] = useState("");
  const [nameDirty, setNameDirty] = useState(false);
  const [path, setPath] = useState("");
  const [browsing, setBrowsing] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<{ message: string; overlap: boolean } | null>(
    null,
  );

  const trimmedName = name.trim();
  const trimmedPath = path.trim();
  const canSubmit =
    !submitting &&
    kind !== null &&
    trimmedName !== "" &&
    isValidAbsolutePath(trimmedPath);

  function handleSelectKind(nextKind: string) {
    setKind(nextKind);
    setError(null);
    if (!nameDirty) {
      setName(defaultLibraryName(nextKind, existingNames));
    }
  }

  function handleNameChange(value: string) {
    setName(value);
    setNameDirty(value.trim() !== "");
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (browsing || !canSubmit || kind === null) return;

    setSubmitting(true);
    setError(null);
    try {
      const created = await apiClient.createLibrary({
        name: trimmedName,
        kind,
        rootFolders: [trimmedPath],
      });

      // Kick off a background scan immediately, fire-and-forget: a transient
      // scan-start failure must never fail or block library creation.
      try {
        void Promise.resolve(apiClient.scanLibrary(created.id)).catch(() => {});
      } catch {
        // Ignore synchronous errors from test doubles or unexpected states.
      }

      if (resetOnCreated) {
        setKind(null);
        setName("");
        setNameDirty(false);
        setPath("");
        setBrowsing(false);
        setError(null);
      }
      setSubmitting(false);
      onCreated(created);
    } catch (err) {
      const overlap = err instanceof ApiError && err.code === OVERLAP_CODE;
      setError({ message: errorMessage(err), overlap });
      setSubmitting(false);
    }
  }

  const fields = (
    <>
      <div className="add-library-kind-section">
        <p className="wizard-prompt">What kind of library is this?</p>
        <div
          className="kind-picker"
          role="radiogroup"
          aria-label="Library kind"
          data-testid="add-library-kind-picker"
        >
          {LIBRARY_KIND_META.map(({ kind: k, label, Icon }) => {
            const selected = kind === k;
            return (
              <button
                key={k}
                type="button"
                className={`kind-option${selected ? " is-selected" : ""}`}
                role="radio"
                aria-checked={selected}
                data-testid={`add-library-kind-${k}`}
                disabled={submitting}
                onClick={() => handleSelectKind(k)}
              >
                <Icon className="kind-option-icon" />
                <span className="kind-option-label">{label}</span>
              </button>
            );
          })}
        </div>
      </div>

      {kind !== null && (
        <div className="add-library-details" data-testid="add-library-details">
          <div className="field">
            <label className="field-label" htmlFor={nameId}>
              Library name
            </label>
            <input
              id={nameId}
              className="field-input"
              data-testid="add-library-name-input"
              type="text"
              value={name}
              placeholder={defaultLibraryName(kind, existingNames)}
              disabled={submitting}
              onChange={(e) => handleNameChange(e.target.value)}
            />
          </div>

          <div className="field">
            <label className="field-label" htmlFor={pathId}>
              Root folder path
            </label>
            <div className="add-library-path-row">
              <input
                id={pathId}
                className="field-input"
                data-testid="add-library-path-input"
                type="text"
                value={path}
                placeholder={pathPlaceholder(kind)}
                disabled={submitting}
                onChange={(e) => setPath(e.target.value)}
              />
              <button
                className="button-secondary"
                type="button"
                data-testid="add-library-browse-folder"
                disabled={submitting}
                onClick={() => setBrowsing(true)}
              >
                Browse
              </button>
            </div>
          </div>

          {error && (
            <p
              className="auth-error"
              data-testid="add-library-error"
              data-overlap={error.overlap ? "true" : undefined}
              role="alert"
            >
              {error.message}
            </p>
          )}
        </div>
      )}
    </>
  );

  const submitButton = (
    <button
      className="auth-submit add-library-submit"
      type="submit"
      data-testid="add-library-submit"
      disabled={!canSubmit}
      aria-busy={submitting || undefined}
    >
      {submitting ? submittingLabel : submitLabel}
    </button>
  );

  return (
    <>
      <form
        className={
          variant === "dialog" ? "add-library-dialog-form" : "add-library-form"
        }
        data-testid="add-library-form"
        onSubmit={handleSubmit}
        noValidate
      >
        {variant === "dialog" ? (
          <>
            <div className="library-dialog-body">{fields}</div>
            <footer
              className={`library-dialog-footer${
                footerStart ? "" : " library-dialog-footer-end"
              }`}
            >
              {footerStart}
              {submitButton}
            </footer>
          </>
        ) : (
          <>
            {fields}
            <div
              className={`add-library-actions${footerStart ? " has-start" : ""}`}
            >
              {footerStart}
              {submitButton}
            </div>
          </>
        )}
      </form>

      {browsing && (
        <FolderBrowserDialog
          initialPath={trimmedPath || undefined}
          onSelect={(selectedPath) => {
            setPath(selectedPath);
            setError(null);
          }}
          onClose={() => setBrowsing(false)}
        />
      )}
    </>
  );
}
