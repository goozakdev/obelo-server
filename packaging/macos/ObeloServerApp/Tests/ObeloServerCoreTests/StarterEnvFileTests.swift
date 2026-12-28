import Foundation
import Testing
@testable import ObeloServerCore

@Suite("StarterEnvFile")
struct StarterEnvFileTests {
    @Test("Creates starter obelo.env only if missing and never overwrites existing files")
    func createIfMissingCreatesStarterAndNeverOverwrites() throws {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("obelo-starter-tests-\(UUID().uuidString)", isDirectory: true)
        defer { try? FileManager.default.removeItem(at: dir) }

        let envURL = dir.appendingPathComponent("Application Support/Obelo/obelo.env")

        // First run creates the starter file.
        let createdFirst = try StarterEnvFile.createIfMissing(at: envURL)
        #expect(createdFirst)
        let contents = try String(contentsOf: envURL, encoding: .utf8)
        #expect(contents == StarterEnvFile.template)

        // Starter file has only comments/blank lines and parses cleanly with zero warnings.
        var warnings: [String] = []
        let parsed = EnvFile.parse(contents) { warnings.append($0) }
        #expect(parsed.isEmpty)
        #expect(warnings.isEmpty)

        // User edits the file; subsequent runs must never overwrite it.
        let userContent = "OBELO_LISTEN_ADDR=:9090\n"
        try userContent.write(to: envURL, atomically: true, encoding: .utf8)

        let createdSecond = try StarterEnvFile.createIfMissing(at: envURL)
        #expect(!createdSecond)
        #expect(try String(contentsOf: envURL, encoding: .utf8) == userContent)

        // Even an empty existing file must not be overwritten.
        try "".write(to: envURL, atomically: true, encoding: .utf8)
        let createdThird = try StarterEnvFile.createIfMissing(at: envURL)
        #expect(!createdThird)
        #expect(try String(contentsOf: envURL, encoding: .utf8) == "")
    }
}
