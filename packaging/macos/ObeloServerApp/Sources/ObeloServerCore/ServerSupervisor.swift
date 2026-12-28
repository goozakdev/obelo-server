import Darwin
import Foundation

public enum TerminationKind: Equatable, Sendable {
    case exit
    case signal
}

public enum ServerState: Equatable, Sendable {
    case stopped
    case starting(port: Int)
    case running(pid: Int32, port: Int, browserURL: String)
    case stopping
    case exited(code: Int32, kind: TerminationKind)
    case failedToStart(message: String)

    /// Human-readable status text shown at the top of the menu bar menu.
    public var statusMenuTitle: String {
        switch self {
        case .stopped:
            return "Status: Stopped"
        case .starting:
            return "Starting…"
        case .running(_, let port, _):
            return "Running on port \(port)"
        case .stopping:
            return "Stopping…"
        case .exited(let code, .exit):
            return "Status: Stopped (exit code \(code))"
        case .exited(let sig, .signal):
            return "Status: Stopped (signal \(sig))"
        case .failedToStart(let message):
            return "Status: Failed (\(message))"
        }
    }

    public var isStopping: Bool {
        if case .stopping = self { return true }
        return false
    }
}

/// Supervises the bundled `obelo` child process: environment setup, log
/// rotation and redirection, readiness transition, unexpected exit reporting,
/// and graceful SIGTERM → SIGKILL shutdown.
public final class ServerSupervisor: @unchecked Sendable {
    public typealias StateObserver = @Sendable (ServerState) -> Void
    public typealias ReadinessChecker = @Sendable (_ host: String, _ port: Int) -> Bool

    public let paths: ObeloPaths
    public let shutdownTimeout: TimeInterval
    public let readinessProbeTimeout: TimeInterval
    public let maxLogBytes: UInt64

    private let baseEnvironmentProvider: () -> [String: String]
    private let readinessChecker: ReadinessChecker
    private let processArguments: [String]
    private let lock = NSLock()
    private let lifecycleQueue = DispatchQueue(label: "dev.goozak.obelo-server.supervisor", qos: .userInitiated)

    private var currentState: ServerState = .stopped
    private var activeProcess: Process?
    private var activeLogHandle: FileHandle?
    private var activeExitSemaphore: DispatchSemaphore?
    private var activeGeneration: UInt64 = 0
    private var intentionalStopGeneration: UInt64?
    private var observer: StateObserver?

    public init(
        paths: ObeloPaths = ObeloPaths(),
        shutdownTimeout: TimeInterval = 10.0,
        readinessProbeTimeout: TimeInterval = 5.0,
        maxLogBytes: UInt64 = LogRotation.defaultMaxBytes,
        processArguments: [String] = [],
        baseEnvironmentProvider: @escaping () -> [String: String] = { ProcessInfo.processInfo.environment },
        readinessChecker: @escaping ReadinessChecker = { ServerSupervisor.canConnectTCP(host: $0, port: $1) }
    ) {
        self.paths = paths
        self.shutdownTimeout = shutdownTimeout
        self.readinessProbeTimeout = readinessProbeTimeout
        self.maxLogBytes = maxLogBytes
        self.processArguments = processArguments
        self.baseEnvironmentProvider = baseEnvironmentProvider
        self.readinessChecker = readinessChecker
    }

    public var state: ServerState {
        lock.lock()
        defer { lock.unlock() }
        return currentState
    }

    public func setStateObserver(_ observer: StateObserver?) {
        lock.lock()
        self.observer = observer
        let snapshot = currentState
        lock.unlock()
        observer?(snapshot)
    }

    /// Resolves the current clickable browser URL by reading `obelo.env` fresh
    /// (with process environment precedence matching `internal/config/browser_url.go`).
    public func currentBrowserEndpoint() -> BrowserURL.ResolvedEndpoint {
        BrowserURL.resolveEndpointFromEnvFile(
            envFilePath: paths.envFile.path,
            processEnvironment: baseEnvironmentProvider()
        )
    }

    /// Builds the child environment for `obelo`, inheriting `baseEnvironment`
    /// and ensuring `OBELO_ENV_FILE` and `OBELO_DATA_DIR` are set.
    ///
    /// Precedence for `OBELO_DATA_DIR`:
    /// 1. Explicit non-empty value already present in `baseEnvironment`.
    /// 2. Explicit non-empty value configured in `obelo.env`.
    /// 3. Standardized macOS data directory (`paths.dataDirectory.path`).
    public static func buildChildEnvironment(
        baseEnvironment: [String: String],
        paths: ObeloPaths,
        envFileValues: [String: String]? = nil
    ) -> [String: String] {
        var env = baseEnvironment
        env[EnvFile.envFileVar] = paths.envFile.path

        if let existing = baseEnvironment["OBELO_DATA_DIR"], !existing.isEmpty {
            env["OBELO_DATA_DIR"] = existing
        } else if let fileDataDir = envFileValues?["OBELO_DATA_DIR"], !fileDataDir.isEmpty {
            env["OBELO_DATA_DIR"] = fileDataDir
        } else {
            env["OBELO_DATA_DIR"] = paths.dataDirectory.path
        }

        return env
    }

    /// Starts the `obelo` server process asynchronously on the supervisor queue.
    public func startAsync(completion: (@Sendable () -> Void)? = nil) {
        lifecycleQueue.async { [weak self] in
            self?.startSync()
            completion?()
        }
    }

    /// Starts the `obelo` server process synchronously. No-op if already running.
    public func startSync() {
        lock.lock()
        if let proc = activeProcess, proc.isRunning {
            lock.unlock()
            return
        }
        lock.unlock()

        do {
            try paths.ensureDirectoriesExist()
            _ = try StarterEnvFile.createIfMissing(at: paths.envFile)
        } catch {
            updateState(.failedToStart(message: error.localizedDescription))
            return
        }

        let logHandle: FileHandle
        do {
            logHandle = try LogRotation.openForAppending(
                logFileURL: paths.logFile,
                maxBytes: maxLogBytes
            )
        } catch {
            updateState(.failedToStart(message: "cannot open log: \(error.localizedDescription)"))
            return
        }

        let fm = FileManager.default
        guard fm.isExecutableFile(atPath: paths.serverBinary.path) else {
            writeWrapperLog("Server binary not found or not executable at \(paths.serverBinary.path)", to: logHandle)
            try? logHandle.close()
            updateState(.failedToStart(message: "obelo binary missing"))
            return
        }

        let baseEnv = baseEnvironmentProvider()
        let envFileValues = (try? EnvFile.read(atPath: paths.envFile.path)) ?? nil
        let endpoint = BrowserURL.resolveEndpointFromEnvFile(
            envFilePath: paths.envFile.path,
            processEnvironment: baseEnv
        )
        let childEnv = Self.buildChildEnvironment(
            baseEnvironment: baseEnv,
            paths: paths,
            envFileValues: envFileValues
        )

        let process = Process()
        process.executableURL = paths.serverBinary
        process.arguments = processArguments
        process.environment = childEnv
        process.standardOutput = logHandle
        process.standardError = logHandle

        let exitSemaphore = DispatchSemaphore(value: 0)

        lock.lock()
        activeGeneration &+= 1
        let generation = activeGeneration
        intentionalStopGeneration = nil
        activeProcess = process
        activeLogHandle = logHandle
        activeExitSemaphore = exitSemaphore
        lock.unlock()

        updateState(.starting(port: endpoint.port))
        writeWrapperLog(
            "Starting \(paths.serverBinary.path) (UI: \(endpoint.urlString), data dir: \(childEnv["OBELO_DATA_DIR"] ?? paths.dataDirectory.path))",
            to: logHandle
        )

        process.terminationHandler = { [weak self] terminated in
            exitSemaphore.signal()
            self?.handleProcessTermination(terminated, generation: generation)
        }

        do {
            try process.run()
        } catch {
            writeWrapperLog("Failed to launch obelo: \(error.localizedDescription)", to: logHandle)
            lock.lock()
            if activeGeneration == generation {
                activeProcess = nil
                activeLogHandle = nil
                activeExitSemaphore = nil
            }
            lock.unlock()
            try? logHandle.close()
            updateState(.failedToStart(message: error.localizedDescription))
            return
        }

        let pid = process.processIdentifier
        if readinessProbeTimeout <= 0 {
            transitionToRunningIfActive(
                generation: generation,
                pid: pid,
                endpoint: endpoint
            )
        } else {
            beginReadinessProbe(
                generation: generation,
                pid: pid,
                endpoint: endpoint
            )
        }
    }

    /// Gracefully stops the running `obelo` child process: sends `SIGTERM`,
    /// waits up to `timeout` seconds (default `shutdownTimeout` = 10s), and
    /// escalates to `SIGKILL` only if the process is still alive.
    public func stopSync(timeout: TimeInterval? = nil) {
        let effectiveTimeout = timeout ?? shutdownTimeout

        lock.lock()
        guard let process = activeProcess else {
            currentState = .stopped
            let obs = observer
            lock.unlock()
            obs?(.stopped)
            return
        }
        let generation = activeGeneration
        intentionalStopGeneration = generation
        let logHandle = activeLogHandle
        let semaphore = activeExitSemaphore
        lock.unlock()

        updateState(.stopping)

        if process.isRunning {
            let pid = process.processIdentifier
            if let handle = logHandle {
                writeWrapperLog("Stopping obelo (pid \(pid)) via SIGTERM", to: handle)
            }
            Darwin.kill(pid, SIGTERM)

            if let semaphore = semaphore {
                let deadline = DispatchTime.now() + effectiveTimeout
                let waitResult = semaphore.wait(timeout: deadline)
                if waitResult == .timedOut && process.isRunning {
                    if let handle = logHandle {
                        writeWrapperLog(
                            "obelo (pid \(pid)) did not exit within \(Int(effectiveTimeout.rounded()))s; sending SIGKILL",
                            to: handle
                        )
                    }
                    Darwin.kill(pid, SIGKILL)
                    _ = semaphore.wait(timeout: .now() + 2.0)
                }
            }
        }

        lock.lock()
        if activeGeneration == generation {
            let handleToClose = activeLogHandle
            activeProcess = nil
            activeLogHandle = nil
            activeExitSemaphore = nil
            lock.unlock()
            try? handleToClose?.close()
        } else {
            lock.unlock()
        }

        updateState(.stopped)
    }

    /// Gracefully stops and relaunches `obelo` asynchronously (picking up any
    /// edits made to `obelo.env`).
    public func restartAsync(completion: (@Sendable () -> Void)? = nil) {
        lifecycleQueue.async { [weak self] in
            guard let self else { return }
            self.stopSync()
            self.startSync()
            completion?()
        }
    }

    /// Synchronously restarts `obelo` (primarily useful for tests).
    public func restartSync() {
        stopSync()
        startSync()
    }

    private func handleProcessTermination(_ process: Process, generation: UInt64) {
        lock.lock()
        let isActive = (activeGeneration == generation)
        let wasIntentional = (intentionalStopGeneration == generation)
        let logHandle = isActive ? activeLogHandle : nil
        if isActive && !wasIntentional {
            activeProcess = nil
            activeLogHandle = nil
            activeExitSemaphore = nil
        }
        lock.unlock()

        guard isActive, !wasIntentional else {
            return
        }

        let kind: TerminationKind = (process.terminationReason == .uncaughtSignal) ? .signal : .exit
        let code = process.terminationStatus

        if let handle = logHandle {
            switch kind {
            case .exit:
                writeWrapperLog("obelo exited unexpectedly (exit code \(code))", to: handle)
            case .signal:
                writeWrapperLog("obelo terminated unexpectedly (signal \(code))", to: handle)
            }
            try? handle.close()
        }

        updateState(.exited(code: code, kind: kind))
    }

    private func beginReadinessProbe(
        generation: UInt64,
        pid: Int32,
        endpoint: BrowserURL.ResolvedEndpoint
    ) {
        let probeHost = endpoint.host
        let probePort = endpoint.port
        let timeout = readinessProbeTimeout
        let checker = readinessChecker

        DispatchQueue.global(qos: .utility).async { [weak self] in
            let deadline = Date().addingTimeInterval(timeout)
            while Date() < deadline {
                guard let self, self.isGenerationStillRunning(generation) else {
                    return
                }
                if checker(probeHost, probePort) {
                    self.transitionToRunningIfActive(generation: generation, pid: pid, endpoint: endpoint)
                    return
                }
                Thread.sleep(forTimeInterval: 0.1)
            }
            // Still alive after probe window — mark running so UI isn't stuck on "Starting…".
            self?.transitionToRunningIfActive(generation: generation, pid: pid, endpoint: endpoint)
        }
    }

    private func isGenerationStillRunning(_ generation: UInt64) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        guard activeGeneration == generation,
              intentionalStopGeneration != generation,
              let process = activeProcess else {
            return false
        }
        return process.isRunning
    }

    private func transitionToRunningIfActive(
        generation: UInt64,
        pid: Int32,
        endpoint: BrowserURL.ResolvedEndpoint
    ) {
        lock.lock()
        guard activeGeneration == generation,
              intentionalStopGeneration != generation,
              let process = activeProcess,
              process.isRunning else {
            lock.unlock()
            return
        }
        let nextState = ServerState.running(
            pid: pid,
            port: endpoint.port,
            browserURL: endpoint.urlString
        )
        currentState = nextState
        let obs = observer
        lock.unlock()

        obs?(nextState)
    }

    private func updateState(_ nextState: ServerState) {
        lock.lock()
        currentState = nextState
        let obs = observer
        lock.unlock()
        obs?(nextState)
    }

    private func writeWrapperLog(_ message: String, to handle: FileHandle) {
        let timestamp = ISO8601DateFormatter().string(from: Date())
        let line = "\(timestamp) [obelo-app] \(message)\n"
        if let data = line.data(using: .utf8) {
            try? handle.write(contentsOf: data)
        }
    }

    /// Lightweight non-blocking TCP connect check against `(host, port)`.
    public static func canConnectTCP(host: String, port: Int) -> Bool {
        var hints = addrinfo(
            ai_flags: 0,
            ai_family: AF_UNSPEC,
            ai_socktype: SOCK_STREAM,
            ai_protocol: IPPROTO_TCP,
            ai_addrlen: 0,
            ai_canonname: nil,
            ai_addr: nil,
            ai_next: nil
        )
        var result: UnsafeMutablePointer<addrinfo>?
        let status = getaddrinfo(host, String(port), &hints, &result)
        guard status == 0, let head = result else {
            return false
        }
        defer { freeaddrinfo(head) }

        var ptr: UnsafeMutablePointer<addrinfo>? = head
        while let info = ptr?.pointee {
            let sock = Darwin.socket(info.ai_family, info.ai_socktype, info.ai_protocol)
            if sock >= 0 {
                defer { Darwin.close(sock) }
                // Set a short connect timeout (100ms) using non-blocking connect + poll.
                let flags = fcntl(sock, F_GETFL, 0)
                _ = fcntl(sock, F_SETFL, flags | O_NONBLOCK)

                let rc = Darwin.connect(sock, info.ai_addr, info.ai_addrlen)
                if rc == 0 {
                    return true
                }
                if errno == EINPROGRESS {
                    var pfd = pollfd(fd: sock, events: Int16(POLLOUT), revents: 0)
                    if Darwin.poll(&pfd, 1, 100) > 0 {
                        var soErr: Int32 = 0
                        var len = socklen_t(MemoryLayout<Int32>.size)
                        if getsockopt(sock, SOL_SOCKET, SO_ERROR, &soErr, &len) == 0 && soErr == 0 {
                            return true
                        }
                    }
                }
            }
            ptr = info.ai_next
        }
        return false
    }
}
