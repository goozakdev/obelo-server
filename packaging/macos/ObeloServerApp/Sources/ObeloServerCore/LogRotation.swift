import Darwin
import Foundation

/// Rotates `obelo.log` to `obelo.log.1` on launch when it exceeds `maxBytes`
/// (default: 10 MiB) and opens the active log file for appending.
public enum LogRotation {
    public static let defaultMaxBytes: UInt64 = 10 * 1024 * 1024 // 10 MiB

    /// Rotates `logFileURL` to `<filename>.1` if it exists and its size is
    /// strictly greater than `maxBytes`.
    ///
    /// - Returns: `true` if rotation occurred, `false` otherwise.
    @discardableResult
    public static func rotateIfNeeded(
        logFileURL: URL,
        maxBytes: UInt64 = defaultMaxBytes,
        fileManager: FileManager = .default
    ) throws -> Bool {
        guard fileManager.fileExists(atPath: logFileURL.path) else {
            return false
        }

        let attrs = try fileManager.attributesOfItem(atPath: logFileURL.path)
        guard let fileType = attrs[.type] as? FileAttributeType, fileType == .typeRegular else {
            return false
        }

        let size = (attrs[.size] as? NSNumber)?.uint64Value ?? 0
        guard size > maxBytes else {
            return false
        }

        let rotatedURL = logFileURL
            .deletingLastPathComponent()
            .appendingPathComponent(logFileURL.lastPathComponent + ".1", isDirectory: false)

        // POSIX rename atomically replaces rotatedURL if it already exists.
        if Darwin.rename(logFileURL.path, rotatedURL.path) != 0 {
            throw NSError(
                domain: NSPOSIXErrorDomain,
                code: Int(errno),
                userInfo: [NSLocalizedDescriptionKey: String(cString: strerror(errno))]
            )
        }

        return true
    }

    /// Ensures the log directory exists, rotates `logFileURL` if larger than
    /// `maxBytes`, creates the file if needed, and opens a `FileHandle`
    /// positioned at the end of the file.
    public static func openForAppending(
        logFileURL: URL,
        maxBytes: UInt64 = defaultMaxBytes,
        fileManager: FileManager = .default
    ) throws -> FileHandle {
        let dir = logFileURL.deletingLastPathComponent()
        try fileManager.createDirectory(at: dir, withIntermediateDirectories: true)

        _ = try rotateIfNeeded(logFileURL: logFileURL, maxBytes: maxBytes, fileManager: fileManager)

        if !fileManager.fileExists(atPath: logFileURL.path) {
            let created = fileManager.createFile(atPath: logFileURL.path, contents: nil)
            if !created && !fileManager.fileExists(atPath: logFileURL.path) {
                throw NSError(
                    domain: NSPOSIXErrorDomain,
                    code: Int(EIO),
                    userInfo: [NSLocalizedDescriptionKey: "Failed to create log file at \(logFileURL.path)"]
                )
            }
        }

        let handle = try FileHandle(forWritingTo: logFileURL)
        try handle.seekToEnd()
        return handle
    }
}
