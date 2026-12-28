import Foundation
import Testing
@testable import ObeloServerCore

@Suite("ObeloPaths")
struct ObeloPathsTests {
    @Test("Computes standardized macOS support, data, env, logs, and sibling binary paths")
    func standardizedMacOSPaths() {
        let home = URL(fileURLWithPath: "/Users/alice", isDirectory: true)
        let exe = URL(fileURLWithPath: "/Applications/Obelo Server.app/Contents/MacOS/Obelo Server", isDirectory: false)
        let paths = ObeloPaths(homeDirectory: home, appExecutableURL: exe)

        #expect(paths.supportDirectory.path == "/Users/alice/Library/Application Support/Obelo")
        #expect(paths.dataDirectory.path == "/Users/alice/Library/Application Support/Obelo/data")
        #expect(paths.envFile.path == "/Users/alice/Library/Application Support/Obelo/obelo.env")
        #expect(paths.logsDirectory.path == "/Users/alice/Library/Logs/Obelo")
        #expect(paths.logFile.path == "/Users/alice/Library/Logs/Obelo/obelo.log")
        #expect(paths.rotatedLogFile.path == "/Users/alice/Library/Logs/Obelo/obelo.log.1")
        #expect(paths.serverBinary.path == "/Applications/Obelo Server.app/Contents/MacOS/obelo")
    }

    @Test("Creates standardized directories on disk")
    func ensureDirectoriesExistCreatesStandardLayout() throws {
        let home = FileManager.default.temporaryDirectory
            .appendingPathComponent("obelo-paths-tests-\(UUID().uuidString)", isDirectory: true)
        defer { try? FileManager.default.removeItem(at: home) }

        let paths = ObeloPaths(
            homeDirectory: home,
            appExecutableURL: home.appendingPathComponent("Obelo Server")
        )
        try paths.ensureDirectoriesExist()

        let fm = FileManager.default
        var isDir: ObjCBool = false
        #expect(fm.fileExists(atPath: paths.supportDirectory.path, isDirectory: &isDir) && isDir.boolValue)
        #expect(fm.fileExists(atPath: paths.dataDirectory.path, isDirectory: &isDir) && isDir.boolValue)
        #expect(fm.fileExists(atPath: paths.logsDirectory.path, isDirectory: &isDir) && isDir.boolValue)
    }
}
