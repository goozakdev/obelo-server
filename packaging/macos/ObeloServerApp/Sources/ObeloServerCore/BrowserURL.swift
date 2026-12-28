import Darwin
import Foundation

/// Converts `OBELO_LISTEN_ADDR` into a clickable local HTTP URL using the exact
/// rules of Go's `internal/config/browser_url.go`.
public enum BrowserURL {
    public static let defaultPort: Int = 8080
    public static let defaultURLString: String = "http://localhost:8080"

    public struct ResolvedEndpoint: Equatable, Sendable {
        public let host: String
        public let port: Int
        public let urlString: String

        public var url: URL {
            URL(string: urlString) ?? URL(string: BrowserURL.defaultURLString)!
        }
    }

    /// Resolves `listenAddr` into a clickable HTTP URL string.
    public static func resolve(listenAddr: String) -> String {
        resolveEndpoint(listenAddr: listenAddr).urlString
    }

    /// Resolves `listenAddr` into structured host, port, and URL components.
    public static func resolveEndpoint(listenAddr: String) -> ResolvedEndpoint {
        let fallback = ResolvedEndpoint(
            host: "localhost",
            port: defaultPort,
            urlString: defaultURLString
        )

        let addr = EnvFile.trimUnicodeSpace(listenAddr)
        if addr.isEmpty {
            return fallback
        }

        guard let (rawHost, rawPort) = splitHostPort(addr) else {
            return fallback
        }

        guard !rawPort.isEmpty,
              rawPort.utf8.allSatisfy({ $0 >= UInt8(ascii: "0") && $0 <= UInt8(ascii: "9") }),
              let port = Int(rawPort),
              (1...65535).contains(port) else {
            return fallback
        }

        var host = EnvFile.trimUnicodeSpace(rawHost)
        if host.isEmpty || host == "*" {
            host = "localhost"
        } else if let ipKind = parseIPAddress(host) {
            if ipKind.isUnspecified {
                host = "localhost"
            }
        } else if host.contains(where: { $0 == " " || $0 == "\t" || $0 == "/" || $0 == "\\" || $0 == "?" || $0 == "#" }) {
            return fallback
        }

        let joined = joinHostPort(host: host, port: String(port))
        return ResolvedEndpoint(
            host: host,
            port: port,
            urlString: "http://\(joined)"
        )
    }

    /// Resolves the clickable local browser URL with the same precedence as
    /// server startup: explicit process `OBELO_LISTEN_ADDR` (even if empty)
    /// wins over `envFilePath`, which wins over the default (`:8080`), without
    /// mutating the process environment.
    public static func resolveFromEnvFile(
        envFilePath: String,
        processEnvironment: [String: String] = ProcessInfo.processInfo.environment
    ) -> String {
        resolveEndpointFromEnvFile(
            envFilePath: envFilePath,
            processEnvironment: processEnvironment
        ).urlString
    }

    /// Structured counterpart to `resolveFromEnvFile`.
    public static func resolveEndpointFromEnvFile(
        envFilePath: String,
        processEnvironment: [String: String] = ProcessInfo.processInfo.environment
    ) -> ResolvedEndpoint {
        if let envListenAddr = processEnvironment["OBELO_LISTEN_ADDR"] {
            return resolveEndpoint(listenAddr: envListenAddr)
        }
        guard let values = try? EnvFile.read(atPath: envFilePath) else {
            return resolveEndpoint(listenAddr: "")
        }
        return resolveEndpoint(listenAddr: values["OBELO_LISTEN_ADDR"] ?? "")
    }

    /// Matches Go's `net.SplitHostPort`.
    internal static func splitHostPort(_ hostport: String) -> (host: String, port: String)? {
        let bytes = Array(hostport.utf8)
        guard let lastColon = bytes.lastIndex(of: UInt8(ascii: ":")) else {
            return nil
        }

        let hostBytes: ArraySlice<UInt8>
        if bytes.first == UInt8(ascii: "[") {
            guard let closeBracket = bytes.firstIndex(of: UInt8(ascii: "]")) else {
                return nil
            }
            // The closing bracket must be immediately followed by the last colon.
            guard closeBracket + 1 == lastColon else {
                return nil
            }
            hostBytes = bytes[1..<closeBracket]
            // Reject stray brackets inside the bracketed host.
            if hostBytes.contains(UInt8(ascii: "[")) || hostBytes.contains(UInt8(ascii: "]")) {
                return nil
            }
        } else {
            hostBytes = bytes[0..<lastColon]
            // Unbracketed host cannot contain ':', '[', or ']'.
            if hostBytes.contains(UInt8(ascii: ":"))
                || hostBytes.contains(UInt8(ascii: "["))
                || hostBytes.contains(UInt8(ascii: "]")) {
                return nil
            }
        }

        let portBytes = bytes[(lastColon + 1)...]
        if portBytes.contains(UInt8(ascii: "[")) || portBytes.contains(UInt8(ascii: "]")) {
            return nil
        }

        return (
            String(decoding: hostBytes, as: UTF8.self),
            String(decoding: portBytes, as: UTF8.self)
        )
    }

    /// Matches Go's `net.JoinHostPort`.
    internal static func joinHostPort(host: String, port: String) -> String {
        if host.contains(":") {
            return "[\(host)]:\(port)"
        }
        return "\(host):\(port)"
    }

    private struct ParsedIP {
        let isUnspecified: Bool
    }

    private static func parseIPAddress(_ host: String) -> ParsedIP? {
        var ipv4 = in_addr()
        if inet_pton(AF_INET, host, &ipv4) == 1 {
            return ParsedIP(isUnspecified: ipv4.s_addr == 0)
        }

        var ipv6 = in6_addr()
        if inet_pton(AF_INET6, host, &ipv6) == 1 {
            let octets = withUnsafeBytes(of: &ipv6) { Array($0) }
            let allZero = octets.allSatisfy { $0 == 0 }
            // Check IPv4-mapped IPv6 unspecified address ::ffff:0.0.0.0
            let isIPv4MappedUnspecified =
                octets.count == 16
                && octets[0..<10].allSatisfy { $0 == 0 }
                && octets[10] == 0xFF
                && octets[11] == 0xFF
                && octets[12..<16].allSatisfy { $0 == 0 }
            return ParsedIP(isUnspecified: allZero || isIPv4MappedUnspecified)
        }

        return nil
    }
}
