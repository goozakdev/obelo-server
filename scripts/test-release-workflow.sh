#!/bin/sh
# Validate .github/workflows/release.yml, .github/workflows/windows.yml, and
# .github/workflows/check.yml: YAML syntax, job DAG, output/step-id wiring,
# artifact names, least-privilege permissions, pinned SHA256 digests, secret
# consistency, and 1:1 CLI invocations against packaging scripts.
set -eu

repo_root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)

ruby -ryaml - "$repo_root" <<'RB'
require "yaml"
require "pathname"

root = Pathname.new(ARGV[0])
errors = []

def check(errors, cond, msg)
  errors << msg unless cond
end

def load_workflow(path, errors)
  raw = path.read(encoding: "UTF-8")
  # YAML 1.1 treats bare `on:` as boolean true in Ruby's Psych unless inspected carefully.
  data = YAML.safe_load(raw, permitted_classes: [Symbol], aliases: true)
  check(errors, data.is_a?(Hash), "#{path}: root YAML must be a mapping")
  [raw, data]
rescue StandardError => e
  errors << "#{path}: YAML parse error: #{e.message}"
  [nil, nil]
end

release_path = root / ".github/workflows/release.yml"
windows_path = root / ".github/workflows/windows.yml"
check_path = root / ".github/workflows/check.yml"

release_raw, release = load_workflow(release_path, errors)
windows_raw, windows = load_workflow(windows_path, errors)
_, check_wf = load_workflow(check_path, errors)

unless errors.empty?
  errors.each { |e| warn "FAIL: #{e}" }
  exit 1
end

# Helper to read the `on:` key regardless of YAML 1.1 boolean-key quirk.
def on_section(wf)
  wf["on"] || wf[true]
end

# ----------------------------------------------------------------------------
# 1. release.yml triggers and least-privilege permissions
# ----------------------------------------------------------------------------
rel_on = on_section(release)
check(errors, rel_on.is_a?(Hash), "release.yml: missing `on` triggers")
check(errors, rel_on.dig("push", "tags") == ["v*"], "release.yml: expected on.push.tags == ['v*']")
check(errors, rel_on.key?("workflow_dispatch"), "release.yml: missing on.workflow_dispatch")

check(errors, release["permissions"] == { "contents" => "read" },
      "release.yml: workflow-level permissions must be {contents: read}, got #{release['permissions'].inspect}")

jobs = release["jobs"]
check(errors, jobs.is_a?(Hash), "release.yml: missing jobs mapping")

expected_jobs = %w[
  check
  build-archives
  package-linux
  package-windows
  package-macos
  publish
  update-homebrew-tap
  build-docker
  publish-docker
]
check(errors, jobs.keys == expected_jobs,
      "release.yml: expected jobs #{expected_jobs.inspect}, got #{jobs.keys.inspect}")

# Verify permissions per job: only `publish` requests `contents: write`, and
# only `build-docker` / `publish-docker` request `packages: write`.
jobs.each do |jname, jdef|
  perms = jdef["permissions"]
  if jname == "publish"
    check(errors, perms == { "contents" => "write" },
          "release.yml: publish job must set permissions: {contents: write}, got #{perms.inspect}")
  elsif jname == "build-docker" || jname == "publish-docker"
    check(errors, perms == { "contents" => "read", "packages" => "write" },
          "release.yml: #{jname} job must set permissions: {contents: read, packages: write}, got #{perms.inspect}")
  else
    check(errors, perms.nil? || (perms["contents"] != "write" && perms["packages"] != "write"),
          "release.yml: job '#{jname}' must not grant contents: write or packages: write")
  end
end

# ----------------------------------------------------------------------------
# 2. Job DAG (`needs`), runners, and reusable workflow call
# ----------------------------------------------------------------------------
check(errors, jobs.dig("check", "uses") == "./.github/workflows/check.yml",
      "release.yml: check job must call ./.github/workflows/check.yml")
check(errors, jobs.dig("check", "secrets") == "inherit",
      "release.yml: check job must pass secrets: inherit")
check(errors, on_section(check_wf).key?("workflow_call"),
      "check.yml: must expose workflow_call trigger for release.yml")

def normalize_needs(val)
  case val
  when nil then []
  when String then [val]
  when Array then val
  else []
  end
end

expected_needs = {
  "check" => [],
  "build-archives" => ["check"],
  "package-linux" => ["build-archives"],
  "package-windows" => ["build-archives"],
  "package-macos" => ["build-archives"],
  "publish" => %w[build-archives package-linux package-windows package-macos],
  "update-homebrew-tap" => %w[build-archives publish],
  "build-docker" => %w[build-archives publish],
  "publish-docker" => %w[build-archives build-docker],
}
expected_needs.each do |jname, want|
  got = normalize_needs(jobs.dig(jname, "needs"))
  check(errors, got == want, "release.yml: job '#{jname}' needs expected #{want.inspect}, got #{got.inspect}")
end

expected_runners = {
  "build-archives" => "ubuntu-latest",
  "package-linux" => "ubuntu-latest",
  "package-windows" => "windows-latest",
  "package-macos" => "macos-15",
  "publish" => "ubuntu-latest",
  "update-homebrew-tap" => "ubuntu-latest",
  "build-docker" => "${{ matrix.runner }}",
  "publish-docker" => "ubuntu-latest",
}
expected_runners.each do |jname, want_runner|
  got_runner = jobs.dig(jname, "runs-on")
  check(errors, got_runner == want_runner,
        "release.yml: job '#{jname}' runs-on expected '#{want_runner}', got '#{got_runner}'")
end

# ----------------------------------------------------------------------------
# 3. Validate every needs.<job>.outputs.<key> and steps.<id>.outputs.<key>
# ----------------------------------------------------------------------------
jobs.each do |jname, jdef|
  jyaml = jdef.to_yaml
  declared_needs = normalize_needs(jdef["needs"])
  step_ids = (jdef["steps"] || []).map { |s| s["id"] }.compact

  jyaml.scan(/needs\.([A-Za-z0-9_-]+)\.outputs\.([A-Za-z0-9_-]+)/).each do |ref_job, ref_out|
    check(errors, declared_needs.include?(ref_job),
          "release.yml: job '#{jname}' references needs.#{ref_job}.outputs.#{ref_out} but does not list '#{ref_job}' in needs")
    target_outputs = jobs.dig(ref_job, "outputs") || {}
    check(errors, target_outputs.key?(ref_out),
          "release.yml: job '#{jname}' references undefined output '#{ref_out}' on job '#{ref_job}'")
  end

  jyaml.scan(/steps\.([A-Za-z0-9_-]+)\.outputs\.([A-Za-z0-9_-]+)/).each do |ref_step, ref_out|
    check(errors, step_ids.include?(ref_step),
          "release.yml: job '#{jname}' references steps.#{ref_step}.outputs.#{ref_out} but no step has id '#{ref_step}'")
    step = (jdef["steps"] || []).find { |s| s["id"] == ref_step }
    check(errors, step && step["run"].to_s.include?("#{ref_out}="),
          "release.yml: job '#{jname}' step '#{ref_step}' does not write '#{ref_out}=' to GITHUB_OUTPUT")
  end
end

# ----------------------------------------------------------------------------
# 4. Validate artifact upload/download wiring
# ----------------------------------------------------------------------------
uploaded = {}
downloaded = Hash.new { |h, k| h[k] = [] }

jobs.each do |jname, jdef|
  (jdef["steps"] || []).each do |step|
    uses = step["uses"].to_s
    art_name = step.dig("with", "name")
    if uses.start_with?("actions/upload-artifact@")
      uploaded[art_name] = jname if art_name
    elsif uses.start_with?("actions/download-artifact@")
      downloaded[art_name] << jname if art_name
    end
  end
end

[
  "archives",
  "linux-packages",
  "windows-installer",
  "macos-installer",
  "release-artifacts",
  "docker-digest-${{ matrix.arch }}",
].each do |art|
  check(errors, uploaded.key?(art), "release.yml: missing upload-artifact for '#{art}'")
end
downloaded.each do |art, consumers|
  check(errors, uploaded.key?(art),
        "release.yml: jobs #{consumers.inspect} download unknown artifact '#{art}'")
end
%w[archives linux-packages windows-installer macos-installer].each do |art|
  check(errors, downloaded[art].include?("publish"),
        "release.yml: publish job must download artifact '#{art}'")
end

# ----------------------------------------------------------------------------
# 5. Validate env vars, pinned SHA256 hashes, and RCODESIGN_* regression guard
# ----------------------------------------------------------------------------
jobs.each do |jname, jdef|
  (jdef["env"] || {}).each do |k, v|
    check(errors, !k.start_with?("RCODESIGN_"),
          "release.yml: job '#{jname}' defines forbidden env var '#{k}' (rcodesign rejects unknown RCODESIGN_* vars)")
    if k.end_with?("_SHA256") && !(v.is_a?(String) && v.start_with?("${{"))
      check(errors, v.is_a?(String) && v.match?(/\A[0-9a-f]{64}\z/),
            "release.yml: job '#{jname}' env #{k} must be a 64-char lowercase hex sha256, got #{v.inspect}")
    end
  end
end

check(errors, jobs.dig("package-linux", "env", "NFPM_URL") ==
      "https://github.com/goreleaser/nfpm/releases/download/v2.49.2/nfpm_2.49.2_Linux_x86_64.tar.gz",
      "release.yml: package-linux NFPM_URL mismatch")
check(errors, jobs.dig("package-linux", "env", "NFPM_SHA256") ==
      "494554fc9105c0bcea5c5e8e6cb9b4ac155ff5b22f27501c9e9e8d8803ca1c15",
      "release.yml: package-linux NFPM_SHA256 mismatch")

# Apple secrets must match across build-archives, package-macos, and package-macos-dmg.sh.
apple_secrets = %w[
  OBELO_APPLE_P12_BASE64
  OBELO_APPLE_P12_PASSWORD
  OBELO_APPLE_API_KEY_P8_BASE64
  OBELO_APPLE_API_KEY_ID
  OBELO_APPLE_API_ISSUER_ID
]
macos_script = (root / "scripts/package-macos-dmg.sh").read(encoding: "UTF-8")
apple_secrets.each do |sec|
  check(errors, jobs.dig("build-archives", "env", sec) == "${{ secrets.#{sec} }}",
        "release.yml: build-archives missing secret env #{sec}")
  check(errors, jobs.dig("package-macos", "env", sec) == "${{ secrets.#{sec} }}",
        "release.yml: package-macos missing secret env #{sec}")
  check(errors, macos_script.include?(sec),
        "scripts/package-macos-dmg.sh does not reference #{sec}")
end

# ----------------------------------------------------------------------------
# 6. Cross-check 1:1 CLI invocations against packaging scripts
# ----------------------------------------------------------------------------
def job_script_text(job)
  (job["steps"] || []).map { |s| s["run"].to_s }.join("\n")
end

build_sh = job_script_text(jobs["build-archives"])
linux_sh = job_script_text(jobs["package-linux"])
win_sh = job_script_text(jobs["package-windows"])
mac_sh = job_script_text(jobs["package-macos"])
pub_sh = job_script_text(jobs["publish"])
tap_sh = job_script_text(jobs["update-homebrew-tap"])
build_docker_sh = job_script_text(jobs["build-docker"])
pub_docker_sh = job_script_text(jobs["publish-docker"])

check(errors, build_sh.include?('scripts/package-release.sh "$RELEASE_VERSION" "${target%/*}" "${target#*/}" dist'),
      "release.yml: build-archives package-release.sh invocation mismatch")
%w[linux/amd64 linux/arm64 darwin/arm64 darwin/amd64 windows/amd64 windows/arm64].each do |target|
  check(errors, build_sh.include?(target),
        "release.yml: build-archives missing target #{target}")
end
check(errors, linux_sh.include?('scripts/package-linux-pkgs.sh "$RELEASE_VERSION" "$arch" "$bin" dist-linux'),
      "release.yml: package-linux package-linux-pkgs.sh invocation mismatch")
check(errors, linux_sh.include?("shellcheck -s sh"),
      "release.yml: package-linux missing shellcheck verification")
check(errors, linux_sh.include?("scripts/test-install-sh.sh"),
      "release.yml: package-linux missing scripts/test-install-sh.sh")
check(errors, linux_sh.include?("scripts/test-homebrew-formula.sh"),
      "release.yml: package-linux missing scripts/test-homebrew-formula.sh")
check(errors, linux_sh.include?("dpkg-deb --info") && linux_sh.include?("dpkg-deb --contents"),
      "release.yml: package-linux missing dpkg-deb verification")

check(errors, win_sh.include?("core.autocrlf false") && win_sh.include?("core.eol lf"),
      "release.yml: package-windows must configure git core.autocrlf=false and core.eol=lf")
check(errors, win_sh.include?('scripts\package-windows-installer.ps1') &&
      win_sh.include?("-Version $env:RELEASE_VERSION") &&
      win_sh.include?("-Arch $arch") &&
      win_sh.include?("-ArchivePath $archive") &&
      win_sh.include?('-OutDir "dist-windows"') &&
      win_sh.include?('"amd64", "arm64"'),
      "release.yml: package-windows package-windows-installer.ps1 invocation mismatch")

check(errors, mac_sh.include?("swift test"),
      "release.yml: package-macos missing swift test")
check(errors, mac_sh.include?("brew install create-dmg"),
      "release.yml: package-macos missing brew install create-dmg")
check(errors, mac_sh.include?("scripts/package-macos-dmg.sh") &&
      mac_sh.include?('archives/obelo_${RELEASE_VERSION}_darwin_${arch}.tar.gz') &&
      mac_sh.include?("dist-macos") &&
      mac_sh.include?("for arch in arm64 amd64"),
      "release.yml: package-macos package-macos-dmg.sh invocation mismatch")
check(errors, jobs.dig("package-macos", "env", "OBELO_CREATE_DMG_SKIP_JENKINS") == "1",
      "release.yml: package-macos should set OBELO_CREATE_DMG_SKIP_JENKINS=1 for headless CI")

check(errors, pub_sh.include?("LC_ALL=C sort") && pub_sh.include?("sha256sum -c SHA256SUMS"),
      "release.yml: publish must deterministically sort and verify SHA256SUMS")
check(errors, pub_sh.include?("gh release create") && pub_sh.include?('--repo "$GITHUB_REPOSITORY"') && pub_sh.include?("--generate-notes") && pub_sh.include?("--verify-tag"),
      "release.yml: publish missing gh release create --repo \"$GITHUB_REPOSITORY\" --generate-notes --verify-tag")
%w[*.tar.gz *.zip *.exe *.dmg *.deb *.rpm SHA256SUMS].each do |glob|
  check(errors, pub_sh.include?("dist/#{glob}"),
        "release.yml: publish gh release create missing dist/#{glob}")
end

check(errors, jobs.dig("update-homebrew-tap", "if") == "github.ref_type == 'tag'",
      "release.yml: update-homebrew-tap must have if: github.ref_type == 'tag'")
check(errors, tap_sh.include?("HOMEBREW_TAP_TOKEN") && tap_sh.include?("skipping goozakdev/homebrew-tap update"),
      "release.yml: update-homebrew-tap must skip gracefully when HOMEBREW_TAP_TOKEN is unset")
check(errors, tap_sh.include?("scripts/render-homebrew-formula.sh") &&
      tap_sh.include?('"$DARWIN_ARM64_SHA256"') &&
      tap_sh.include?('"$DARWIN_AMD64_SHA256"') &&
      tap_sh.include?("homebrew-tap/Formula/obelo.rb") &&
      tap_sh.include?("ruby -wc homebrew-tap/Formula/obelo.rb"),
      "release.yml: update-homebrew-tap render/verify formula invocation mismatch")

# Multi-arch Docker build/verify/push checks (GHCR linux/amd64 + linux/arm64).
build_docker_job = jobs["build-docker"]
pub_docker_job = jobs["publish-docker"]
matrix_include = build_docker_job.dig("strategy", "matrix", "include") || []
check(errors, matrix_include == [
        { "arch" => "amd64", "runner" => "ubuntu-latest" },
        { "arch" => "arm64", "runner" => "ubuntu-24.04-arm" },
      ],
      "release.yml: build-docker matrix must build amd64 on ubuntu-latest and arm64 on ubuntu-24.04-arm")
check(errors, build_docker_job.dig("env", "IMAGE_NAME") == "ghcr.io/goozakdev/obelo-server",
      "release.yml: build-docker IMAGE_NAME must be ghcr.io/goozakdev/obelo-server")
check(errors, build_docker_sh.include?('--platform "linux/${TARGET_ARCH}"') &&
      build_docker_sh.include?("-f docker/Dockerfile") &&
      build_docker_sh.include?('--build-arg "VERSION=${RELEASE_VERSION}"') &&
      build_docker_sh.include?('--build-arg "CACHE_EPOCH=${GITHUB_SHA}"'),
      "release.yml: build-docker buildx invocation mismatch")
%w[
  id=release_sign_key,env=OBELO_RELEASE_SIGNING_KEY
  id=release_pub_key,env=OBELO_RELEASE_PUBLIC_KEY
  id=tmdb_key,env=OBELO_BOOTSTRAP_TMDB_KEY
  id=fanart_key,env=OBELO_BOOTSTRAP_FANART_KEY
  id=app_enc_key,env=OBELO_APP_ENC_KEY
].each do |sec_flag|
  check(errors, build_docker_sh.include?("--secret #{sec_flag}"),
        "release.yml: build-docker missing BuildKit --secret #{sec_flag}")
end
check(errors, build_docker_sh.include?("obelo-spa-placeholder") &&
      build_docker_sh.include?("/api/v1/server") &&
      build_docker_sh.include?("shipped with this server and was installed"),
      "release.yml: build-docker missing image verification checks")
bd_steps = build_docker_job["steps"] || []
bd_login = bd_steps.find { |s| s["uses"].to_s.start_with?("docker/login-action@") }
bd_push = bd_steps.find { |s| s["name"].to_s.start_with?("Push Docker image by digest") }
check(errors, bd_login && bd_login["if"] == "github.ref_type == 'tag'" &&
      bd_login.dig("with", "registry") == "ghcr.io",
      "release.yml: build-docker GHCR login must be gated on github.ref_type == 'tag'")
check(errors, bd_push && bd_push["if"] == "github.ref_type == 'tag'" &&
      bd_push["run"].to_s.include?("push-by-digest=true"),
      "release.yml: build-docker push-by-digest step must be gated on github.ref_type == 'tag'")

check(errors, pub_docker_job["if"] == "github.ref_type == 'tag'",
      "release.yml: publish-docker must have if: github.ref_type == 'tag'")
check(errors, pub_docker_job.dig("env", "IMAGE_NAME") == "ghcr.io/goozakdev/obelo-server",
      "release.yml: publish-docker IMAGE_NAME must be ghcr.io/goozakdev/obelo-server")
check(errors, pub_docker_sh.include?("docker buildx imagetools create") &&
      pub_docker_sh.include?("docker buildx imagetools inspect") &&
      pub_docker_sh.include?("linux/amd64") &&
      pub_docker_sh.include?("linux/arm64"),
      "release.yml: publish-docker must merge and verify linux/amd64 + linux/arm64 manifest")

dockerfile = (root / "docker/Dockerfile").read(encoding: "UTF-8")
check(errors, dockerfile.include?('ARG VERSION=""') &&
      dockerfile.include?("github.com/goozakdev/obelo-server/internal/server.Version=${VERSION}") &&
      dockerfile.include?("ARG TARGETARCH") &&
      dockerfile.include?('GOARCH=${TARGETARCH:-amd64}'),
      "docker/Dockerfile must accept ARG VERSION + ARG TARGETARCH and stamp internal/server.Version")

# ----------------------------------------------------------------------------
# 7. Validate windows.yml additions
# ----------------------------------------------------------------------------
win_job = windows.dig("jobs", "windows")
check(errors, win_job.is_a?(Hash), "windows.yml: missing jobs.windows")
win_ci_sh = job_script_text(win_job)
check(errors, win_ci_sh.include?("cmd/obelo-tray/genrsrc") && win_ci_sh.include?('-ldflags "-H=windowsgui"'),
      "windows.yml: missing GUI tray build verification with genrsrc and -H=windowsgui")
check(errors, win_ci_sh.include?("Parser]::ParseFile") && win_ci_sh.include?('package-windows-installer.ps1'),
      "windows.yml: missing PowerShell AST parse check for package-windows-installer.ps1")
check(errors, win_ci_sh.include?("scripts/test-windows-installer.sh"),
      "windows.yml: missing scripts/test-windows-installer.sh step")

unless errors.empty?
  errors.each { |e| warn "FAIL: #{e}" }
  exit 1
end

puts "PASS: validated release.yml (9-job multi-runner DAG, least-privilege permissions, " \
     "outputs, artifacts, pinned hashes, multi-arch Docker GHCR publish, script CLI parity), windows.yml, and check.yml."
RB
