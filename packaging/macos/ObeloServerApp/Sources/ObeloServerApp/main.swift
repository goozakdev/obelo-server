import AppKit

MainActor.assumeIsolated {
    let app = NSApplication.shared
    // Defense-in-depth for unbundled dev runs (bundled .app also sets LSUIElement=true).
    app.setActivationPolicy(.accessory)

    let delegate = AppDelegate()
    app.delegate = delegate
    app.run()
}
