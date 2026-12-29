import { useEffect, useRef } from "react";
import type { Library } from "../api/types";
import AddLibraryForm from "./AddLibraryForm";

// The Add-Library modal: a native <dialog> (showModal → ESC / top-layer / focus
// containment for free) wrapping the single-page progressive-disclosure
// AddLibraryForm. On creation, AddLibraryForm POSTs the Library, triggers a
// background scan, and invokes `onCreated` so the Admin hub closes the modal
// and reloads the list.
//
// `onClose` guards on `e.target === e.currentTarget` because FolderBrowserDialog
// renders as a nested native <dialog>; dismissing the folder picker must never
// close this parent modal.

export interface AddLibraryWizardProps {
  /** Existing library names (local + linked) used for auto-fill collision avoidance. */
  existingNames?: readonly string[];
  /** Called with the created Library after a successful Add; the hub reloads. */
  onCreated: (library: Library) => void;
  /** Close the modal without creating (ESC, backdrop, ✕, or Cancel). */
  onClose: () => void;
}

export default function AddLibraryWizard({
  existingNames = [],
  onCreated,
  onClose,
}: AddLibraryWizardProps) {
  const dialogRef = useRef<HTMLDialogElement>(null);

  // Open the native modal on mount and keep React's lifecycle in sync with the
  // dialog's own close (ESC) via onClose.
  useEffect(() => {
    const dialog = dialogRef.current;
    if (dialog && !dialog.open) dialog.showModal();
  }, []);

  return (
    <dialog
      ref={dialogRef}
      className="library-dialog"
      data-testid="add-library-dialog"
      onClose={(e) => {
        // React bubbles a nested FolderBrowserDialog's native close up to here; ignore it.
        if (e.target === e.currentTarget) onClose();
      }}
      onClick={(e) => {
        if (e.target === dialogRef.current) onClose();
      }}
    >
      <div className="library-dialog-panel">
        <header className="library-dialog-header">
          <h2 className="library-dialog-title">Add library</h2>
          <button
            className="nav-link library-dialog-close"
            type="button"
            data-testid="add-library-close"
            aria-label="Close"
            onClick={onClose}
          >
            ✕
          </button>
        </header>

        <AddLibraryForm
          variant="dialog"
          existingNames={existingNames}
          onCreated={onCreated}
        />
      </div>
    </dialog>
  );
}
