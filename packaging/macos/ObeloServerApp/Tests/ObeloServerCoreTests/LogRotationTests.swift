import Foundation
import Testing
@testable import ObeloServerCore

@Suite("LogRotation")
struct LogRotationTests {
    @Test("Rotates obelo.log to obelo.log.1 only when strictly larger than maxBytes")
    func rotateIfNeededThresholdAndReplacement() throws {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("obelo-logrot-tests-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: dir) }

        let logURL = dir.appendingPathComponent("obelo.log")
        let rotatedURL = dir.appendingPathComponent("obelo.log.1")

        // Missing file does not rotate.
        #expect(try !LogRotation.rotateIfNeeded(logFileURL: logURL, maxBytes: 100))

        // Exact boundary (== maxBytes) does not rotate.
        let exactData = Data(repeating: UInt8(ascii: "a"), count: 100)
        try exactData.write(to: logURL)
        #expect(try !LogRotation.rotateIfNeeded(logFileURL: logURL, maxBytes: 100))
        #expect(!FileManager.default.fileExists(atPath: rotatedURL.path))

        // Exceeding maxBytes rotates to obelo.log.1.
        let bigData = Data(repeating: UInt8(ascii: "b"), count: 101)
        try bigData.write(to: logURL)
        #expect(try LogRotation.rotateIfNeeded(logFileURL: logURL, maxBytes: 100))
        #expect(!FileManager.default.fileExists(atPath: logURL.path))
        #expect(try Data(contentsOf: rotatedURL) == bigData)

        // Second rotation atomically replaces existing obelo.log.1.
        let newerBigData = Data(repeating: UInt8(ascii: "c"), count: 150)
        try newerBigData.write(to: logURL)
        #expect(try LogRotation.rotateIfNeeded(logFileURL: logURL, maxBytes: 100))
        #expect(!FileManager.default.fileExists(atPath: logURL.path))
        #expect(try Data(contentsOf: rotatedURL) == newerBigData)
    }

    @Test("Opens log file for appending and rotates on launch when oversized")
    func openForAppendingRotatesAndAppends() throws {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("obelo-logopen-tests-\(UUID().uuidString)", isDirectory: true)
        defer { try? FileManager.default.removeItem(at: dir) }

        let logURL = dir.appendingPathComponent("Logs/Obelo/obelo.log")
        let rotatedURL = dir.appendingPathComponent("Logs/Obelo/obelo.log.1")

        // First open creates file and appends.
        let h1 = try LogRotation.openForAppending(logFileURL: logURL, maxBytes: 16)
        try h1.write(contentsOf: Data("0123456789".utf8))
        try h1.close()

        // Second open (size 10 <= 16) appends without rotating.
        let h2 = try LogRotation.openForAppending(logFileURL: logURL, maxBytes: 16)
        try h2.write(contentsOf: Data("ABCDEFGHIJ".utf8))
        try h2.close()
        #expect(!FileManager.default.fileExists(atPath: rotatedURL.path))
        #expect(try String(contentsOf: logURL, encoding: .utf8) == "0123456789ABCDEFGHIJ")

        // Third open (size 20 > 16) rotates previous content to .1 and opens fresh log.
        let h3 = try LogRotation.openForAppending(logFileURL: logURL, maxBytes: 16)
        try h3.write(contentsOf: Data("fresh\n".utf8))
        try h3.close()
        #expect(try String(contentsOf: rotatedURL, encoding: .utf8) == "0123456789ABCDEFGHIJ")
        #expect(try String(contentsOf: logURL, encoding: .utf8) == "fresh\n")
    }
}
