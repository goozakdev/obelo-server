import Foundation

/// Standardized macOS `.app` paths for Obelo Server.
public struct ObeloPaths: Equatable, Sendable {
    /// `~/Library/Application Support/Obelo`
    public let supportDirectory: URL

    /// `~/Library/Application Support/Obelo/data`
    public let dataDirectory: URL

    /// `~/Library/Application Support/Obelo/obelo.env`
    public let envFile: URL

    /// `~/Library/Logs/Obelo`
    public let logsDirectory: URL

    /// `~/Library/Logs/Obelo/obelo.log`
    public let logFile: URL

    /// `~/Library/Logs/Obelo/obelo.log.1`
    public let rotatedLogFile: URL

    /// Sibling `obelo` server binary in `Contents/MacOS/obelo`.
    public let serverBinary: URL

    public init(
        homeDirectory: URL = FileManager.default.homeDirectoryForCurrentUser,
        appExecutableURL: URL = ObeloPaths.defaultAppExecutableURL()
    ) {
        let libraryDir = homeDirectory.appendingPathComponent("Library", isDirectory: true)
        self.supportDirectory = libraryDir
            .appendingPathComponent("Application Support", isDirectory: true)
            .appendingPathComponent("Obelo", isDirectory: true)
        self.dataDirectory = supportDirectory.appendingPathComponent("data", isDirectory: true)
        self.envFile = supportDirectory.appendingPathComponent("obelo.env", isDirectory: false)
        self.logsDirectory = libraryDir
            .appendingPathComponent("Logs", isDirectory: true)
            .appendingPathComponent("Obelo", isDirectory: true)
        self.logFile = logsDirectory.appendingPathComponent("obelo.log", isDirectory: false)
        self.rotatedLogFile = logsDirectory.appendingPathComponent("obelo.log.1", isDirectory: false)
        self.serverBinary = appExecutableURL
            .deletingLastPathComponent()
            .appendingPathComponent("obelo", isDirectory: false)
    }

    public init(
        supportDirectory: URL,
        dataDirectory: URL,
        envFile: URL,
        logsDirectory: URL,
        logFile: URL,
        rotatedLogFile: URL,
        serverBinary: URL
    ) {
        self.supportDirectory = supportDirectory
        self.dataDirectory = dataDirectory
        self.envFile = envFile
        self.logsDirectory = logsDirectory
        self.logFile = logFile
        self.rotatedLogFile = rotatedLogFile
        self.serverBinary = serverBinary
    }

    public static func defaultAppExecutableURL() -> URL {
        if let bundleExe = Bundle.main.executableURL {
            return bundleExe
        }
        return URL(fileURLWithPath: CommandLine.arguments[0]).standardizedFileURL
    }

    /// Creates the support, data, and logs directories if they do not exist.
    public func ensureDirectoriesExist(fileManager: FileManager = .default) throws {
        try fileManager.createDirectory(at: supportDirectory, withIntermediateDirectories: true)
        try fileManager.createDirectory(at: dataDirectory, withIntermediateDirectories: true)
        try fileManager.createDirectory(at: logsDirectory, withIntermediateDirectories: true)
    }
}
