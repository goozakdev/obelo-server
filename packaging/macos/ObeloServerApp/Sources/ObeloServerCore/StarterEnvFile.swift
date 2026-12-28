import Darwin
import Foundation

/// Creates a helpful commented starter `obelo.env` file on first run without
/// ever overwriting an existing configuration file.
public enum StarterEnvFile {
    public static let template: String = """
    # Obelo Server configuration (macOS)
    #
    # Uncomment and edit any setting below, then click "Restart Server" in the
    # Obelo menu bar icon to apply changes.
    #
    # Syntax: KEY=VALUE (single or double quotes optional; lines starting with #
    # are comments). Libraries, users, metadata providers, and remote access are
    # configured in the Obelo web UI.

    # Address and port the HTTP server listens on (default: :8080)
    # OBELO_LISTEN_ADDR=:8080

    # Friendly name shown to Obelo clients on your local network
    # OBELO_SERVER_NAME=My Obelo Server

    # Override the data directory (default: ~/Library/Application Support/Obelo/data)
    # OBELO_DATA_DIR=/Volumes/Media/ObeloData

    # Periodic library scan interval (Go duration, e.g. 30m, 1h; 0 disables)
    # OBELO_SCAN_INTERVAL=1h

    # Hardware-accelerated transcoding: auto | videotoolbox | off (default: auto)
    # OBELO_HARDWARE_ACCEL=auto

    # Maximum simultaneous transcode sessions (default: 3; 0 for unlimited)
    # OBELO_MAX_CONCURRENT_TRANSCODES=3
    """ + "\n"

    /// Atomically creates the starter `obelo.env` at `url` ONLY if no file
    /// currently exists there (using `O_CREAT | O_EXCL` so existing files can
    /// never be overwritten).
    ///
    /// - Returns: `true` if the starter file was newly created, `false` if a
    ///   file already existed at `url`.
    @discardableResult
    public static func createIfMissing(
        at url: URL,
        fileManager: FileManager = .default
    ) throws -> Bool {
        let parentDir = url.deletingLastPathComponent()
        try fileManager.createDirectory(at: parentDir, withIntermediateDirectories: true)

        let fd = open(url.path, O_WRONLY | O_CREAT | O_EXCL, S_IRUSR | S_IWUSR | S_IRGRP | S_IROTH)
        if fd < 0 {
            if errno == EEXIST {
                return false
            }
            throw NSError(
                domain: NSPOSIXErrorDomain,
                code: Int(errno),
                userInfo: [NSLocalizedDescriptionKey: String(cString: strerror(errno))]
            )
        }

        defer { close(fd) }

        let bytes = Array(template.utf8)
        var written = 0
        while written < bytes.count {
            let n = bytes.withUnsafeBufferPointer { buf -> Int in
                guard let base = buf.baseAddress else { return 0 }
                return Darwin.write(fd, base.advanced(by: written), bytes.count - written)
            }
            if n < 0 {
                if errno == EINTR {
                    continue
                }
                throw NSError(
                    domain: NSPOSIXErrorDomain,
                    code: Int(errno),
                    userInfo: [NSLocalizedDescriptionKey: String(cString: strerror(errno))]
                )
            }
            written += n
        }

        return true
    }
}
