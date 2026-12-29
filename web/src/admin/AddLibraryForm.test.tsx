import { describe, it, expect, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiError } from "../api/errors";
import type { DirectoryListing, Library, ScanStatus } from "../api/types";

const { createLibrary, scanLibrary, browseDirectories } = vi.hoisted(() => ({
  createLibrary: vi.fn(),
  scanLibrary: vi.fn(),
  browseDirectories: vi.fn(),
}));

vi.mock("../api/client", async () => {
  const actual = await vi.importActual<typeof import("../api/client")>("../api/client");
  return {
    ...actual,
    apiClient: {
      createLibrary: (...a: unknown[]) => createLibrary(...a),
      scanLibrary: (...a: unknown[]) => scanLibrary(...a),
      browseDirectories: (...a: unknown[]) => browseDirectories(...a),
    },
  };
});

import AddLibraryForm, {
  defaultLibraryName,
  isValidAbsolutePath,
} from "./AddLibraryForm";
import AddLibraryWizard from "./AddLibraryWizard";

function makeLib(over: Partial<Library> = {}): Library {
  return {
    id: "lib-new",
    name: "TV",
    kind: "tv",
    rootFolders: [{ id: "r1", path: "/media/tv" }],
    ...over,
  };
}

function makeScanStatus(over: Partial<ScanStatus> = {}): ScanStatus {
  return {
    libraryId: "lib-new",
    state: "running",
    titleCount: 0,
    titlesFound: 0,
    filesFound: 0,
    ...over,
  };
}

const sampleListing: DirectoryListing = {
  path: "/media",
  parent: "/",
  roots: [
    { label: "Home", path: "/home/operator" },
    { label: "/", path: "/" },
  ],
  directories: [
    { name: "movies", path: "/media/movies", readable: true },
    { name: "tv", path: "/media/tv", readable: true },
  ],
};

beforeEach(() => {
  HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
    this.open = true;
  });
  HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
    this.open = false;
    this.dispatchEvent(new Event("close"));
  });

  createLibrary.mockReset();
  scanLibrary.mockReset();
  browseDirectories.mockReset();
  scanLibrary.mockResolvedValue(makeScanStatus());
  browseDirectories.mockResolvedValue(sampleListing);
});

describe("defaultLibraryName", () => {
  it("returns the base label for fresh kinds", () => {
    expect(defaultLibraryName("music", [])).toBe("Music");
    expect(defaultLibraryName("movie", [])).toBe("Movies");
    expect(defaultLibraryName("tv", [])).toBe("TV");
  });

  it("appends the lowest unused integer starting at 2 on collisions", () => {
    expect(defaultLibraryName("tv", ["TV"])).toBe("TV 2");
    expect(defaultLibraryName("tv", ["TV", "TV 2"])).toBe("TV 3");
    expect(defaultLibraryName("movie", ["Movies", "Movies 2", "Movies 3"])).toBe(
      "Movies 4",
    );
  });

  it("fills gaps at the lowest unused number", () => {
    expect(defaultLibraryName("tv", ["TV", "TV 3"])).toBe("TV 2");
    expect(defaultLibraryName("tv", ["TV", "TV 2", "TV 4"])).toBe("TV 3");
  });

  it("matches existing names case-insensitively and ignores surrounding whitespace", () => {
    expect(defaultLibraryName("tv", ["  tv  "])).toBe("TV 2");
    expect(defaultLibraryName("movie", ["MOVIES", "  movies 2 "])).toBe("Movies 3");
    expect(defaultLibraryName("music", ["MUSIC"])).toBe("Music 2");
  });
});

describe("isValidAbsolutePath", () => {
  it("accepts POSIX, Windows drive, and UNC absolute paths", () => {
    expect(isValidAbsolutePath("/")).toBe(true);
    expect(isValidAbsolutePath("/media")).toBe(true);
    expect(isValidAbsolutePath("/media/movies")).toBe(true);
    expect(isValidAbsolutePath("  /media/tv  ")).toBe(true);
    expect(isValidAbsolutePath("C:\\Media")).toBe(true);
    expect(isValidAbsolutePath("C:/Media")).toBe(true);
    expect(isValidAbsolutePath("d:\\")).toBe(true);
    expect(isValidAbsolutePath("\\\\nas\\media")).toBe(true);
    expect(isValidAbsolutePath("\\\\nas\\My Media\\TV")).toBe(true);
  });

  it("rejects empty and relative paths", () => {
    expect(isValidAbsolutePath("")).toBe(false);
    expect(isValidAbsolutePath("   ")).toBe(false);
    expect(isValidAbsolutePath("movies")).toBe(false);
    expect(isValidAbsolutePath("./movies")).toBe(false);
    expect(isValidAbsolutePath("../movies")).toBe(false);
    expect(isValidAbsolutePath("C:movies")).toBe(false);
    expect(isValidAbsolutePath("\\movies")).toBe(false);
    expect(isValidAbsolutePath("\\\\")).toBe(false);
    expect(isValidAbsolutePath("\\\\nas")).toBe(false);
  });
});

describe("AddLibraryForm", () => {
  it("progressively discloses name and path fields only after a kind is picked", async () => {
    const user = userEvent.setup();
    render(<AddLibraryForm onCreated={() => {}} />);

    // Initially only kind picker is shown; details are hidden and Add is disabled.
    expect(screen.getByRole("radiogroup", { name: "Library kind" })).toBeInTheDocument();
    expect(screen.getByTestId("add-library-kind-music")).toHaveAttribute(
      "aria-checked",
      "false",
    );
    expect(screen.getByTestId("add-library-kind-movie")).toHaveAttribute(
      "aria-checked",
      "false",
    );
    expect(screen.getByTestId("add-library-kind-tv")).toHaveAttribute(
      "aria-checked",
      "false",
    );
    expect(screen.queryByTestId("add-library-name-input")).not.toBeInTheDocument();
    expect(screen.queryByTestId("add-library-path-input")).not.toBeInTheDocument();
    expect(screen.queryByTestId("add-library-browse-folder")).not.toBeInTheDocument();
    expect(screen.getByTestId("add-library-submit")).toBeDisabled();

    // Selecting a kind reveals the name (auto-filled), path input, and Browse button.
    await user.click(screen.getByTestId("add-library-kind-movie"));
    expect(screen.getByTestId("add-library-kind-movie")).toHaveAttribute(
      "aria-checked",
      "true",
    );
    expect(screen.getByTestId("add-library-name-input")).toHaveValue("Movies");
    expect(screen.getByTestId("add-library-path-input")).toHaveValue("");
    expect(screen.getByTestId("add-library-browse-folder")).toBeInTheDocument();
    expect(screen.getByTestId("add-library-submit")).toBeDisabled();
  });

  it("auto-fills names on kind switch until manually edited, and resumes when cleared", async () => {
    const user = userEvent.setup();
    render(
      <AddLibraryForm existingNames={["TV", "Movies"]} onCreated={() => {}} />,
    );

    await user.click(screen.getByTestId("add-library-kind-tv"));
    expect(screen.getByTestId("add-library-name-input")).toHaveValue("TV 2");

    // Switching before manual edit updates the auto-filled name.
    await user.click(screen.getByTestId("add-library-kind-movie"));
    expect(screen.getByTestId("add-library-name-input")).toHaveValue("Movies 2");

    await user.click(screen.getByTestId("add-library-kind-music"));
    expect(screen.getByTestId("add-library-name-input")).toHaveValue("Music");

    // Manual edit locks in the custom name across subsequent kind switches.
    const nameInput = screen.getByTestId("add-library-name-input");
    await user.clear(nameInput);
    await user.type(nameInput, "Anime");
    await user.click(screen.getByTestId("add-library-kind-tv"));
    expect(nameInput).toHaveValue("Anime");

    // Clearing to empty resumes auto-fill on the next kind switch.
    await user.clear(nameInput);
    await user.click(screen.getByTestId("add-library-kind-music"));
    expect(nameInput).toHaveValue("Music");
  });

  it("keeps Add disabled until kind, non-empty name, and valid absolute path are present", async () => {
    const user = userEvent.setup();
    render(<AddLibraryForm onCreated={() => {}} />);

    const submit = screen.getByTestId("add-library-submit");
    expect(submit).toBeDisabled();

    await user.click(screen.getByTestId("add-library-kind-movie"));
    expect(submit).toBeDisabled();

    const pathInput = screen.getByTestId("add-library-path-input");
    const nameInput = screen.getByTestId("add-library-name-input");

    // Relative path keeps Add disabled.
    await user.type(pathInput, "movies/4k");
    expect(submit).toBeDisabled();

    // Absolute path enables Add.
    await user.clear(pathInput);
    await user.type(pathInput, "/media/movies");
    expect(submit).toBeEnabled();

    // Clearing name disables Add again.
    await user.clear(nameInput);
    expect(submit).toBeDisabled();

    // Restoring name re-enables Add; Windows absolute path also works.
    await user.type(nameInput, "Films");
    await user.clear(pathInput);
    await user.type(pathInput, "D:\\Films");
    expect(submit).toBeEnabled();
  });

  it("opens FolderBrowserDialog on Browse, fills path on Select, and does not close parent dialog", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    render(
      <AddLibraryWizard onCreated={() => {}} onClose={onClose} />,
    );

    await user.click(screen.getByTestId("add-library-kind-movie"));
    await user.type(screen.getByTestId("add-library-path-input"), "/media");
    await user.click(screen.getByTestId("add-library-browse-folder"));

    const browser = await screen.findByTestId("folder-browser-dialog");
    expect(browser).toBeInTheDocument();
    expect(browseDirectories).toHaveBeenCalledWith(
      { path: "/media", showHidden: false },
      expect.any(AbortSignal),
    );

    await waitFor(() =>
      expect(screen.getByTestId("folder-browser-select")).toBeEnabled(),
    );
    await user.click(screen.getByTestId("folder-browser-select"));

    // Folder browser closes, path is populated, and parent AddLibraryWizard stays open.
    await waitFor(() =>
      expect(screen.queryByTestId("folder-browser-dialog")).not.toBeInTheDocument(),
    );
    expect(screen.getByTestId("add-library-path-input")).toHaveValue("/media");
    expect(screen.getByTestId("add-library-dialog")).toBeInTheDocument();
    expect(onClose).not.toHaveBeenCalled();

    // Cancelling the nested folder browser also leaves the parent dialog open.
    await user.click(screen.getByTestId("add-library-browse-folder"));
    await screen.findByTestId("folder-browser-dialog");
    await user.click(screen.getByTestId("folder-browser-cancel"));
    await waitFor(() =>
      expect(screen.queryByTestId("folder-browser-dialog")).not.toBeInTheDocument(),
    );
    expect(screen.getByTestId("add-library-dialog")).toBeInTheDocument();
    expect(onClose).not.toHaveBeenCalled();

    // Pressing ESC on nested folder browser does not close parent dialog either.
    await user.click(screen.getByTestId("add-library-browse-folder"));
    const browserAgain = await screen.findByTestId("folder-browser-dialog");
    fireEvent(browserAgain, new Event("cancel", { cancelable: true, bubbles: true }));
    await waitFor(() =>
      expect(screen.queryByTestId("folder-browser-dialog")).not.toBeInTheDocument(),
    );
    expect(screen.getByTestId("add-library-dialog")).toBeInTheDocument();
    expect(onClose).not.toHaveBeenCalled();
  });

  it("submits via click or Enter, fires background scan, and succeeds even if scan rejects", async () => {
    const user = userEvent.setup();
    const created = makeLib({ id: "lib-42", name: "TV", kind: "tv" });
    createLibrary.mockResolvedValue(created);
    scanLibrary.mockRejectedValue(new Error("transient scan error"));
    const onCreated = vi.fn();

    render(<AddLibraryForm onCreated={onCreated} />);

    await user.click(screen.getByTestId("add-library-kind-tv"));
    await user.type(screen.getByTestId("add-library-path-input"), "/media/tv{Enter}");

    await waitFor(() =>
      expect(createLibrary).toHaveBeenCalledWith({
        name: "TV",
        kind: "tv",
        rootFolders: ["/media/tv"],
      }),
    );
    await waitFor(() => expect(scanLibrary).toHaveBeenCalledWith("lib-42"));
    expect(onCreated).toHaveBeenCalledWith(created);
    expect(screen.queryByTestId("add-library-error")).not.toBeInTheDocument();
  });

  it("resets back to initial state after creation when resetOnCreated is true", async () => {
    const user = userEvent.setup();
    const created = makeLib({ id: "lib-1", name: "Movies", kind: "movie" });
    createLibrary.mockResolvedValue(created);
    const onCreated = vi.fn();

    const { rerender } = render(
      <AddLibraryForm
        existingNames={[]}
        onCreated={onCreated}
        resetOnCreated
      />,
    );

    await user.click(screen.getByTestId("add-library-kind-movie"));
    await user.type(screen.getByTestId("add-library-path-input"), "/media/movies");
    await user.click(screen.getByTestId("add-library-submit"));

    await waitFor(() => expect(onCreated).toHaveBeenCalledWith(created));
    // Back to progressive-disclosure initial state.
    expect(screen.queryByTestId("add-library-name-input")).not.toBeInTheDocument();
    expect(screen.queryByTestId("add-library-path-input")).not.toBeInTheDocument();
    expect(screen.getByTestId("add-library-kind-movie")).toHaveAttribute(
      "aria-checked",
      "false",
    );
    expect(screen.getByTestId("add-library-submit")).toBeDisabled();

    // Parent updates existingNames with the newly created library; next pick gets "Movies 2".
    rerender(
      <AddLibraryForm
        existingNames={["Movies"]}
        onCreated={onCreated}
        resetOnCreated
      />,
    );
    await user.click(screen.getByTestId("add-library-kind-movie"));
    expect(screen.getByTestId("add-library-name-input")).toHaveValue("Movies 2");
    expect(screen.getByTestId("add-library-path-input")).toHaveValue("");
  });

  it("renders 409 FOLDER_OVERLAP inline with data-overlap without clearing fields", async () => {
    const user = userEvent.setup();
    createLibrary.mockRejectedValue(
      new ApiError(409, "FOLDER_OVERLAP", "root /films overlaps library Movies"),
    );
    const onCreated = vi.fn();

    render(<AddLibraryForm onCreated={onCreated} />);

    await user.click(screen.getByTestId("add-library-kind-movie"));
    const nameInput = screen.getByTestId("add-library-name-input");
    await user.clear(nameInput);
    await user.type(nameInput, "Films");
    await user.type(screen.getByTestId("add-library-path-input"), "/films");
    await user.click(screen.getByTestId("add-library-submit"));

    const err = await screen.findByTestId("add-library-error");
    expect(err).toHaveTextContent(/overlaps/i);
    expect(err).toHaveAttribute("data-overlap", "true");
    expect(onCreated).not.toHaveBeenCalled();
    expect(scanLibrary).not.toHaveBeenCalled();
    // User's inputs stay intact so they can fix the path.
    expect(screen.getByTestId("add-library-name-input")).toHaveValue("Films");
    expect(screen.getByTestId("add-library-path-input")).toHaveValue("/films");
  });
});
