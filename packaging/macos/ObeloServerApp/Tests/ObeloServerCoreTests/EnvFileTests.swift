import Foundation
import Testing
@testable import ObeloServerCore

@Suite("EnvFile")
struct EnvFileTests {
    @Test("Parses obelo.env matching Go internal/config/envfile.go rules")
    func parseEnvFileMatchesGoSpec() {
        var warnings: [String] = []
        let lines = [
            "\u{FEFF}# UTF-8 BOM on a leading comment line",
            "",
            "   # Indented comment",
            "OBELO_LISTEN_ADDR=:9090",
            "  OBELO_DATA_DIR  =  /var/lib/obelo  ",
            "export OBELO_SERVER_NAME=Living Room # inline comment",
            "\texport\tOBELO_MDNS_INTERFACE=eth0\t# tab inline comment",
            "export_dir=/keep/prefix",
            "export=literal-key",
            "OBELO_TMDB_API_KEY=abc#123 # hash without space stays in value",
            #"QUOTED_DOUBLE="hello # not a comment" # trailing comment"#,
            "QUOTED_SINGLE='hello # not a comment' # trailing comment",
            #"QUOTED_SPACES="  padded  ""#,
            "SINGLE_SPACES='  padded  '",
            #"DOUBLE_ESCAPES="say \"hi\" \\ slash""#,
            #"WINDOWS_PATH_DOUBLE="C:\Users\nick\temp\obelo""#,
            #"WINDOWS_PATH_DOUBLE_TRAILING="C:\Users\alice\\""#,
            #"WINDOWS_PATH_SINGLE='C:\Users\nick\temp\"quoted"'"#,
            #"WINDOWS_PATH_UNQUOTED=C:\ProgramData\Obelo\data"#,
            "EMPTY_UNQUOTED=",
            "EMPTY_COMMENT= # only a comment",
            "LEADING_HASH=#not-a-comment",
            #"EMPTY_DOUBLE="""#,
            "EMPTY_SINGLE=''",
            "DUP_KEY=first",
            "DUP_KEY=second",
        ]
        let input = lines.joined(separator: "\r\n") + "\r\n"

        let got = EnvFile.parse(input) { warnings.append($0) }
        #expect(warnings.isEmpty, "Unexpected warnings: \(warnings)")

        let want: [String: String] = [
            "OBELO_LISTEN_ADDR": ":9090",
            "OBELO_DATA_DIR": "/var/lib/obelo",
            "OBELO_SERVER_NAME": "Living Room",
            "OBELO_MDNS_INTERFACE": "eth0",
            "export_dir": "/keep/prefix",
            "export": "literal-key",
            "OBELO_TMDB_API_KEY": "abc#123",
            "QUOTED_DOUBLE": "hello # not a comment",
            "QUOTED_SINGLE": "hello # not a comment",
            "QUOTED_SPACES": "  padded  ",
            "SINGLE_SPACES": "  padded  ",
            "DOUBLE_ESCAPES": #"say "hi" \ slash"#,
            "WINDOWS_PATH_DOUBLE": #"C:\Users\nick\temp\obelo"#,
            "WINDOWS_PATH_DOUBLE_TRAILING": #"C:\Users\alice\"#,
            "WINDOWS_PATH_SINGLE": #"C:\Users\nick\temp\"quoted""#,
            "WINDOWS_PATH_UNQUOTED": #"C:\ProgramData\Obelo\data"#,
            "EMPTY_UNQUOTED": "",
            "EMPTY_COMMENT": "",
            "LEADING_HASH": "#not-a-comment",
            "EMPTY_DOUBLE": "",
            "EMPTY_SINGLE": "",
            "DUP_KEY": "second",
        ]

        #expect(got == want)
    }

    @Test("Handles UTF-8 BOM directly on key line and trailing CR")
    func parseEnvFileBOMOnKeyLineAndTrailingCR() {
        var raw = Data([0xEF, 0xBB, 0xBF])
        raw.append(Data("OBELO_LISTEN_ADDR=:9191\r".utf8))

        let got = EnvFile.parse(data: raw)
        #expect(got["OBELO_LISTEN_ADDR"] == ":9191")
    }

    @Test("Logs warnings and skips malformed lines")
    func readEnvFileMalformedLinesLogAndSkip() throws {
        let dir = try makeTempDir()
        defer { try? FileManager.default.removeItem(at: dir) }

        let envURL = dir.appendingPathComponent("obelo.env")
        let content = [
            "GOOD_BEFORE=1",
            "no-equals-sign-here",
            "=missing-key",
            "bad key=has space",
            "bad#key=has hash",
            #"UNCLOSED_DOUBLE="oops"#,
            #"UNCLOSED_DOUBLE_ESC="oops\""#,
            "UNCLOSED_SINGLE='oops",
            #"TRAILING_DOUBLE="ok" extra"#,
            "TRAILING_SINGLE='ok' extra",
            "GOOD_AFTER=2",
        ].joined(separator: "\n")
        try content.write(to: envURL, atomically: true, encoding: .utf8)

        var warnings: [String] = []
        let got = try EnvFile.read(atPath: envURL.path) { warnings.append($0) }
        #expect(got == ["GOOD_BEFORE": "1", "GOOD_AFTER": "2"])

        let joined = warnings.joined(separator: "\n")
        for lineNum in 2...10 {
            let needle = "\(envURL.path):\(lineNum):"
            #expect(joined.contains(needle), "Expected warning mentioning \(needle), got:\n\(joined)")
        }
    }

    @Test("Tolerates missing/empty paths and throws on directory or unreadable file")
    func readEnvFileMissingAndErrors() throws {
        #expect(try EnvFile.read(atPath: "") == nil)
        #expect(try EnvFile.read(atPath: "   ") == nil)

        let dir = try makeTempDir()
        defer { try? FileManager.default.removeItem(at: dir) }

        let missing = dir.appendingPathComponent("does-not-exist.env")
        #expect(try EnvFile.read(atPath: missing.path) == nil)

        do {
            _ = try EnvFile.read(atPath: dir.path)
            Issue.record("Expected error when reading a directory path")
        } catch {
            #expect(error.localizedDescription.contains(dir.path))
        }

        if geteuid() != 0 {
            let unreadable = dir.appendingPathComponent("unreadable.env")
            try "OBELO_LISTEN_ADDR=:9090\n".write(to: unreadable, atomically: true, encoding: .utf8)
            try FileManager.default.setAttributes([.posixPermissions: 0o000], ofItemAtPath: unreadable.path)
            defer {
                try? FileManager.default.setAttributes([.posixPermissions: 0o644], ofItemAtPath: unreadable.path)
            }
            do {
                _ = try EnvFile.read(atPath: unreadable.path)
                Issue.record("Expected error when reading unreadable file")
            } catch {
                #expect(error.localizedDescription.contains(unreadable.path))
            }
        }
    }

    private func makeTempDir() throws -> URL {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("obelo-envfile-tests-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        return dir
    }
}
