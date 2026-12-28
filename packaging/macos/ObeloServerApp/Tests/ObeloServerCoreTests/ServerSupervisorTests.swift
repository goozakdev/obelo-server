import Darwin
import Foundation
import Testing
@testable import ObeloServerCore

@Suite("ServerSupervisor")
struct ServerSupervisorTests {
    @Test("Builds child environment with standardized macOS paths and proper precedence")
    func buildChildEnvironmentPrecedence() {
        let paths = ObeloPaths(
            homeDirectory: URL(fileURLWithPath: "/Users/bob", isDirectory: true),
            appExecutableURL: URL(fileURLWithPath: "/Applications/Obelo Server.app/Contents/MacOS/Obelo Server")
        )

        // Default: inherits base env and sets standardized OBELO_DATA_DIR & OBELO_ENV_FILE.
        let defaultEnv = ServerSupervisor.buildChildEnvironment(
            baseEnvironment: ["PATH": "/usr/bin:/bin", "LANG": "en_US.UTF-8"],
            paths: paths,
            envFileValues: nil
        )
        #expect(defaultEnv["PATH"] == "/usr/bin:/bin")
        #expect(defaultEnv["LANG"] == "en_US.UTF-8")
        #expect(defaultEnv["OBELO_ENV_FILE"] == "/Users/bob/Library/Application Support/Obelo/obelo.env")
        #expect(defaultEnv["OBELO_DATA_DIR"] == "/Users/bob/Library/Application Support/Obelo/data")

        // Custom OBELO_DATA_DIR in obelo.env overrides default macOS path.
        let fromFileEnv = ServerSupervisor.buildChildEnvironment(
            baseEnvironment: ["PATH": "/usr/bin"],
            paths: paths,
            envFileValues: ["OBELO_DATA_DIR": "/Volumes/Media/ObeloData"]
        )
        #expect(fromFileEnv["OBELO_DATA_DIR"] == "/Volumes/Media/ObeloData")
        #expect(fromFileEnv["OBELO_ENV_FILE"] == "/Users/bob/Library/Application Support/Obelo/obelo.env")

        // Explicit process env OBELO_DATA_DIR wins over obelo.env.
        let fromBaseEnv = ServerSupervisor.buildChildEnvironment(
            baseEnvironment: ["OBELO_DATA_DIR": "/tmp/override"],
            paths: paths,
            envFileValues: ["OBELO_DATA_DIR": "/Volumes/Media/ObeloData"]
        )
        #expect(fromBaseEnv["OBELO_DATA_DIR"] == "/tmp/override")
    }

    @Test("Reports failedToStart cleanly when sibling obelo binary is missing")
    func missingBinarySetsFailedToStartState() throws {
        let dir = try makeTempDir()
        defer { try? FileManager.default.removeItem(at: dir) }

        let paths = ObeloPaths(
            homeDirectory: dir,
            appExecutableURL: dir.appendingPathComponent("bin/Obelo Server")
        )
        let supervisor = ServerSupervisor(
            paths: paths,
            readinessProbeTimeout: 0,
            baseEnvironmentProvider: { [:] }
        )

        supervisor.startSync()

        if case .failedToStart = supervisor.state {
            // expected
        } else {
            Issue.record("Expected .failedToStart, got \(supervisor.state)")
        }
        #expect(FileManager.default.fileExists(atPath: paths.envFile.path))
        let log = try String(contentsOf: paths.logFile, encoding: .utf8)
        #expect(log.contains("Server binary not found"))
    }

    @Test("Launches obelo, restarts with updated obelo.env, and stops gracefully via SIGTERM")
    func startGracefulSIGTERMAndRestartPicksUpEnvEdits() throws {
        let dir = try makeTempDir()
        defer { try? FileManager.default.removeItem(at: dir) }

        let paths = try makePathsWithScript(
            in: dir,
            scriptBody: """
            #!/bin/sh
            trap 'echo "GOT_SIGTERM"; exit 0' TERM
            echo "DATA_DIR=$OBELO_DATA_DIR"
            echo "ENV_FILE=$OBELO_ENV_FILE"
            while true; do sleep 0.05; done
            """
        )

        let supervisor = ServerSupervisor(
            paths: paths,
            shutdownTimeout: 5.0,
            readinessProbeTimeout: 0,
            baseEnvironmentProvider: { ["PATH": "/usr/bin:/bin"] }
        )
        defer { supervisor.stopSync(timeout: 2.0) }

        supervisor.startSync()
        if case .running(_, let port1, let url1) = supervisor.state {
            #expect(port1 == 8080)
            #expect(url1 == "http://localhost:8080")
            #expect(supervisor.state.statusMenuTitle == "Running on port 8080")
        } else {
            Issue.record("Expected .running on default port, got \(supervisor.state)")
            return
        }

        // Edit obelo.env to change listen port, then restart.
        try "OBELO_LISTEN_ADDR=:9292\n".write(to: paths.envFile, atomically: true, encoding: .utf8)
        supervisor.restartSync()

        if case .running(_, let port2, let url2) = supervisor.state {
            #expect(port2 == 9292)
            #expect(url2 == "http://localhost:9292")
            #expect(supervisor.currentBrowserEndpoint().urlString == "http://localhost:9292")
        } else {
            Issue.record("Expected .running on port 9292 after restart, got \(supervisor.state)")
            return
        }

        // Brief pause so the child shell has installed its SIGTERM trap and flushed stdout.
        Thread.sleep(forTimeInterval: 0.15)
        supervisor.stopSync(timeout: 5.0)
        #expect(supervisor.state == .stopped)

        let log = try String(contentsOf: paths.logFile, encoding: .utf8)
        #expect(log.contains("DATA_DIR=\(paths.dataDirectory.path)"))
        #expect(log.contains("ENV_FILE=\(paths.envFile.path)"))
        #expect(log.contains("GOT_SIGTERM"))
    }

    @Test("Updates status and logs output on unexpected child exit")
    func unexpectedExitUpdatesStatus() throws {
        let dir = try makeTempDir()
        defer { try? FileManager.default.removeItem(at: dir) }

        let paths = try makePathsWithScript(
            in: dir,
            scriptBody: """
            #!/bin/sh
            echo "fatal boom" >&2
            exit 42
            """
        )

        let exitedSemaphore = DispatchSemaphore(value: 0)
        let supervisor = ServerSupervisor(
            paths: paths,
            readinessProbeTimeout: 0,
            baseEnvironmentProvider: { ["PATH": "/usr/bin:/bin"] }
        )
        supervisor.setStateObserver { state in
            if case .exited(42, .exit) = state {
                exitedSemaphore.signal()
            }
        }

        supervisor.startSync()
        let waited = exitedSemaphore.wait(timeout: .now() + 5.0)
        #expect(waited == .success)

        #expect(supervisor.state == .exited(code: 42, kind: .exit))
        #expect(supervisor.state.statusMenuTitle == "Status: Stopped (exit code 42)")

        let log = try String(contentsOf: paths.logFile, encoding: .utf8)
        #expect(log.contains("fatal boom"))
        #expect(log.contains("exit code 42"))
    }

    @Test("Escalates to SIGKILL when child ignores SIGTERM beyond shutdown timeout")
    func stubbornProcessEscalatesToSIGKILL() throws {
        let dir = try makeTempDir()
        defer { try? FileManager.default.removeItem(at: dir) }

        let paths = try makePathsWithScript(
            in: dir,
            scriptBody: """
            #!/bin/sh
            trap '' TERM
            while true; do sleep 0.1; done
            """
        )

        let supervisor = ServerSupervisor(
            paths: paths,
            shutdownTimeout: 0.4,
            readinessProbeTimeout: 0,
            baseEnvironmentProvider: { ["PATH": "/usr/bin:/bin"] }
        )
        defer { supervisor.stopSync(timeout: 1.0) }

        supervisor.startSync()
        let pid: Int32
        if case .running(let runningPID, _, _) = supervisor.state {
            pid = runningPID
        } else {
            Issue.record("Expected .running, got \(supervisor.state)")
            return
        }

        // Brief pause so the shell installs its SIGTERM trap before we send SIGTERM.
        Thread.sleep(forTimeInterval: 0.15)
        supervisor.stopSync(timeout: 0.4)

        #expect(supervisor.state == .stopped)
        // Confirm the process is no longer alive (kill(pid, 0) fails with ESRCH).
        #expect(Darwin.kill(pid, 0) != 0)

        let log = try String(contentsOf: paths.logFile, encoding: .utf8)
        #expect(log.contains("sending SIGKILL"))
    }

    @Test("Transitions from starting to running once readiness probe succeeds")
    func readinessProbeTransitionsStartingToRunning() throws {
        let dir = try makeTempDir()
        defer { try? FileManager.default.removeItem(at: dir) }

        let paths = try makePathsWithScript(
            in: dir,
            scriptBody: """
            #!/bin/sh
            trap 'exit 0' TERM
            while true; do sleep 0.1; done
            """
        )
        try paths.ensureDirectoriesExist()
        try "OBELO_LISTEN_ADDR=127.0.0.1:9393\n".write(to: paths.envFile, atomically: true, encoding: .utf8)

        final class ProbeRecorder: @unchecked Sendable {
            private let lock = NSLock()
            private var count = 0
            private var states: [ServerState] = []

            func recordProbe() -> Bool {
                lock.lock()
                defer { lock.unlock() }
                count += 1
                return count >= 2
            }

            func recordState(_ state: ServerState) {
                lock.lock()
                defer { lock.unlock() }
                states.append(state)
            }

            func snapshotStates() -> [ServerState] {
                lock.lock()
                defer { lock.unlock() }
                return states
            }
        }

        let recorder = ProbeRecorder()
        let runningSem = DispatchSemaphore(value: 0)

        let supervisor = ServerSupervisor(
            paths: paths,
            shutdownTimeout: 2.0,
            readinessProbeTimeout: 3.0,
            baseEnvironmentProvider: { ["PATH": "/usr/bin:/bin"] },
            readinessChecker: { host, port in
                #expect(host == "127.0.0.1")
                #expect(port == 9393)
                return recorder.recordProbe()
            }
        )
        defer { supervisor.stopSync(timeout: 2.0) }

        supervisor.setStateObserver { state in
            recorder.recordState(state)
            if case .running(_, 9393, "http://127.0.0.1:9393") = state {
                runningSem.signal()
            }
        }

        supervisor.startSync()
        #expect(runningSem.wait(timeout: .now() + 3.0) == .success)
        #expect(recorder.snapshotStates().contains(.starting(port: 9393)))

        if case .running(_, let runningPort, let url) = supervisor.state {
            #expect(runningPort == 9393)
            #expect(url == "http://127.0.0.1:9393")
        } else {
            Issue.record("Expected .running on port 9393, got \(supervisor.state)")
        }
    }

    private func makeTempDir() throws -> URL {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("obelo-supervisor-tests-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        return dir
    }

    private func makePathsWithScript(in dir: URL, scriptBody: String) throws -> ObeloPaths {
        let binDir = dir.appendingPathComponent("MacOS", isDirectory: true)
        try FileManager.default.createDirectory(at: binDir, withIntermediateDirectories: true)
        let appExe = binDir.appendingPathComponent("Obelo Server")
        let obeloExe = binDir.appendingPathComponent("obelo")

        try scriptBody.write(to: obeloExe, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: obeloExe.path)

        return ObeloPaths(homeDirectory: dir, appExecutableURL: appExe)
    }
}
