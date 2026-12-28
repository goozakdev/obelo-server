import AppKit
import Darwin
import ObeloServerCore

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate, NSMenuDelegate {
    private let paths = ObeloPaths()
    private lazy var supervisor = ServerSupervisor(paths: paths)
    private let loginItemManager = LoginItemManager()

    private var statusItem: NSStatusItem?
    private var statusMenuItem: NSMenuItem?
    private var startAtLoginMenuItem: NSMenuItem?
    private var restartMenuItem: NSMenuItem?
    private var isDuplicateInstance = false
    private var sigtermSource: DispatchSourceSignal?

    func applicationDidFinishLaunching(_ notification: Notification) {
        if terminateIfAlreadyRunning() {
            return
        }

        installSignalHandlers()
        setupStatusBarMenu()

        supervisor.setStateObserver { [weak self] state in
            DispatchQueue.main.async {
                self?.applyServerState(state)
            }
        }
        supervisor.startAsync()
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        openObeloInBrowser()
        return false
    }

    func applicationWillTerminate(_ notification: Notification) {
        guard !isDuplicateInstance else { return }
        supervisor.stopSync(timeout: 10.0)
    }

    // MARK: - Single-Instance Enforcement

    private func terminateIfAlreadyRunning() -> Bool {
        guard let bundleID = Bundle.main.bundleIdentifier, !bundleID.isEmpty else {
            return false
        }

        let currentPID = ProcessInfo.processInfo.processIdentifier
        let others = NSRunningApplication
            .runningApplications(withBundleIdentifier: bundleID)
            .filter { $0.processIdentifier != currentPID && !$0.isTerminated }

        guard !others.isEmpty else {
            return false
        }

        isDuplicateInstance = true
        openObeloInBrowser()
        NSApp.terminate(nil)
        return true
    }

    // MARK: - Signal Handling

    private func installSignalHandlers() {
        signal(SIGTERM, SIG_IGN)
        let source = DispatchSource.makeSignalSource(signal: SIGTERM, queue: .main)
        source.setEventHandler {
            NSApp.terminate(nil)
        }
        source.resume()
        sigtermSource = source
    }

    // MARK: - Status Bar UI

    private func setupStatusBarMenu() {
        let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        if let button = item.button {
            if let icon = loadStatusBarIcon() {
                button.image = icon
                button.imagePosition = .imageOnly
            } else {
                button.title = "Obelo"
            }
            button.toolTip = "Obelo Server"
        }

        let menu = NSMenu()
        menu.autoenablesItems = false
        menu.delegate = self

        let statusLine = NSMenuItem(title: "Starting…", action: nil, keyEquivalent: "")
        statusLine.isEnabled = false
        menu.addItem(statusLine)
        statusMenuItem = statusLine

        menu.addItem(.separator())

        let openItem = NSMenuItem(title: "Open Obelo", action: #selector(openObeloClicked), keyEquivalent: "o")
        openItem.target = self
        menu.addItem(openItem)

        let logsItem = NSMenuItem(title: "Open Logs", action: #selector(openLogsClicked), keyEquivalent: "l")
        logsItem.target = self
        menu.addItem(logsItem)

        let dataItem = NSMenuItem(title: "Open Data Folder", action: #selector(openDataFolderClicked), keyEquivalent: "")
        dataItem.target = self
        menu.addItem(dataItem)

        menu.addItem(.separator())

        let loginItem = NSMenuItem(title: "Start at Login", action: #selector(toggleStartAtLoginClicked), keyEquivalent: "")
        loginItem.target = self
        loginItemManager.updateMenuItem(loginItem)
        menu.addItem(loginItem)
        startAtLoginMenuItem = loginItem

        let restartItem = NSMenuItem(title: "Restart Server", action: #selector(restartServerClicked), keyEquivalent: "r")
        restartItem.target = self
        menu.addItem(restartItem)
        restartMenuItem = restartItem

        menu.addItem(.separator())

        let quitItem = NSMenuItem(title: "Quit Obelo", action: #selector(quitObeloClicked), keyEquivalent: "q")
        quitItem.target = self
        menu.addItem(quitItem)

        item.menu = menu
        statusItem = item
    }

    private func loadStatusBarIcon() -> NSImage? {
        if let bundled = Bundle.main.image(forResource: NSImage.Name("MenuBarIconTemplate")) {
            bundled.isTemplate = true
            bundled.size = NSSize(width: 18, height: 18)
            return bundled
        }
        if let fallback = NSImage(systemSymbolName: "play.circle.fill", accessibilityDescription: "Obelo Server") {
            fallback.isTemplate = true
            return fallback
        }
        return nil
    }

    private func applyServerState(_ state: ServerState) {
        statusMenuItem?.title = state.statusMenuTitle
        restartMenuItem?.isEnabled = !state.isStopping
        statusItem?.button?.toolTip = "Obelo Server — \(state.statusMenuTitle)"
    }

    // MARK: - NSMenuDelegate

    func menuWillOpen(_ menu: NSMenu) {
        if let loginItem = startAtLoginMenuItem {
            loginItemManager.updateMenuItem(loginItem)
        }
        applyServerState(supervisor.state)
    }

    // MARK: - Menu Actions

    @objc private func openObeloClicked() {
        openObeloInBrowser()
    }

    @objc private func openLogsClicked() {
        try? FileManager.default.createDirectory(at: paths.logsDirectory, withIntermediateDirectories: true)
        NSWorkspace.shared.open(paths.logsDirectory)
    }

    @objc private func openDataFolderClicked() {
        try? FileManager.default.createDirectory(at: paths.supportDirectory, withIntermediateDirectories: true)
        NSWorkspace.shared.open(paths.supportDirectory)
    }

    @objc private func toggleStartAtLoginClicked() {
        guard let loginItem = startAtLoginMenuItem else { return }
        loginItemManager.toggle(updating: loginItem)
    }

    @objc private func restartServerClicked() {
        restartMenuItem?.isEnabled = false
        supervisor.restartAsync()
    }

    @objc private func quitObeloClicked() {
        NSApp.terminate(nil)
    }

    private func openObeloInBrowser() {
        let endpoint = supervisor.currentBrowserEndpoint()
        NSWorkspace.shared.open(endpoint.url)
    }
}
