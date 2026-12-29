import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithAuth } from "../test/renderWithAuth";
import { ApiError } from "../api/errors";
import type { Library, ScanStatus } from "../api/types";

// AdminLibrariesScreen (redesigned UI) end-to-end through the faked API client
// (the one seam): the top bar shows the library count + Add/Scan-All actions; the
// list renders each Library with its kind icon, name, and per-row controls; the
// Add-Library wizard walks kind → name → path and creates; the Edit dialog renames
// and adds a folder; the row's ⋮ menu scans and deletes (Delete via a confirmation
// modal); Scan-All triggers every row's scan; and scan polling reflects running →
// idle + counts. Scan / Full scan / Delete live inside the row's ⋮ menu, so those
// tests open the menu first. apiClient is faked at the module boundary; scan
// polling uses fake timers.

const {
  listLibraries,
  createLibrary,
  updateLibrary,
  deleteLibrary,
  scanLibrary,
  getScanStatus,
  enrichLibrary,
} = vi.hoisted(() => ({
  listLibraries: vi.fn(),
  createLibrary: vi.fn(),
  updateLibrary: vi.fn(),
  deleteLibrary: vi.fn(),
  scanLibrary: vi.fn(),
  getScanStatus: vi.fn(),
  enrichLibrary: vi.fn(),
}));

vi.mock("../api/client", async () => {
  const actual = await vi.importActual<typeof import("../api/client")>("../api/client");
  return {
    ...actual,
    apiClient: {
      listLibraries: (...a: unknown[]) => listLibraries(...a),
      createLibrary: (...a: unknown[]) => createLibrary(...a),
      updateLibrary: (...a: unknown[]) => updateLibrary(...a),
      deleteLibrary: (...a: unknown[]) => deleteLibrary(...a),
      scanLibrary: (...a: unknown[]) => scanLibrary(...a),
      getScanStatus: (...a: unknown[]) => getScanStatus(...a),
      // The Seek preview panel lives in the Edit dialog; not under test here.
      getSeekPreviews: () => Promise.reject(new Error("not under test")),
      enrichLibrary: (...a: unknown[]) => enrichLibrary(...a),
    },
  };
});

import AdminLibrariesScreen from "./AdminLibrariesScreen";
import { useLibraries } from "../browse/librariesContext";

/** Reads the app-wide Libraries list the way /libraries and the header do. */
function SharedListProbe() {
  const state = useLibraries();
  return (
    <p data-testid="shared-libraries">
      {state.status === "ready" ? state.data.map((l) => l.name).join(",") : state.status}
    </p>
  );
}

function lib(over: Partial<Library>): Library {
  return {
    id: "lib1",
    name: "Movies",
    kind: "movie",
    rootFolders: [{ id: "r1", path: "/media/movies" }],
    ...over,
  };
}
function status(over: Partial<ScanStatus>): ScanStatus {
  return {
    libraryId: "lib1",
    state: "idle",
    titleCount: 0,
    titlesFound: 0,
    filesFound: 0,
    ...over,
  };
}

// HTMLDialogElement has no jsdom implementation for showModal/close; stub them so
// the dialogs mount without throwing.
beforeEach(() => {
  HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
    this.open = true;
  });
  HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
    this.open = false;
    this.dispatchEvent(new Event("close"));
  });

  listLibraries.mockReset();
  createLibrary.mockReset();
  updateLibrary.mockReset();
  deleteLibrary.mockReset();
  scanLibrary.mockReset();
  getScanStatus.mockReset();
  enrichLibrary.mockReset();
  // Each row reads its scan status on mount; default to a settled idle so rows
  // don't start polling unless a test opts in.
  getScanStatus.mockResolvedValue(status({ state: "idle" }));
});

describe("AdminLibrariesScreen", () => {
  it("renders the count and existing libraries with a kind icon + name", async () => {
    listLibraries.mockResolvedValue([
      lib({ id: "lib1", name: "Movies", kind: "movie" }),
    ]);
    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });

    await waitFor(() =>
      expect(screen.getByTestId("admin-library-list")).toBeInTheDocument(),
    );
    expect(screen.getByTestId("admin-libraries-count")).toHaveTextContent("1 library");
    const row = screen.getByTestId("admin-library-row");
    expect(within(row).getByTestId("admin-library-name")).toHaveTextContent("Movies");
    // The kind icon renders inside the row's identity cluster.
    expect(row.querySelector(".admin-library-kind-icon")).toBeTruthy();
  });

  it("shows the call-to-action empty state with no libraries", async () => {
    listLibraries.mockResolvedValue([]);
    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await waitFor(() =>
      expect(screen.getByTestId("admin-libraries-empty")).toBeInTheDocument(),
    );
    expect(screen.getByTestId("admin-libraries-empty")).toHaveTextContent(
      /No libraries configured/i,
    );
    expect(screen.getByTestId("admin-libraries-count")).toHaveTextContent("0 libraries");
    // Scan-All is disabled with nothing to scan.
    expect(screen.getByTestId("scan-all-button")).toBeDisabled();
  });

  it("adds a library through the single-page dialog and starts a background scan", async () => {
    const user = userEvent.setup();
    listLibraries
      .mockResolvedValueOnce([])
      .mockResolvedValue([
        lib({ id: "libtv", name: "Shows", kind: "tv", rootFolders: [{ id: "r9", path: "/tv" }] }),
      ]);
    createLibrary.mockResolvedValue(lib({ id: "libtv", name: "Shows", kind: "tv" }));
    scanLibrary.mockResolvedValue(status({ libraryId: "libtv", state: "running" }));

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await waitFor(() =>
      expect(screen.getByTestId("admin-libraries-empty")).toBeInTheDocument(),
    );

    await user.click(screen.getByTestId("add-library-button"));
    // Initially only the kind picker is visible.
    expect(screen.queryByTestId("add-library-name-input")).not.toBeInTheDocument();
    // Pick TV → auto-fills "TV" and reveals name + path on the same page.
    await user.click(screen.getByTestId("add-library-kind-tv"));
    const nameInput = screen.getByTestId("add-library-name-input");
    expect(nameInput).toHaveValue("TV");
    await user.clear(nameInput);
    await user.type(nameInput, "Shows");
    await user.type(screen.getByTestId("add-library-path-input"), "/tv");
    await user.click(screen.getByTestId("add-library-submit"));

    await waitFor(() =>
      expect(createLibrary).toHaveBeenCalledWith({
        name: "Shows",
        kind: "tv",
        rootFolders: ["/tv"],
      }),
    );
    expect(scanLibrary).toHaveBeenCalledWith("libtv");
    // Dialog closes and the new library appears after reload.
    await waitFor(() =>
      expect(screen.queryByTestId("add-library-dialog")).not.toBeInTheDocument(),
    );
    await waitFor(() => expect(screen.getByText("Shows")).toBeInTheDocument());
  });

  it("auto-fills collision-free names from existing libraries and gates Add until valid", async () => {
    const user = userEvent.setup();
    listLibraries.mockResolvedValue([
      lib({ id: "lib1", name: "Movies", kind: "movie" }),
    ]);
    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await waitFor(() =>
      expect(screen.getByTestId("admin-library-row")).toBeInTheDocument(),
    );

    await user.click(screen.getByTestId("add-library-button"));
    // No kind chosen yet → Add disabled, details hidden.
    expect(screen.getByTestId("add-library-submit")).toBeDisabled();
    expect(screen.queryByTestId("add-library-name-input")).not.toBeInTheDocument();

    // Existing "Movies" library causes Movies auto-fill to pick "Movies 2".
    await user.click(screen.getByTestId("add-library-kind-movie"));
    expect(screen.getByTestId("add-library-name-input")).toHaveValue("Movies 2");
    // Still missing a valid absolute path → Add stays disabled.
    expect(screen.getByTestId("add-library-submit")).toBeDisabled();

    await user.type(screen.getByTestId("add-library-path-input"), "/media/movies-2");
    expect(screen.getByTestId("add-library-submit")).toBeEnabled();
  });

  it("renders a readable inline overlap error in the Add Library dialog (no crash)", async () => {
    const user = userEvent.setup();
    listLibraries.mockResolvedValue([]);
    createLibrary.mockRejectedValue(
      new ApiError(409, "FOLDER_OVERLAP", "root /films overlaps library Movies"),
    );

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await waitFor(() =>
      expect(screen.getByTestId("admin-libraries-empty")).toBeInTheDocument(),
    );

    await user.click(screen.getByTestId("add-library-button"));
    await user.click(screen.getByTestId("add-library-kind-movie"));
    const nameInput = screen.getByTestId("add-library-name-input");
    await user.clear(nameInput);
    await user.type(nameInput, "Films");
    await user.type(screen.getByTestId("add-library-path-input"), "/films");
    await user.click(screen.getByTestId("add-library-submit"));

    const err = await screen.findByTestId("add-library-error");
    expect(err).toHaveTextContent(/overlaps/i);
    expect(err).toHaveAttribute("data-overlap", "true");
    // Dialog stays open (not crashed).
    expect(screen.getByTestId("add-library-dialog")).toBeInTheDocument();
  });

  it("edits a library: rename and add a folder both PATCH", async () => {
    const user = userEvent.setup();
    listLibraries.mockResolvedValue([
      lib({ id: "lib1", name: "Movies", rootFolders: [{ id: "r1", path: "/media/movies" }] }),
    ]);
    updateLibrary
      .mockResolvedValueOnce(lib({ id: "lib1", name: "Films" }))
      .mockResolvedValue(
        lib({
          id: "lib1",
          name: "Films",
          rootFolders: [
            { id: "r1", path: "/media/movies" },
            { id: "r2", path: "/media/films" },
          ],
        }),
      );

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await waitFor(() =>
      expect(screen.getByTestId("admin-library-row")).toBeInTheDocument(),
    );

    await user.click(screen.getByTestId("library-menu-toggle"));
    await user.click(screen.getByTestId("edit-library-button"));
    const dialog = await screen.findByTestId("edit-library-dialog");

    // Rename.
    const nameInput = within(dialog).getByTestId("edit-library-name-input");
    await user.clear(nameInput);
    await user.type(nameInput, "Films");
    await user.click(within(dialog).getByTestId("edit-library-save-name"));
    await waitFor(() =>
      expect(updateLibrary).toHaveBeenCalledWith("lib1", { name: "Films" }),
    );

    // Add a folder.
    await user.type(
      within(dialog).getByTestId("edit-library-add-folder-input"),
      "/media/films",
    );
    await user.click(within(dialog).getByTestId("edit-library-add-folder"));
    await waitFor(() =>
      expect(updateLibrary).toHaveBeenCalledWith("lib1", {
        addRootFolders: ["/media/films"],
      }),
    );
    // The new folder shows in the dialog's roots list.
    await waitFor(() =>
      expect(within(dialog).getByTestId("edit-library-roots")).toHaveTextContent(
        "/media/films",
      ),
    );
  });

  it("deletes a library from the row ⋮ menu (confirm modal) and removes it", async () => {
    const user = userEvent.setup();
    listLibraries
      .mockResolvedValueOnce([lib({ id: "lib1", name: "Movies" })])
      .mockResolvedValue([]);
    deleteLibrary.mockResolvedValue(undefined);

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await waitFor(() =>
      expect(screen.getByTestId("admin-library-row")).toBeInTheDocument(),
    );

    // Open the row's ⋮ menu and choose Delete → a confirmation modal appears.
    await user.click(screen.getByTestId("library-menu-toggle"));
    await user.click(screen.getByTestId("delete-library-button"));
    const dialog = await screen.findByTestId("confirm-dialog");
    expect(within(dialog).getByTestId("confirm-dialog-message")).toHaveTextContent(
      /Delete .*Movies.* and its catalog/i,
    );

    await user.click(within(dialog).getByTestId("confirm-dialog-confirm"));

    await waitFor(() => expect(deleteLibrary).toHaveBeenCalledWith("lib1"));
    await waitFor(() =>
      expect(screen.getByTestId("admin-libraries-empty")).toBeInTheDocument(),
    );
  });

  it("refreshes the shared Libraries list after a create, rename and delete (R05-13)", async () => {
    const user = userEvent.setup();
    let server = [lib({ id: "lib1", name: "Movies" })];
    listLibraries.mockImplementation(async () => server);
    createLibrary.mockImplementation(async () => {
      server = [...server, lib({ id: "libtv", name: "Shows", kind: "tv" })];
      return server[server.length - 1];
    });
    updateLibrary.mockImplementation(async () => {
      server = server.map((l) => (l.id === "lib1" ? { ...l, name: "Films" } : l));
      return server[0];
    });
    deleteLibrary.mockImplementation(async () => {
      server = server.filter((l) => l.id !== "libtv");
    });

    renderWithAuth(
      <>
        <AdminLibrariesScreen />
        <SharedListProbe />
      </>,
      { initialEntries: ["/admin"] },
    );
    await waitFor(() => expect(screen.getByTestId("shared-libraries")).toHaveTextContent("Movies"));

    // Create via the single-page Add Library dialog.
    await user.click(screen.getByTestId("add-library-button"));
    await user.click(await screen.findByTestId("add-library-kind-tv"));
    const addName = screen.getByTestId("add-library-name-input");
    await user.clear(addName);
    await user.type(addName, "Shows");
    await user.type(screen.getByTestId("add-library-path-input"), "/tv");
    await user.click(screen.getByTestId("add-library-submit"));
    await waitFor(() =>
      expect(screen.getByTestId("shared-libraries")).toHaveTextContent("Movies,Shows"),
    );

    // Rename.
    await user.click(screen.getAllByTestId("library-menu-toggle")[0]);
    await user.click(screen.getByTestId("edit-library-button"));
    const name = await screen.findByTestId("edit-library-name-input");
    await user.clear(name);
    await user.type(name, "Films");
    await user.click(screen.getByTestId("edit-library-save-name"));
    await waitFor(() =>
      expect(screen.getByTestId("shared-libraries")).toHaveTextContent("Films,Shows"),
    );
    await user.click(screen.getByTestId("edit-library-close"));

    // Delete.
    await user.click(screen.getAllByTestId("library-menu-toggle")[1]);
    await user.click(screen.getByTestId("delete-library-button"));
    const dialog = await screen.findByTestId("confirm-dialog");
    await user.click(within(dialog).getByTestId("confirm-dialog-confirm"));
    await waitFor(() => expect(screen.getByTestId("shared-libraries")).toHaveTextContent(/^Films$/));
  });

  it("keeps the other rows mounted while the list reloads after a delete (R02-09)", async () => {
    const user = userEvent.setup();
    listLibraries
      .mockResolvedValueOnce([
        lib({ id: "lib1", name: "Movies" }),
        lib({ id: "lib2", name: "Shows", kind: "show" }),
      ])
      .mockResolvedValue([lib({ id: "lib1", name: "Movies" })]);
    deleteLibrary.mockResolvedValue(undefined);

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await waitFor(() => expect(screen.getAllByTestId("admin-library-row")).toHaveLength(2));
    const movies = screen.getAllByTestId("admin-library-row")[0];
    await waitFor(() => expect(getScanStatus).toHaveBeenCalledTimes(2));

    await user.click(screen.getAllByTestId("library-menu-toggle")[1]);
    await user.click(screen.getByTestId("delete-library-button"));
    const dialog = await screen.findByTestId("confirm-dialog");
    await user.click(within(dialog).getByTestId("confirm-dialog-confirm"));

    await waitFor(() => expect(screen.getAllByTestId("admin-library-row")).toHaveLength(1));
    // Same DOM node, and no second status read: the survivor was never remounted.
    expect(screen.getByTestId("admin-library-row")).toBe(movies);
    expect(getScanStatus).toHaveBeenCalledTimes(2);
  });

  it("Cancel on the delete confirmation keeps the library", async () => {
    const user = userEvent.setup();
    listLibraries.mockResolvedValue([lib({ id: "lib1", name: "Movies" })]);

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await waitFor(() =>
      expect(screen.getByTestId("admin-library-row")).toBeInTheDocument(),
    );

    await user.click(screen.getByTestId("library-menu-toggle"));
    await user.click(screen.getByTestId("delete-library-button"));
    const dialog = await screen.findByTestId("confirm-dialog");
    await user.click(within(dialog).getByTestId("confirm-dialog-cancel"));

    await waitFor(() =>
      expect(screen.queryByTestId("confirm-dialog")).not.toBeInTheDocument(),
    );
    expect(deleteLibrary).not.toHaveBeenCalled();
    expect(screen.getByTestId("admin-library-row")).toBeInTheDocument();
  });

  it("Refresh missing metadata starts a `missing` pass with no dialog", async () => {
    const user = userEvent.setup();
    listLibraries.mockResolvedValue([lib({ id: "lib1", name: "Movies" })]);
    enrichLibrary.mockResolvedValue({ libraryId: "lib1", running: true, started: true });

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await waitFor(() =>
      expect(screen.getByTestId("admin-library-row")).toBeInTheDocument(),
    );

    await user.click(screen.getByTestId("library-menu-toggle"));
    await user.click(screen.getByTestId("refresh-missing-button"));

    await waitFor(() =>
      expect(enrichLibrary).toHaveBeenCalledWith("lib1", { mode: "missing" }),
    );
    expect(screen.queryByTestId("confirm-dialog")).not.toBeInTheDocument();
  });

  it("Refresh missing metadata shows an already-running message on started:false", async () => {
    const user = userEvent.setup();
    listLibraries.mockResolvedValue([lib({ id: "lib1", name: "Movies" })]);
    enrichLibrary.mockResolvedValue({ libraryId: "lib1", running: true, started: false });

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await waitFor(() =>
      expect(screen.getByTestId("admin-library-row")).toBeInTheDocument(),
    );

    await user.click(screen.getByTestId("library-menu-toggle"));
    await user.click(screen.getByTestId("refresh-missing-button"));

    const err = await screen.findByTestId("admin-action-error");
    expect(err).toHaveTextContent(/already running/i);
  });

  it("Refresh missing metadata shows a readable error on request failure", async () => {
    const user = userEvent.setup();
    listLibraries.mockResolvedValue([lib({ id: "lib1", name: "Movies" })]);
    enrichLibrary.mockRejectedValue(new ApiError(503, "ENRICH_UNAVAILABLE", "no worker running"));

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await waitFor(() =>
      expect(screen.getByTestId("admin-library-row")).toBeInTheDocument(),
    );

    await user.click(screen.getByTestId("library-menu-toggle"));
    await user.click(screen.getByTestId("refresh-missing-button"));

    const err = await screen.findByTestId("admin-action-error");
    expect(err).toHaveTextContent(/no worker running/i);
  });

  it("Refresh all metadata opens a confirm dialog and calls with mode full only on confirm", async () => {
    const user = userEvent.setup();
    listLibraries.mockResolvedValue([lib({ id: "lib1", name: "Movies" })]);
    enrichLibrary.mockResolvedValue({ libraryId: "lib1", running: true, started: true });

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await waitFor(() =>
      expect(screen.getByTestId("admin-library-row")).toBeInTheDocument(),
    );

    await user.click(screen.getByTestId("library-menu-toggle"));
    await user.click(screen.getByTestId("refresh-all-button"));
    const dialog = await screen.findByTestId("confirm-dialog");
    expect(within(dialog).getByTestId("confirm-dialog-message")).toHaveTextContent(
      /Movies/,
    );
    expect(enrichLibrary).not.toHaveBeenCalled();

    await user.click(within(dialog).getByTestId("confirm-dialog-confirm"));
    await waitFor(() =>
      expect(enrichLibrary).toHaveBeenCalledWith("lib1", { mode: "full" }),
    );
  });

  it("keeps the refresh-all dialog busy until the POST resolves, and disables the refresh items meanwhile (R02-16)", async () => {
    const user = userEvent.setup();
    listLibraries.mockResolvedValue([lib({ id: "lib1", name: "Movies" })]);
    let finish!: (v: unknown) => void;
    enrichLibrary.mockReturnValue(
      new Promise((res) => {
        finish = res;
      }),
    );

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await waitFor(() =>
      expect(screen.getByTestId("admin-library-row")).toBeInTheDocument(),
    );

    await user.click(screen.getByTestId("library-menu-toggle"));
    await user.click(screen.getByTestId("refresh-all-button"));
    const dialog = await screen.findByTestId("confirm-dialog");
    await user.click(within(dialog).getByTestId("confirm-dialog-confirm"));

    expect(within(screen.getByTestId("confirm-dialog")).getByTestId("confirm-dialog-confirm")).toHaveTextContent("Starting…");
    await user.click(screen.getByTestId("library-menu-toggle"));
    expect(screen.getByTestId("refresh-missing-button")).toBeDisabled();
    expect(screen.getByTestId("refresh-all-button")).toBeDisabled();

    finish({ libraryId: "lib1", running: true, started: true });
    await waitFor(() => expect(screen.queryByTestId("confirm-dialog")).toBeNull());
  });

  it("Cancel on the refresh-all confirmation calls nothing", async () => {
    const user = userEvent.setup();
    listLibraries.mockResolvedValue([lib({ id: "lib1", name: "Movies" })]);

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await waitFor(() =>
      expect(screen.getByTestId("admin-library-row")).toBeInTheDocument(),
    );

    await user.click(screen.getByTestId("library-menu-toggle"));
    await user.click(screen.getByTestId("refresh-all-button"));
    const dialog = await screen.findByTestId("confirm-dialog");
    await user.click(within(dialog).getByTestId("confirm-dialog-cancel"));

    await waitFor(() =>
      expect(screen.queryByTestId("confirm-dialog")).not.toBeInTheDocument(),
    );
    expect(enrichLibrary).not.toHaveBeenCalled();
  });
});

describe("AdminLibrariesScreen scan controls (fake timers)", () => {
  // Under fake timers, Testing Library's waitFor can't be used (it relies on
  // real timers), so we flush microtasks explicitly after each fake tick and
  // give userEvent the timer-advance shim for its internal delays.
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  async function flush() {
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
  }

  it("incremental scan trigger sets running, then polling reflects idle + counts", async () => {
    listLibraries.mockResolvedValue([lib({ id: "lib1", name: "Movies" })]);
    getScanStatus
      .mockResolvedValueOnce(status({ state: "idle" }))
      .mockResolvedValue(status({ state: "idle", titleCount: 4 }));
    scanLibrary.mockResolvedValue(status({ state: "running" }));

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await flush();
    expect(screen.getByTestId("scan-status")).toBeInTheDocument();

    // Scan lives in the row's ⋮ menu; open it, then trigger (the pick closes it).
    fireEvent.click(screen.getByTestId("library-menu-toggle"));
    fireEvent.click(screen.getByTestId("scan-button"));
    await flush();
    expect(scanLibrary).toHaveBeenCalledWith("lib1", { mode: "incremental" });
    expect(screen.getByTestId("scan-status")).toHaveAttribute("data-state", "running");

    // Reopen the menu: the scan controls stay disabled for the whole running scan.
    fireEvent.click(screen.getByTestId("library-menu-toggle"));
    expect(screen.getByTestId("scan-button")).toBeDisabled();
    expect(screen.getByTestId("full-scan-button")).toBeDisabled();

    await act(async () => {
      vi.advanceTimersByTime(1500);
    });
    await flush();
    expect(screen.getByTestId("scan-status")).toHaveAttribute("data-state", "idle");
    expect(screen.getByTestId("scan-title-count")).toHaveTextContent("4");
    expect(screen.getByTestId("scan-counts")).toHaveTextContent("4 titles");
    // Menu is still open; the controls are re-enabled once the scan settles.
    expect(screen.getByTestId("scan-button")).toBeEnabled();
    expect(screen.getByTestId("full-scan-button")).toBeEnabled();
  });

  it("refresh actions are disabled while a scan runs", async () => {
    listLibraries.mockResolvedValue([lib({ id: "lib1", name: "Movies" })]);
    getScanStatus.mockResolvedValue(status({ state: "idle" }));
    scanLibrary.mockResolvedValue(status({ state: "running" }));

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await flush();

    fireEvent.click(screen.getByTestId("library-menu-toggle"));
    fireEvent.click(screen.getByTestId("scan-button"));
    await flush();
    expect(screen.getByTestId("scan-status")).toHaveAttribute("data-state", "running");

    // Reopen the menu: the refresh actions stay disabled for the whole running scan,
    // same as Scan / Full scan.
    fireEvent.click(screen.getByTestId("library-menu-toggle"));
    expect(screen.getByTestId("refresh-missing-button")).toBeDisabled();
    expect(screen.getByTestId("refresh-all-button")).toBeDisabled();
  });

  it("starting a Scan clears a stale refresh 'already running' message", async () => {
    listLibraries.mockResolvedValue([lib({ id: "lib1", name: "Movies" })]);
    getScanStatus.mockResolvedValue(status({ state: "idle" }));
    enrichLibrary.mockResolvedValue({ libraryId: "lib1", running: true, started: false });
    scanLibrary.mockResolvedValue(status({ state: "running" }));

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await flush();

    fireEvent.click(screen.getByTestId("library-menu-toggle"));
    fireEvent.click(screen.getByTestId("refresh-missing-button"));
    await flush();
    expect(screen.getByTestId("admin-action-error")).toHaveTextContent(/already running/i);

    fireEvent.click(screen.getByTestId("library-menu-toggle"));
    fireEvent.click(screen.getByTestId("scan-button"));
    await flush();
    expect(screen.queryByTestId("admin-action-error")).not.toBeInTheDocument();
  });

  it("full scan hits the full endpoint", async () => {
    listLibraries.mockResolvedValue([lib({ id: "lib1", name: "Movies" })]);
    getScanStatus.mockResolvedValue(status({ state: "idle" }));
    scanLibrary.mockResolvedValue(status({ state: "idle", titleCount: 1 }));

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await flush();
    expect(screen.getByTestId("scan-status")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("library-menu-toggle"));
    expect(screen.getByTestId("full-scan-button")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("full-scan-button"));
    await flush();
    expect(scanLibrary).toHaveBeenCalledWith("lib1", { mode: "full" });
  });

  it("Scan All Libraries triggers an incremental scan on every row", async () => {
    listLibraries.mockResolvedValue([
      lib({ id: "lib1", name: "Movies" }),
      lib({ id: "lib2", name: "Shows", kind: "tv", rootFolders: [{ id: "r2", path: "/tv" }] }),
    ]);
    getScanStatus.mockResolvedValue(status({ state: "idle" }));
    scanLibrary.mockResolvedValue(status({ state: "running" }));

    renderWithAuth(<AdminLibrariesScreen />, { initialEntries: ["/admin"] });
    await flush();
    expect(screen.getAllByTestId("admin-library-row")).toHaveLength(2);

    fireEvent.click(screen.getByTestId("scan-all-button"));
    await flush();
    expect(scanLibrary).toHaveBeenCalledWith("lib1", { mode: "incremental" });
    expect(scanLibrary).toHaveBeenCalledWith("lib2", { mode: "incremental" });
  });
});
