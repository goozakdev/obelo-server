import Foundation

public enum EnvFileError: Error, LocalizedError, Sendable {
    case unreadable(path: String, reason: String)

    public var errorDescription: String? {
        switch self {
        case .unreadable(let path, let reason):
            return "config: reading env file \"\(path)\": \(reason)"
        }
    }
}

/// Parses and reads `obelo.env` KEY=VALUE files using the exact syntax and
/// semantics of Go's `internal/config/envfile.go`.
public enum EnvFile {
    public static let envFileVar = "OBELO_ENV_FILE"

    /// Reads and parses a KEY=VALUE file at `path` without modifying the
    /// process environment.
    ///
    /// An empty/whitespace path or a missing file returns `nil` without error.
    /// Other open/read errors (such as a directory path or permission denied)
    /// throw `EnvFileError.unreadable`.
    public static func read(
        atPath rawPath: String,
        warningHandler: ((String) -> Void)? = nil
    ) throws -> [String: String]? {
        let path = trimUnicodeSpace(rawPath)
        if path.isEmpty {
            return nil
        }

        let fm = FileManager.default
        var isDir: ObjCBool = false
        if !fm.fileExists(atPath: path, isDirectory: &isDir) {
            return nil
        }
        if isDir.boolValue {
            throw EnvFileError.unreadable(path: path, reason: "is a directory")
        }

        let data: Data
        do {
            data = try Data(contentsOf: URL(fileURLWithPath: path))
        } catch let err as NSError {
            if err.domain == NSCocoaErrorDomain && err.code == NSFileReadNoSuchFileError {
                return nil
            }
            if err.domain == NSPOSIXErrorDomain && err.code == Int(ENOENT) {
                return nil
            }
            throw EnvFileError.unreadable(path: path, reason: err.localizedDescription)
        }

        return parse(data: data, source: path, warningHandler: warningHandler)
    }

    /// Parses KEY=VALUE pairs from UTF-8 text without touching the filesystem
    /// or process environment.
    public static func parse(
        _ content: String,
        source: String = "<env>",
        warningHandler: ((String) -> Void)? = nil
    ) -> [String: String] {
        parse(data: Data(content.utf8), source: source, warningHandler: warningHandler)
    }

    /// Parses KEY=VALUE pairs from raw UTF-8 bytes matching Go's `bufio.Scanner`
    /// line splitting (`\n` with optional single trailing `\r` dropped) and
    /// leading UTF-8 BOM (`EF BB BF`) stripping on line 1.
    public static func parse(
        data: Data,
        source: String = "<env>",
        warningHandler: ((String) -> Void)? = nil
    ) -> [String: String] {
        let bytes = Array(data)
        var values: [String: String] = [:]

        var lineStart = 0
        var lineNum = 0
        let count = bytes.count

        while lineStart < count {
            var lineEnd = lineStart
            while lineEnd < count && bytes[lineEnd] != 0x0A { // '\n'
                lineEnd += 1
            }

            let nextLineStart = lineEnd < count ? lineEnd + 1 : count
            var contentEnd = lineEnd
            if contentEnd > lineStart && bytes[contentEnd - 1] == 0x0D { // '\r'
                contentEnd -= 1
            }

            lineNum += 1
            var sliceStart = lineStart
            if lineNum == 1,
               contentEnd - sliceStart >= 3,
               bytes[sliceStart] == 0xEF,
               bytes[sliceStart + 1] == 0xBB,
               bytes[sliceStart + 2] == 0xBF {
                sliceStart += 3
            }

            let lineBytes = bytes[sliceStart..<contentEnd]
            let line = String(decoding: lineBytes, as: UTF8.self)
            parseLine(
                line,
                source: source,
                lineNum: lineNum,
                into: &values,
                warningHandler: warningHandler
            )

            lineStart = nextLineStart
        }

        return values
    }

    private static func parseLine(
        _ line: String,
        source: String,
        lineNum: Int,
        into values: inout [String: String],
        warningHandler: ((String) -> Void)?
    ) {
        let trimmed = trimUnicodeSpace(line)
        if trimmed.isEmpty || trimmed.hasPrefix("#") {
            return
        }

        var rest = trimLeftASCIISpaceOrTab(line)
        if rest.hasPrefix("export ") || rest.hasPrefix("export\t") {
            rest = trimLeftASCIISpaceOrTab(String(rest.dropFirst("export".count)))
        }

        guard let eqIndex = rest.firstIndex(of: "=") else {
            warningHandler?("obelo: \(source):\(lineNum): ignoring malformed env line (missing '=')")
            return
        }

        let rawKey = String(rest[..<eqIndex])
        let rawVal = String(rest[rest.index(after: eqIndex)...])

        let key = trimUnicodeSpace(rawKey)
        if key.isEmpty {
            warningHandler?("obelo: \(source):\(lineNum): ignoring malformed env line (empty key)")
            return
        }
        if key.contains(where: { $0 == " " || $0 == "\t" || $0 == "#" }) {
            warningHandler?("obelo: \(source):\(lineNum): ignoring malformed env line (invalid key \"\(key)\")")
            return
        }

        switch parseEnvValue(rawVal) {
        case .success(let val):
            values[key] = val
        case .malformed(let reason):
            warningHandler?("obelo: \(source):\(lineNum): ignoring malformed env line for \(key) (\(reason))")
        }
    }

    private enum ValueParseResult {
        case success(String)
        case malformed(String)
    }

    private static func parseEnvValue(_ raw: String) -> ValueParseResult {
        let val = trimLeftASCIISpaceOrTab(raw)
        guard let first = val.utf8.first else {
            return .success("")
        }

        switch first {
        case UInt8(ascii: "'"):
            return parseSingleQuotedValue(val)
        case UInt8(ascii: "\""):
            return parseDoubleQuotedValue(val)
        default:
            return .success(parseUnquotedValue(raw))
        }
    }

    private static func parseSingleQuotedValue(_ val: String) -> ValueParseResult {
        let bytes = Array(val.utf8)
        guard let relEnd = bytes[1...].firstIndex(of: UInt8(ascii: "'")) else {
            return .malformed("unclosed single quote")
        }
        let trailing = trimUnicodeSpace(String(decoding: bytes[(relEnd + 1)...], as: UTF8.self))
        if !trailing.isEmpty && !trailing.hasPrefix("#") {
            return .malformed("unexpected trailing text after closing single quote")
        }
        let inner = String(decoding: bytes[1..<relEnd], as: UTF8.self)
        return .success(inner)
    }

    private static func parseDoubleQuotedValue(_ val: String) -> ValueParseResult {
        let bytes = Array(val.utf8)
        var out: [UInt8] = []
        out.reserveCapacity(bytes.count)

        var closed = false
        var endIdx = 0
        var i = 1
        while i < bytes.count {
            let ch = bytes[i]
            if ch == UInt8(ascii: "\\") && i + 1 < bytes.count {
                let next = bytes[i + 1]
                if next == UInt8(ascii: "\"") || next == UInt8(ascii: "\\") {
                    out.append(next)
                    i += 2
                    continue
                }
                // Preserve other backslash sequences literally (e.g. Windows paths).
                out.append(UInt8(ascii: "\\"))
                out.append(next)
                i += 2
                continue
            }
            if ch == UInt8(ascii: "\"") {
                closed = true
                endIdx = i
                break
            }
            out.append(ch)
            i += 1
        }

        if !closed {
            return .malformed("unclosed double quote")
        }

        let trailing = trimUnicodeSpace(String(decoding: bytes[(endIdx + 1)...], as: UTF8.self))
        if !trailing.isEmpty && !trailing.hasPrefix("#") {
            return .malformed("unexpected trailing text after closing double quote")
        }
        return .success(String(decoding: out, as: UTF8.self))
    }

    private static func parseUnquotedValue(_ raw: String) -> String {
        let bytes = Array(raw.utf8)
        var sliceEnd = bytes.count
        for i in 0..<bytes.count {
            if bytes[i] == UInt8(ascii: "#"),
               i > 0,
               bytes[i - 1] == UInt8(ascii: " ") || bytes[i - 1] == UInt8(ascii: "\t") {
                sliceEnd = i
                break
            }
        }
        let truncated = String(decoding: bytes[0..<sliceEnd], as: UTF8.self)
        return trimUnicodeSpace(truncated)
    }

    internal static func trimLeftASCIISpaceOrTab(_ s: String) -> String {
        let bytes = Array(s.utf8)
        var start = 0
        while start < bytes.count && (bytes[start] == UInt8(ascii: " ") || bytes[start] == UInt8(ascii: "\t")) {
            start += 1
        }
        return String(decoding: bytes[start...], as: UTF8.self)
    }

    internal static func trimUnicodeSpace(_ s: String) -> String {
        s.trimmingCharacters(in: .whitespacesAndNewlines)
    }
}
