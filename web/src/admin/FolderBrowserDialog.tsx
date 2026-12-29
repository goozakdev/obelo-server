import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, apiClient } from "../api/client";
import { isAbort } from "../api/errors";
import type { DirectoryListing } from "../api/types";
import { errorMessage } from "../screens/errorMessage";

// Reusable server-side folder browser modal: a native <dialog> (sharing
// `.library-dialog` chrome) backed by `GET /api/v1/filesystem/directories`.
// Used by both EditLibraryDialog (add-folder picker) and AddLibraryForm.
//
// Designed for safe nesting inside another native <dialog> (such as
// EditLibraryDialog): native `cancel`, `close`, and backdrop `click` events
// stop propagation so dismissing this picker never closes a parent modal.

export interface FolderBrowserDialogProps {
  /** Optional starting path (e.g. a path already typed in the form input). When
   * non-empty, the picker tries opening it first; if that fails with an ApiError
   * (404/403/400), it automatically falls back to the server's default starting
   * folder with a non-blocking inline notice. */
  initialPath?: string;
  /** Called with the chosen absolute directory path when the Admin clicks
   * "Select this folder". `onClose` is also called immediately afterward. */
  onSelect: (path: string) => void;
  /** Called when the picker closes (Select, Cancel, ✕, ESC, or backdrop click). */
  onClose: () => void;
}

function FolderIcon({ className }: { className?: string }) {
  return (
    <svg
      className={className}
      xmlns="http://www.w3.org/2000/svg"
      width="18"
      height="18"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z" />
    </svg>
  );
}

function fallbackDestinationLabel(listing: DirectoryListing): string {
  const isHome = listing.roots.some(
    (r) => r.label.toLowerCase() === "home" && r.path === listing.path,
  );
  if (isHome) return "your home folder";
  if (listing.path === "") return "available drives";
  return `"${listing.path}"`;
}

export default function FolderBrowserDialog({
  initialPath,
  onSelect,
  onClose,
}: FolderBrowserDialogProps) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const abortRef = useRef<AbortController | null>(null);
  const reqIdRef = useRef(0);

  const [listing, setListing] = useState<DirectoryListing | null>(null);
  const [loading, setLoading] = useState(true);
  const [showHidden, setShowHidden] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const startRequest = useCallback(() => {
    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;
    const id = ++reqIdRef.current;
    return { controller, id };
  }, []);

  const loadInitial = useCallback(
    async (hidden = false) => {
      const { controller, id } = startRequest();
      setLoading(true);
      setError(null);
      setNotice(null);

      const trimmed = initialPath?.trim() ?? "";
      try {
        if (trimmed !== "") {
          try {
            const res = await apiClient.browseDirectories(
              { path: trimmed, showHidden: hidden },
              controller.signal,
            );
            if (reqIdRef.current !== id) return;
            setListing(res);
            setLoading(false);
            return;
          } catch (err) {
            if (isAbort(err) || reqIdRef.current !== id) return;
            if (!(err instanceof ApiError)) {
              setError(errorMessage(err));
              setLoading(false);
              return;
            }
            // Typed initial path failed (e.g. 404/403/400): fall back to default
            // starting directory with an inline notice explaining why.
            const fallback = await apiClient.browseDirectories(
              { showHidden: hidden },
              controller.signal,
            );
            if (reqIdRef.current !== id) return;
            setListing(fallback);
            setNotice(
              `Couldn't open "${trimmed}" — showing ${fallbackDestinationLabel(fallback)} instead.`,
            );
            setLoading(false);
            return;
          }
        }

        const res = await apiClient.browseDirectories(
          { showHidden: hidden },
          controller.signal,
        );
        if (reqIdRef.current !== id) return;
        setListing(res);
        setLoading(false);
      } catch (err) {
        if (isAbort(err) || reqIdRef.current !== id) return;
        setError(errorMessage(err));
        setLoading(false);
      }
    },
    [initialPath, startRequest],
  );

  const navigate = useCallback(
    async (
      targetPath: string | undefined,
      nextShowHidden: boolean,
      clearNotice: boolean,
    ) => {
      const { controller, id } = startRequest();
      setLoading(true);
      setError(null);
      if (clearNotice) setNotice(null);

      try {
        const res = await apiClient.browseDirectories(
          { path: targetPath, showHidden: nextShowHidden },
          controller.signal,
        );
        if (reqIdRef.current !== id) return;
        setListing(res);
        setLoading(false);
      } catch (err) {
        if (isAbort(err) || reqIdRef.current !== id) return;
        setError(errorMessage(err));
        setLoading(false);
      }
    },
    [startRequest],
  );

  useEffect(() => {
    const dialog = dialogRef.current;
    if (dialog && !dialog.open) dialog.showModal();
  }, []);

  useEffect(() => {
    void loadInitial(false);
    return () => {
      abortRef.current?.abort();
    };
  }, [loadInitial]);

  function handleSelect() {
    if (loading || listing === null || listing.path === "") return;
    onSelect(listing.path);
    onClose();
  }

  function handleToggleHidden(checked: boolean) {
    setShowHidden(checked);
    const targetPath = listing !== null ? listing.path : undefined;
    void navigate(targetPath, checked, false);
  }

  const canGoUp = !loading && listing !== null && listing.parent !== undefined;
  const canSelect = !loading && listing !== null && listing.path !== "";
  const currentPathLabel =
    listing === null ? (loading ? "Loading…" : "—") : listing.path === "" ? "Drives" : listing.path;

  return (
    <dialog
      ref={dialogRef}
      className="library-dialog folder-browser-dialog"
      data-testid="folder-browser-dialog"
      aria-labelledby="folder-browser-title"
      onCancel={(e) => {
        // Intercept ESC so only this picker closes, never a parent <dialog>.
        e.preventDefault();
        e.stopPropagation();
        onClose();
      }}
      onClose={(e) => {
        e.stopPropagation();
        if (e.target === e.currentTarget) onClose();
      }}
      onClick={(e) => {
        e.stopPropagation();
        if (e.target === dialogRef.current) onClose();
      }}
    >
      <div className="library-dialog-panel">
        <header className="library-dialog-header">
          <h2 id="folder-browser-title" className="library-dialog-title">
            Choose folder
          </h2>
          <button
            className="nav-link library-dialog-close"
            type="button"
            data-testid="folder-browser-close-x"
            aria-label="Close"
            onClick={onClose}
          >
            ✕
          </button>
        </header>

        <div className="library-dialog-body folder-browser-body">
          {listing !== null && listing.roots.length > 0 && (
            <div
              className="folder-browser-roots"
              role="group"
              aria-label="Quick locations"
              data-testid="folder-browser-roots"
            >
              {listing.roots.map((root) => {
                const active = root.path === listing.path;
                return (
                  <button
                    key={root.path}
                    type="button"
                    className={`folder-browser-root-chip${active ? " is-active" : ""}`}
                    aria-current={active ? "location" : undefined}
                    data-testid={`folder-browser-root-${root.label}`}
                    data-root-path={root.path}
                    disabled={loading}
                    onClick={() => void navigate(root.path, showHidden, true)}
                  >
                    {root.label}
                  </button>
                );
              })}
            </div>
          )}

          <div className="folder-browser-path-bar">
            <button
              type="button"
              className="button-secondary folder-browser-up"
              data-testid="folder-browser-up"
              aria-label="Parent folder"
              disabled={!canGoUp}
              onClick={() => {
                if (listing && listing.parent !== undefined) {
                  void navigate(listing.parent, showHidden, true);
                }
              }}
            >
              ↑ Up
            </button>
            <div
              className="folder-browser-current-path"
              data-testid="folder-browser-current-path"
              title={listing ? (listing.path === "" ? "Drives" : listing.path) : undefined}
            >
              {currentPathLabel}
            </div>
          </div>

          {notice && (
            <p
              className="folder-browser-notice"
              data-testid="folder-browser-notice"
              role="status"
            >
              {notice}
            </p>
          )}

          {error && (
            <div
              className="auth-error folder-browser-error"
              data-testid="folder-browser-error"
              role="alert"
            >
              <span>{error}</span>
              {listing === null && (
                <button
                  type="button"
                  className="nav-link folder-browser-retry"
                  data-testid="folder-browser-retry"
                  onClick={() => void loadInitial(showHidden)}
                >
                  Retry
                </button>
              )}
            </div>
          )}

          <div
            className="folder-browser-list-frame"
            data-testid="folder-browser-list"
            aria-busy={loading}
          >
            {loading ? (
              <p className="folder-browser-state" data-testid="folder-browser-loading">
                Loading folders…
              </p>
            ) : listing !== null ? (
              listing.directories.length === 0 ? (
                <p className="folder-browser-state" data-testid="folder-browser-empty">
                  No subfolders
                </p>
              ) : (
                <ul className="folder-browser-entries">
                  {listing.directories.map((dir) => (
                    <li key={dir.path} className="folder-browser-entry-item">
                      <button
                        type="button"
                        className={`folder-browser-entry${dir.readable ? "" : " is-unreadable"}`}
                        data-testid="folder-browser-entry"
                        data-path={dir.path}
                        disabled={!dir.readable}
                        title={dir.readable ? dir.path : "Permission denied"}
                        aria-label={
                          dir.readable ? dir.name : `${dir.name} (permission denied)`
                        }
                        onClick={() => void navigate(dir.path, showHidden, true)}
                      >
                        <FolderIcon className="folder-browser-entry-icon" />
                        <span className="folder-browser-entry-name">{dir.name}</span>
                        {!dir.readable && (
                          <span className="folder-browser-entry-badge">
                            Permission denied
                          </span>
                        )}
                      </button>
                    </li>
                  ))}
                </ul>
              )
            ) : null}
          </div>

          <label className="folder-browser-hidden-toggle">
            <input
              type="checkbox"
              data-testid="folder-browser-show-hidden"
              checked={showHidden}
              disabled={loading}
              onChange={(e) => handleToggleHidden(e.target.checked)}
            />
            <span>Show hidden folders</span>
          </label>
        </div>

        <footer className="library-dialog-footer library-dialog-footer-end">
          <div className="library-dialog-footer-actions">
            <button
              className="button-secondary"
              type="button"
              data-testid="folder-browser-cancel"
              onClick={onClose}
            >
              Cancel
            </button>
            <button
              className="auth-submit"
              type="button"
              data-testid="folder-browser-select"
              disabled={!canSelect}
              onClick={handleSelect}
            >
              Select this folder
            </button>
          </div>
        </footer>
      </div>
    </dialog>
  );
}
