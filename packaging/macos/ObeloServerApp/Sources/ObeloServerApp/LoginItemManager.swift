import AppKit
import ServiceManagement

/// Manages the "Start at Login" menu item via macOS 13+ `SMAppService.mainApp`.
@MainActor
final class LoginItemManager {
    private let service: SMAppService

    init(service: SMAppService = .mainApp) {
        self.service = service
    }

    var status: SMAppService.Status {
        service.status
    }

    func updateMenuItem(_ item: NSMenuItem) {
        switch service.status {
        case .enabled:
            item.title = "Start at Login"
            item.state = .on
        case .requiresApproval:
            item.title = "Start at Login (Needs Approval…)"
            item.state = .mixed
        case .notRegistered, .notFound:
            item.title = "Start at Login"
            item.state = .off
        @unknown default:
            item.title = "Start at Login"
            item.state = .off
        }
    }

    func toggle(updating item: NSMenuItem) {
        switch service.status {
        case .enabled:
            do {
                try service.unregister()
            } catch {
                showErrorAlert(
                    title: "Couldn't Disable Start at Login",
                    message: error.localizedDescription
                )
            }
            updateMenuItem(item)

        case .requiresApproval:
            showApprovalRequiredAlert()
            updateMenuItem(item)

        case .notRegistered, .notFound:
            do {
                try service.register()
            } catch {
                if service.status == .requiresApproval {
                    showApprovalRequiredAlert()
                } else {
                    showRegistrationErrorAlert(error)
                }
                updateMenuItem(item)
                return
            }

            if service.status == .requiresApproval {
                showApprovalRequiredAlert()
            }
            updateMenuItem(item)

        @unknown default:
            updateMenuItem(item)
        }
    }

    private func showApprovalRequiredAlert() {
        NSApp.activate(ignoringOtherApps: true)
        let alert = NSAlert()
        alert.alertStyle = .informational
        alert.messageText = "Approve Obelo Server in Login Items"
        alert.informativeText =
            "macOS requires your approval before Obelo Server can start automatically at login. " +
            "Enable \"Obelo Server\" under System Settings → General → Login Items."
        alert.addButton(withTitle: "Open System Settings")
        alert.addButton(withTitle: "Cancel")

        if alert.runModal() == .alertFirstButtonReturn {
            SMAppService.openSystemSettingsLoginItems()
        }
    }

    private func showRegistrationErrorAlert(_ error: Error) {
        let isBundledApp = Bundle.main.bundleURL.pathExtension.lowercased() == "app"
        let hint = isBundledApp
            ? "You can also manage login items in System Settings → General → Login Items."
            : "Start at Login is only available when running from the packaged Obelo Server.app bundle."
        showErrorAlert(
            title: "Couldn't Enable Start at Login",
            message: "\(error.localizedDescription)\n\n\(hint)"
        )
    }

    private func showErrorAlert(title: String, message: String) {
        NSApp.activate(ignoringOtherApps: true)
        let alert = NSAlert()
        alert.alertStyle = .warning
        alert.messageText = title
        alert.informativeText = message
        alert.addButton(withTitle: "OK")
        alert.runModal()
    }
}
