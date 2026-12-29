import { useCallback, useEffect, useState } from "react";
import { Link as RouterLink } from "react-router-dom";
import { apiClient } from "../api/client";
import { errorMessage } from "../screens/errorMessage";
import type { Library } from "../api/types";
import { useRefreshLibraries } from "../browse/librariesContext";
import AdminListPanel from "./AdminListPanel";
import LibraryAdminRow from "./LibraryAdminRow";
import AddLibraryWizard from "./AddLibraryWizard";
import EditLibraryDialog from "./EditLibraryDialog";

// The library-management hub, redesigned for a cleaner layout (issue:
// admin-libraries-ui). Behind RequireAdmin (App.tsx) and still server-enforced.
// Three parts:
//   - a "Scan All Libraries" area in its own band at the top;
//   - a bar below it: an "N libraries" count on the left and the "Add Library"
//     action on the right;
//   - the list of Libraries, each row (LibraryAdminRow) carrying its kind icon,
//     name, status, an Edit affordance, and a ⋮ actions menu (Scan / Full scan /
//     Delete); an empty list shows a single call-to-action line instead;
//   - two modal dialogs, mounted on demand: the Add-Library wizard and the
//     Edit-Library dialog (rename / add folders). Delete lives on the row's ⋮
//     menu (its own confirmation modal), not in the Edit dialog.
//
// This page lists LOCAL Libraries only (issue 16). A linked Library (ADR-0056 §1)
// is a mirror of another household's shelf: every writer here is refused with 409
// LINKED_LIBRARY, so a row of it was a row an Admin could look at and do nothing
// with. Everything an Admin actually does with one — sync, re-key, unlink, grant,
// and the single write the server DOES allow, a rename — is per-Link and lives on
// Settings → Linked servers. All that stays here is one line at the foot of the
// list saying how many shelves are over there, and it is absent entirely when
// nothing is linked: a household that never linked sees exactly what it saw
// before, down to the requests it makes (there is no GET /links from this page).
//
// The list is reloaded after any create / edit / delete so the UI reflects the
// server's truth without patching local state. A small reloadable loader is used
// here (rather than a load-once useAsync) because this screen mutates the very
// list it shows. "Scan All" bumps a signal every row observes to trigger its own
// incremental scan, so each Library's poller stays in charge of its own status.

type ListState =
  | { status: "loading" }
  | { status: "error"; message: string }
  | { status: "ready"; libraries: Library[] };

export default function AdminLibrariesScreen() {
  const [state, setState] = useState<ListState>({ status: "loading" });
  const [addOpen, setAddOpen] = useState(false);
  const [editing, setEditing] = useState<Library | null>(null);
  const [scanAllSignal, setScanAllSignal] = useState(0);

  const load = useCallback(async (signal?: AbortSignal) => {
    // A reload keeps the list on screen: swapping in "loading" would unmount every
    // row (losing its scan poller and inline state) for each edit, add or delete.
    setState((cur) => (cur.status === "ready" ? cur : { status: "loading" }));
    try {
      const libraries = await apiClient.listLibraries(signal);
      if (signal?.aborted) return;
      setState({ status: "ready", libraries });
    } catch (err) {
      if (signal?.aborted) return;
      setState({ status: "error", message: errorMessage(err) });
    }
  }, []);

  useEffect(() => {
    const ctrl = new AbortController();
    void load(ctrl.signal);
    return () => ctrl.abort();
  }, [load]);

  // Also refresh the app-wide list /libraries and the header read, which would
  // otherwise keep showing the old set until a reload.
  const refreshShared = useRefreshLibraries();
  const reload = useCallback(() => {
    void load();
    refreshShared();
  }, [load, refreshShared]);

  // Local only. `linked` is omitempty on the wire, so "not true" is the test —
  // absent means local (issue 15's LinkedMark follows the same rule).
  const all = state.status === "ready" ? state.libraries : [];
  const libraries = all.filter((lib) => lib.linked !== true);
  const count = libraries.length;
  const linkedCount = all.length - count;

  return (
    <section className="admin-libraries" data-testid="admin-libraries">
      {state.status === "ready" && (
        <div className="admin-libraries-scan-all">
          <button
            className="nav-link"
            type="button"
            data-testid="scan-all-button"
            onClick={() => setScanAllSignal((n) => n + 1)}
            disabled={count === 0}
          >
            Scan All Libraries
          </button>
        </div>
      )}

      <AdminListPanel
        count={`${count} ${count === 1 ? "library" : "libraries"}`}
        countTestId="admin-libraries-count"
        action={
          <button
            className="auth-submit admin-panel-action"
            type="button"
            data-testid="add-library-button"
            onClick={() => setAddOpen(true)}
          >
            Add Library
          </button>
        }
      >
        {state.status === "loading" && (
          <p className="status status-loading" data-testid="admin-libraries-loading">
            Loading libraries&hellip;
          </p>
        )}

        {state.status === "error" && (
          <p
            className="status status-error"
            data-testid="admin-libraries-error"
            role="alert"
          >
            <span className="dot dot-error" aria-hidden="true" />
            {state.message}
          </p>
        )}

        {state.status === "ready" && count === 0 && (
          <p className="status status-empty" data-testid="admin-libraries-empty">
            No libraries configured. Click “Add Library” to get started.
          </p>
        )}

        {state.status === "ready" && count > 0 && (
          <ul className="admin-library-list" data-testid="admin-library-list">
            {libraries.map((lib) => (
              <LibraryAdminRow
                key={lib.id}
                library={lib}
                onEdit={setEditing}
                onDeleted={reload}
                scanAllSignal={scanAllSignal}
              />
            ))}
          </ul>
        )}

        {/* The pointer, and nothing more: this page owns no action on a mirror,
            so it says where the mirrors are and gets out of the way. Absent
            when nothing is linked. */}
        {state.status === "ready" && linkedCount > 0 && (
          <p
            className="admin-libraries-linked-note"
            data-testid="admin-libraries-linked-note"
          >
            {linkedCount} more {linkedCount === 1 ? "library is" : "libraries are"}{" "}
            provided by{" "}
            <RouterLink
              to="/admin/linked-servers"
              data-testid="admin-libraries-linked-link"
            >
              linked servers
            </RouterLink>
            .
          </p>
        )}
      </AdminListPanel>

      {addOpen && (
        <AddLibraryWizard
          existingNames={all.map((lib) => lib.name)}
          onClose={() => setAddOpen(false)}
          onCreated={() => {
            setAddOpen(false);
            reload();
          }}
        />
      )}

      {editing && (
        <EditLibraryDialog
          library={editing}
          onChanged={reload}
          onClose={() => setEditing(null)}
        />
      )}
    </section>
  );
}
