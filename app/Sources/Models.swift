import Foundation

struct DaemonStatus: Codable, Equatable {
    var version: String
    var baseReady: Bool
    var baseName: String
    var templateVersion: Int
    var indexReady: Bool
    var indexWaiting: Bool?
    var upstreamAgent: Bool
    var sandboxes: Int
    var updateAvailable: Bool?
    var updateVersion: String?
    var updateSize: Int64?
}

struct LogInfo: Codable, Equatable { var path: String; var text: String }

struct UpdateInfo: Codable {
    var current: String
    var channel: String
    var latest: String
    var available: Bool
    var notes: String
    var url: String
    var size: Int64?
    var checkedUnix: Int64
    var error: String?
    var updatable: Bool
    var reason: String?
}

struct ClaudeInfo: Codable, Hashable {
    var name: String
    var folder: String
    var window: Bool
    var running: Bool?
    var rc: Bool
    var rcUrl: String
    var rcAction: String   // "", "activating", "failed", "waiting"
    var restartReasons: [String]?   // "unknown", "guidance", "mcp"; empty when nothing to do
}

struct SandboxInfo: Codable, Identifiable, Hashable {
    var name: String
    var vm: String
    var status: String
    var repo: String
    var templateVersion: Int
    var createdUnix: Int64
    var cpus: Int
    var memory: Int64
    var disk: Int64
    var claudeSessions: [ClaudeInfo]
    var activeGrants: Int
    var pendingRequests: Int
    var claudeLoggedIn: Bool?
    var opencodeLoggedIn: Bool?
    var claudeInstalled: Bool?
    var opencodeInstalled: Bool?
    var opencodeRunning: Bool?
    var opencodeRestartReasons: [String]?   // "unknown", "guidance", "mcp"; empty when nothing to do
    var opencodePort: Int?
    var browserEnabled: Bool?
    var browserUrl: String?   // loopback login URL while the browser runs
    var hostDiskUsed: Int64
    var guestDiskUsed: Int64
    var guestDiskSize: Int64
    var probeError: String?
    var hasGithubToken: Bool
    var skillsMount: Bool?   // false: the VM is running without the shared-skills mount (stop/start adds it)
    var id: String { name }
    var running: Bool { status == "Running" }
}

struct SSHInfo: Codable, Hashable {
    var hostKeyFingerprints: [String]
    var source: String
    var defaultKey: String
    var defaultUser: String
    var requestedUser: String
    var suggestedMinutes: Int
}

struct GitHubDetail: Codable, Hashable {
    var repo: String
    var hasToken: Bool
    var link: String
    var hint: String
}

/// Detail of a git request (kind gitgrant or ghaction), see docs/GITHUB.md.
struct GitDetail: Codable, Hashable {
    var kind: String
    var repo: String
    var repos: [String]?   // all repositories of a multi-repo grant request (nil for one)
    var write: Bool?
    var workflows: Bool?   // the assistant also asks to change .github/workflows
    var minutes: Int?
    var action: String?
    var summary: [String]?
    var others: [String]?
    var maxMinutes: Int?
}

struct GitGrantInfo: Codable, Identifiable, Hashable {
    var id: Int64
    var sandbox: String
    var folder: String
    var repo: String
    var write: Bool
    var reason: String
    var expiresUnix: Int64
    var window: Bool?   // full repo access granted by the user (push, pull requests and CI re-runs without asking)
    var merge: Bool?    // window only: merging pull requests included
    var createdUnix: Int64?
    var workflows: Bool?   // the token may also change .github/workflows
    var listID: String { "git-\(id)" }
}

struct GitHubAppInstallation: Codable, Hashable {
    var id: Int64; var account: String; var permissions: [String: String]?; var accountType: String?
    /// The installation's page on GitHub, where a new permission of the app is reviewed and accepted.
    var pageURL: URL? {
        URL(string: accountType == "Organization" ? "https://github.com/organizations/\(account)/settings/installations/\(id)" : "https://github.com/settings/installations/\(id)")
    }
}
struct GitHubAppStatus: Codable, Hashable {
    var configured: Bool
    var name: String?
    var slug: String?
    var appId: Int64?
    var installUrl: String?
    var settingsUrl: String?
    var installations: [GitHubAppInstallation]
    var appPermissions: [String: String]?   // what the app itself has; an installation may still lack a new permission
    var error: String?
}
struct URLResult: Codable { var url: String }
struct GitDecideBody: Encodable { var id: Int64; var allow: Bool; var minutes: Int = 0; var write: Bool = false; var note: String = ""; var window: Bool = false; var merge: Bool = false; var workflows: Bool = false }
struct GitWindowBody: Encodable { var sandbox: String; var repo: String; var minutes: Int; var merge: Bool; var workflows: Bool }

struct SkillFileDetail: Codable, Hashable {
    var path: String
    var op: String     // create, modify, delete, unchanged
    var diff: String   // unified-style text: "+"/"-"/" " lines and "@@" headers
}

struct RequestInfo: Codable, Identifiable, Hashable {
    var id: Int64
    var sandbox: String
    var folder: String
    var kind: String
    var path: String
    var reason: String
    var status: String
    var createdUnix: Int64
    var expiresUnix: Int64?   // pending: when the request lapses without an answer (older daemons: nil)
    var bytes: Int64
    var files: Int64
    var large: Bool
    var ssh: SSHInfo?
    var github: GitHubDetail?
    var git: GitDetail?
    var skill: [SkillFileDetail]?
    var pending: Bool { status == "pending" }
    // Request and grant ids come from different tables and can be equal: give the list rows distinct identities.
    var listID: String { "request-\(id)" }
    var historyID: String { "history-\(id)" }
}

struct GrantInfo: Codable, Identifiable, Hashable {
    var id: Int64
    var sandbox: String
    var folder: String
    var host: String
    var keyFingerprint: String
    var user: String
    var expiresUnix: Int64
    var perConnection: Bool
    var revoked: Bool
    var active: Bool
    var hostKeyFingerprints: [String]
    var reason: String?
    var createdUnix: Int64?
    var auth: String?   // "password" for a password grant, empty for a key
    var isPassword: Bool { auth == "password" }
    var listID: String { "grant-\(id)" }
}

struct AuditEntry: Codable, Identifiable, Hashable {
    var tsUnix: Int64
    var actor: String
    var event: String
    var sandbox: String
    var folder: String
    var detail: String
    var id: String { "\(tsUnix)-\(actor)-\(event)-\(sandbox)-\(folder)-\(detail.hashValue)" }
}

struct KeyInfo: Codable, Identifiable, Hashable {
    var fingerprint: String
    var comment: String
    var type: String
    var loaded: Bool?      // in the ssh-agent (no passphrase needed)
    var encrypted: Bool?   // key file that needs a passphrase
    var id: String { fingerprint }
}
struct KeysResponse: Codable { var keys: [KeyInfo]; var error: String? }

struct Blocklist: Codable, Equatable { var paths: [String]; var names: [String] }

struct Job: Codable { var id: Int64; var kind: String; var state: String; var step: String?; var error: String?; var log: [String]? }
struct Message: Codable { var message: String? }

struct DecideBody: Encodable { var id: Int64; var allow: Bool; var confirmLarge: Bool = false; var note: String = "" }
struct SSHDecideBody: Encodable {
    var id: Int64
    var allow: Bool
    var minutes: Int
    var keyFingerprint: String
    var user: String
    var trustUnknownHost: Bool
    var passphrase: String = ""   // only for a key that is not loaded in the agent; never stored
    var auth: String = ""         // "password": password grant (no key)
    var password: String = ""     // for auth = password; daemon memory only, never stored
    var note: String = ""         // optional message shown to the agent with the decision
}
struct IDBody: Encodable { var id: Int64 }
struct ChannelBody: Encodable { var channel: String }
struct ExtendBody: Encodable { var id: Int64; var minutes: Int }
struct NameBody: Encodable { var name: String; var repo: String = ""; var force: Bool = false; var importPath: String = ""; var githubToken: String = ""; }
struct MemoryBody: Encodable { var name: String; var memory_gib: Int }
struct PathBody: Encodable { var path: String }
struct ImportPreview: Codable { var files: Int64; var bytes: Int64 }
struct YAMLBody: Encodable { var yaml: String }
struct TemplateInfo: Codable {
    var yaml: String
    var revision: Int
    var baseName: String
    var baseReady: Bool
    var path: String
    var warnings: [String]
}
struct ClaudeBody: Encodable { var sandbox: String; var folder: String }
struct ClaudeRemoveBody: Encodable { var sandbox: String; var folder: String }
struct PairLink: Codable { var url: String }
struct FolderEntry: Codable, Hashable { var folder: String; var label: String }
struct FolderBrowseResponse: Codable { var path: String; var parent: String; var folders: [FolderEntry] }
struct FolderItem: Codable, Hashable { var folder: String; var name: String; var git: Bool; var branch: String; var dirty: Bool; var modified: Int64 }
struct FolderListResponse: Codable { var folders: [FolderItem] }
struct FolderBody: Encodable {
    var sandbox: String
    var folder: String = ""
    var name: String = ""
    var gitUrl: String = ""
    var target: String = ""
    var move: Bool = false
    var force: Bool = false
}
struct NewFolderBody: Encodable { var sandbox: String; var parent: String; var name: String }
struct NewFolderResult: Codable { var path: String }

func formatBytes(_ b: Int64) -> String { ByteCountFormatter.string(fromByteCount: b, countStyle: .file) }

struct GitHubDecideBody: Encodable { var id: Int64; var allow: Bool; var token: String; var note: String = "" }
struct GitHubLink: Codable { var url: String; var hint: String }
struct SkillDecideBody: Encodable { var id: Int64; var allow: Bool; var note: String = "" }

struct EmptyBody: Encodable {}
