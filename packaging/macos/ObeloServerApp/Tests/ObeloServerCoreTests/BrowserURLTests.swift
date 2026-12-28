import Foundation
import Testing
@testable import ObeloServerCore

@Suite("BrowserURL")
struct BrowserURLTests {
    @Test("Resolves OBELO_LISTEN_ADDR matching Go internal/config/browser_url.go cases")
    func localBrowserURLMatchesGoCases() {
        let cases: [(name: String, addr: String, want: String)] = [
            ("empty uses default", "", "http://localhost:8080"),
            ("whitespace uses default", "   ", "http://localhost:8080"),
            ("colon default port", ":8080", "http://localhost:8080"),
            ("colon custom port", ":9090", "http://localhost:9090"),
            ("wildcard ipv4", "0.0.0.0:9090", "http://localhost:9090"),
            ("wildcard ipv6", "[::]:8080", "http://localhost:8080"),
            ("wildcard ipv6 custom port", "[::]:9090", "http://localhost:9090"),
            ("wildcard ipv6 expanded", "[0:0:0:0:0:0:0:0]:8081", "http://localhost:8081"),
            ("wildcard ipv4-mapped ipv6", "[::ffff:0.0.0.0]:8082", "http://localhost:8082"),
            ("wildcard star", "*:8085", "http://localhost:8085"),
            ("explicit ipv4 loopback", "127.0.0.1:8080", "http://127.0.0.1:8080"),
            ("explicit ipv4 loopback custom port", "127.0.0.1:9000", "http://127.0.0.1:9000"),
            ("explicit ipv6 loopback", "[::1]:8080", "http://[::1]:8080"),
            ("explicit ipv6 loopback custom port", "[::1]:9000", "http://[::1]:9000"),
            ("explicit LAN ipv4", "192.168.1.10:8080", "http://192.168.1.10:8080"),
            ("explicit hostname", "localhost:9090", "http://localhost:9090"),
            ("explicit local hostname", "mybox.local:8080", "http://mybox.local:8080"),
            ("leading and trailing whitespace", "  0.0.0.0:9191  ", "http://localhost:9191"),
            ("malformed no port", "not-an-address", "http://localhost:8080"),
            ("malformed empty port", "127.0.0.1:", "http://localhost:8080"),
            ("malformed non-numeric port", ":abc", "http://localhost:8080"),
            ("malformed port zero", ":0", "http://localhost:8080"),
            ("malformed negative port", ":-1", "http://localhost:8080"),
            ("malformed port out of range", ":65536", "http://localhost:8080"),
            ("malformed full url", "http://localhost:9090", "http://localhost:8080"),
            ("malformed unbracketed ipv6", "::1:8080", "http://localhost:8080"),
            ("malformed host with space", "bad host:8080", "http://localhost:8080"),
            ("malformed host with slash", "bad/host:8080", "http://localhost:8080"),
        ]

        for tc in cases {
            let got = BrowserURL.resolve(listenAddr: tc.addr)
            #expect(got == tc.want, "Case '\(tc.name)' for addr='\(tc.addr)'")
        }
    }

    @Test("Resolves from obelo.env with process env > obelo.env > default precedence")
    func resolveFromEnvFilePrecedence() throws {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("obelo-browserurl-tests-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: dir) }

        let envURL = dir.appendingPathComponent("obelo.env")
        try "OBELO_LISTEN_ADDR=0.0.0.0:9191\n".write(to: envURL, atomically: true, encoding: .utf8)

        // Reads from obelo.env when OBELO_LISTEN_ADDR is unset in process env.
        #expect(
            BrowserURL.resolveFromEnvFile(envFilePath: envURL.path, processEnvironment: [:])
                == "http://localhost:9191"
        )

        // Process env wins over obelo.env.
        #expect(
            BrowserURL.resolveFromEnvFile(
                envFilePath: envURL.path,
                processEnvironment: ["OBELO_LISTEN_ADDR": "127.0.0.1:7777"]
            ) == "http://127.0.0.1:7777"
        )

        // Explicit empty process env wins over obelo.env and falls back to default.
        #expect(
            BrowserURL.resolveFromEnvFile(
                envFilePath: envURL.path,
                processEnvironment: ["OBELO_LISTEN_ADDR": ""]
            ) == "http://localhost:8080"
        )

        // Missing or directory env file falls back cleanly to default.
        #expect(
            BrowserURL.resolveFromEnvFile(
                envFilePath: dir.appendingPathComponent("missing.env").path,
                processEnvironment: [:]
            ) == "http://localhost:8080"
        )
        #expect(
            BrowserURL.resolveFromEnvFile(envFilePath: dir.path, processEnvironment: [:])
                == "http://localhost:8080"
        )
    }
}
