import { test, expect } from "@playwright/test";

// End-to-end auth + first-run flow against the REAL embedded Go server (issue
// 02 acceptance criteria). This is a SERIAL describe because it owns the single
// booted server's one-time first-run state: the first test creates the Admin
// (no claim token: localhost is a local origin, ADR-0072), closing setup
// permanently for that process, then
// later tests log that Admin in and out. Token/media-cookie wiring on the server
// side is covered by the Go tests; here we focus on the browser auth flows.
//
// The filename's 00- prefix is load-bearing: specs run alphabetically (one
// worker), and every OTHER spec's beforeAll creates the first Admin via the API
// (ensureAdmin), which closes setup permanently. This spec must run FIRST or
// the setup screen never appears. On a REUSED dev server that is already set
// up (reuseExistingServer), the first test skips instead of failing.

const ADMIN_USER = "operator";
const ADMIN_PASS = "correct horse battery staple";

test.describe.serial("first-run, login, logout, and the 401 path", () => {
  test("fresh server: setup creates the first Admin, lands logged in, and survives reload", async ({ page, request }) => {
    // A reused (already-set-up) dev server can't show the one-time setup flow —
    // skip rather than fail; a fresh boot always runs this.
    const info = await (await request.get("/api/v1/server")).json();
    test.skip(!info.setupRequired, "server already set up (reused dev server)");

    await page.goto("/");

    // The boot gate read setupRequired=true and routed to setup.
    await expect(page.getByTestId("setup-screen")).toBeVisible();

    // The e2e server is reached from localhost, a local origin (ADR-0072), so the
    // form asks for no claim token.
    await expect(page.getByTestId("setup-claim-token")).toHaveCount(0);
    await page.getByTestId("setup-username").fill(ADMIN_USER);
    await page.getByTestId("setup-password").fill(ADMIN_PASS);
    await page.getByTestId("setup-submit").click();

    // The e2e server pre-seeds enrichment consent (boot-server.mjs), so the
    // metadata step is skipped and onboarding advances straight to Step 3:
    // Add Libraries. Click Done (0 libraries added) to finish onboarding and
    // enter the app without polluting downstream specs' library state.
    await expect(page.getByTestId("setup-libraries-step")).toBeVisible();
    await expect(page.getByTestId("add-library-kind-picker")).toBeVisible();
    await page.getByTestId("setup-libraries-done").click();

    await expect(page.getByTestId("home-screen")).toBeVisible();
    await expect(page.getByTestId("current-user")).toHaveText(ADMIN_USER);
    // Admin role → the admin-only link is visible (role gate), and /admin loads.
    // The link lives in the account (username) dropdown.
    await page.getByTestId("user-menu-toggle").click();
    await expect(page.getByTestId("admin-link")).toBeVisible();
    await page.getByTestId("admin-link").click();
    await expect(page.getByTestId("admin-screen")).toBeVisible();

    // Session survives a reload (token restored from storage) — still on an
    // authed screen, not bounced to login.
    await page.goto("/");
    await page.reload();
    await expect(page.getByTestId("home-screen")).toBeVisible();
    await expect(page.getByTestId("current-user")).toHaveText(ADMIN_USER);
  });

  test("setup screen is not shown once an Admin exists", async ({ page }) => {
    // Visiting /setup post-bootstrap redirects to /login (we are logged out in a
    // fresh context here — no stored token).
    await page.goto("/setup");
    await expect(page.getByTestId("login-screen")).toBeVisible();
  });

  test("logout clears the session and returns to login; returning login works", async ({ page }) => {
    // Log in fresh in this context.
    await page.goto("/login");
    await expect(page.getByTestId("login-screen")).toBeVisible();
    await page.getByTestId("login-username").fill(ADMIN_USER);
    await page.getByTestId("login-password").fill(ADMIN_PASS);
    await page.getByTestId("login-submit").click();
    await expect(page.getByTestId("home-screen")).toBeVisible();

    // The media cookie was set by the server at login.
    const cookies = await page.context().cookies();
    expect(cookies.some((c) => c.name === "ms_media_plain" && c.value.length > 0)).toBeTruthy();

    // Logout → back to login, and the media cookie is cleared. Sign out lives in
    // the account (username) dropdown.
    await page.getByTestId("user-menu-toggle").click();
    await page.getByTestId("logout-button").click();
    await expect(page.getByTestId("login-screen")).toBeVisible();
    const afterLogout = await page.context().cookies();
    expect(afterLogout.some((c) => c.name === "ms_media_plain" && c.value.length > 0)).toBeFalsy();

    // Returning login from the same screen lands back on Home.
    await page.getByTestId("login-username").fill(ADMIN_USER);
    await page.getByTestId("login-password").fill(ADMIN_PASS);
    await page.getByTestId("login-submit").click();
    await expect(page.getByTestId("home-screen")).toBeVisible();
  });

  test("a wrong password surfaces the API error and stays on login", async ({ page }) => {
    await page.goto("/login");
    await page.getByTestId("login-username").fill(ADMIN_USER);
    await page.getByTestId("login-password").fill("not the password");
    await page.getByTestId("login-submit").click();
    await expect(page.getByTestId("login-error")).toBeVisible();
    await expect(page.getByTestId("login-screen")).toBeVisible();
  });

  test("a stale/garbage token (401) clears the session and routes to login", async ({ page }) => {
    // Seed an optimistic session with a token the server will reject. On load the
    // provider restores it, then verifySession() 401s → global handler clears it
    // → the guard redirects to /login (PRD user story 5).
    await page.goto("/login");
    await page.evaluate(() => {
      localStorage.setItem("obelo.token", "garbage-revoked-token");
      localStorage.setItem(
        "obelo.user",
        JSON.stringify({ id: "x", username: "ghost", role: "admin" }),
      );
    });
    await page.goto("/");
    // The 401 tears the session down; we land on login, not Home.
    await expect(page.getByTestId("login-screen")).toBeVisible();
    await expect(page.getByTestId("home-screen")).toHaveCount(0);
  });
});
