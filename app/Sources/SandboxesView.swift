import SwiftUI
import AppKit

struct SandboxesView: View {
    @EnvironmentObject var model: AppModel
    @Local private var showCreate = false
        @Local private var deleteFor: SandboxInfo?
    @Local private var forceDeleteMsg: String?
    @Local private var forceDeleteFor: SandboxInfo?
    @Local private var baseBannerDismissed = false
    @Local private var selection: String? = nil

    func ensureSelection() {
        let names = model.sandboxes.map(\.name) + creating.map(\.name)
        if selection == nil || !names.contains(selection!) { selection = model.sandboxes.sorted { $0.name < $1.name }.first?.name ?? names.first }
    }

    var sandboxList: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 2) {
                ForEach(creating, id: \.name) { c in listRow(name: c.name, color: .orange, sub: c.step) }
                ForEach(model.sandboxes.sorted { $0.name < $1.name }) { sb in
                    let job = model.sandboxJob(of: sb.name)
                    let color: Color = job != nil ? .orange : (sb.running ? .green : .gray)
                    let claudeN = sb.claudeSessions.filter { $0.running == true }.count
                    let sub = job?.label ?? (sb.running ? (claudeN > 0 ? L("running in %lld folder(s)", claudeN) : L("Running")) : L("Stopped"))
                    listRow(name: sb.name, color: color, sub: sub, badge: sb.pendingRequests)
                }
            }.padding(8)
        }
        .frame(width: 170)
        .background(Color.secondary.opacity(0.05))
    }

    func listRow(name: String, color: Color, sub: String, badge: Int = 0) -> some View {
        Button { selection = name } label: {
            HStack(spacing: 8) {
                Circle().fill(color).frame(width: 8, height: 8)
                VStack(alignment: .leading, spacing: 1) {
                    Text(name).font(.callout.weight(selection == name ? .semibold : .regular)).lineLimit(1).truncationMode(.middle)
                    Text(sub).font(.caption2).foregroundStyle(.secondary).lineLimit(1)
                }
                Spacer(minLength: 0)
                if badge > 0 { Text("\(badge)").font(.caption2.bold()).padding(.horizontal, 5).background(.red, in: Capsule()).foregroundStyle(.white) }
            }
            .padding(.horizontal, 8).padding(.vertical, 6)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(selection == name ? Color.accentColor.opacity(0.15) : Color.clear, in: RoundedRectangle(cornerRadius: 7))
            .contentShape(Rectangle())
        }.buttonStyle(.plain)
    }

    var updateBannerText: String {
        guard let st = model.status else { return "" }
        if let size = st.updateSize, size > 0 {
            return L("Update available: version %@ (%@)", st.updateVersion ?? "", formatBytes(size))
        }
        return L("Update available: version %@", st.updateVersion ?? "")
    }

    /// Sandboxes that are being created and are not in the list yet (immediate feedback).
    var creating: [(name: String, step: String)] {
        model.running.compactMap { k, v in
            let p = k.split(separator: "|", omittingEmptySubsequences: false)
            guard p.count >= 2, p[0] == "create" else { return nil }
            let n = String(p[1])
            return model.sandboxes.contains(where: { $0.name == n }) ? nil : (n, v)
        }.sorted { $0.name < $1.name }
    }

    var body: some View {
        VStack(spacing: 0) {
            if let s = model.status, !s.baseReady, !baseBannerDismissed {
                VStack(alignment: .leading, spacing: 6) {
                    HStack(spacing: 10) {
                        Label("Base VM missing – it is built when you create the first sandbox (a few minutes).", systemImage: "info.circle")
                        Spacer()
                        if let step = model.running["base"] {
                            ProgressView().controlSize(.small)
                            Text(step).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                        } else {
                            Button("Build now") {
                                Task { if let e = await model.runJob("base", L("Building base VM (several minutes) …"), "/v1/base/build", NameBody(name: "x")) { model.setBanner(e) } }
                            }.buttonStyle(.borderedProminent).controlSize(.small)
                        }
                        Button { baseBannerDismissed = true } label: { Image(systemName: "xmark") }
                            .buttonStyle(.plain).help(L("Dismiss"))
                    }
                    JobOutput(key: "base")
                }.padding(8).frame(maxWidth: .infinity, alignment: .leading).background(.yellow.opacity(0.15))
            }
            if let st = model.status, st.updateAvailable == true {
                HStack {
                    Label(updateBannerText, systemImage: "arrow.down.circle.fill")
                    Spacer()
                    Button("Open Settings") { model.pane = .settings }
                }.padding(8).frame(maxWidth: .infinity, alignment: .leading).background(.blue.opacity(0.12))
            }
            if model.sandboxes.isEmpty && creating.isEmpty {
                ContentUnavailableView("No sandboxes", systemImage: "shield", description: Text("Create an isolated VM with \"New sandbox\"."))
            } else {
                HStack(spacing: 0) {
                    sandboxList
                    Divider()
                    ScrollView {
                        VStack(alignment: .leading, spacing: 14) {
                            ForEach(creating, id: \.name) { c in
                                if selection == c.name {
                                    VStack(alignment: .leading, spacing: 6) {
                                        HStack(spacing: 10) {
                                            ProgressView().controlSize(.small)
                                            Text(c.name).font(.headline)
                                            Text(c.step).foregroundStyle(.secondary).lineLimit(1)
                                            Spacer()
                                        }
                                        JobOutput(key: AppModel.jobKey("create", c.name))
                                    }
                                    .padding(16)
                                    .frame(maxWidth: .infinity, alignment: .leading)
                                    .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 12))
                                    .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color.secondary.opacity(0.18)))
                                }
                            }
                            if let s = model.sandboxes.first(where: { $0.name == selection }) {
                                SandboxCard(s: s, delete: { deleteFor = s })
                            }
                        }.padding(16)
                    }
                }
                .transaction { $0.animation = nil }
                .onAppear { ensureSelection() }
                .onChange(of: model.sandboxes.map(\.name)) { _, _ in ensureSelection() }
                .onChange(of: creating.map(\.name)) { _, new in if let n = new.first { selection = n } }
            }
        }
        .toolbar { Button { showCreate = true } label: { Label("New sandbox", systemImage: "plus") } }
        .sheet(isPresented: $showCreate) { CreateSandboxSheet() }
                .confirmationDialog(L("Delete sandbox \"%@\"?", deleteFor?.name ?? ""), isPresented: Binding(get: { deleteFor != nil }, set: { if !$0 { deleteFor = nil } })) {
            Button("Delete", role: .destructive) {
                if let s = deleteFor { Task { await delete(s, force: false) } }
            }
        } message: { Text("The VM and its disk are removed. Unpushed commits are checked first.") }
        .alert("Unsaved work in the VM", isPresented: Binding(get: { forceDeleteMsg != nil }, set: { if !$0 { forceDeleteMsg = nil } })) {
            Button("Delete anyway", role: .destructive) { if let s = forceDeleteFor { Task { await delete(s, force: true) } } }
            Button("Cancel", role: .cancel) {}
        } message: { Text(forceDeleteMsg ?? "") }
    }

    func delete(_ s: SandboxInfo, force: Bool) async {
        let err = await model.runJob(AppModel.jobKey("del", s.name), L("Deleting %@ …", s.name), "/v1/sandboxes/delete", NameBody(name: s.name, force: force))
        if let err {
            if err.contains("unpushed") { forceDeleteFor = s; forceDeleteMsg = err } else { model.setBanner(err) }
        }
    }
}

extension AppModel {
    /// Jobs that start, stop or restart the VM.
    func isTransitionJob(_ key: String) -> Bool { ["start|", "stop|", "memory|"].contains { key.hasPrefix($0) } }

    /// The sandbox is fully started: running, no start/stop job, and the daemon's probe of the VM has answered.
    /// Until then Claude/OpenCode state is not shown (it would be stale or an error from a VM that is still booting).
    func isReady(_ s: SandboxInfo) -> Bool {
        s.running && s.probeError == nil && s.claudeInstalled != nil
            && !jobs(of: s.name).contains { isTransitionJob($0.key) }
    }
}

struct SandboxCard: View {
    @EnvironmentObject var model: AppModel
    let s: SandboxInfo
    let delete: () -> Void
    @Local private var showMemory = false
    var busy: String? { model.sandboxJob(of: s.name)?.label }
    /// Any job of the sandbox, also one for a single folder: stopping, deleting and changing memory wait for it.
    var anyJob: Bool { !model.jobs(of: s.name).isEmpty }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            header
            meta
            if let k = (model.sandboxJob(of: s.name) ?? model.jobs(of: s.name).first)?.key { JobOutput(key: k) }
            if s.probeError != nil, s.running {
                Text("VM status currently unavailable (the VM may still be starting).").font(.caption).foregroundStyle(.secondary)
            }
            Divider()
            servicesSection
                // Start/stop in progress: the cards would show stale state and their buttons would fail.
                .opacity(transitioning ? 0.45 : 1).allowsHitTesting(!transitioning)
        }
        .padding(16)
        .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 12))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color.secondary.opacity(0.18)))
        .sheet(isPresented: $showMemory) { MemorySheet(s: s) }
    }

    var transitioning: Bool {
        model.jobs(of: s.name).contains { model.isTransitionJob($0.key) }
    }

    var header: some View {
        HStack(spacing: 10) {
            Circle().fill(busy != nil ? Color.orange : (s.running ? .green : .gray)).frame(width: 10, height: 10)
            Text(s.name).font(.title3.bold())
            // While a start/stop job runs the busy label on the right says what happens; the old status would contradict it.
            if busy == nil { Text(LocalizedStringKey(s.status)).font(.callout).foregroundStyle(.secondary) }
            Spacer()
            if let b = busy {
                ProgressView().controlSize(.small)
                Text(b).font(.caption).foregroundStyle(.secondary).lineLimit(1)
            } else {
                actions
            }
        }
    }

    var meta: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 14) {
                Text(s.vm).font(.caption.monospaced())
                Label("\(s.cpus) CPU", systemImage: "cpu")
                HStack(spacing: 4) {
                    Label(formatBytes(s.memory) + " RAM", systemImage: "memorychip")
                    Button { showMemory = true } label: { Image(systemName: "pencil") }
                        .buttonStyle(.borderless).disabled(anyJob)
                        .help(L("Change memory …")).accessibilityLabel(L("Change memory …"))
                }
                diskLabel
                Text(L("Template r%lld", s.templateVersion))
            }
            if s.activeGrants > 0 || s.pendingRequests > 0 {
                HStack(spacing: 14) {
                    if s.activeGrants > 0 { Label(L("%lld SSH grant(s)", s.activeGrants), systemImage: "key.fill").foregroundStyle(.orange) }
                    if s.pendingRequests > 0 { Label(L("%lld open", s.pendingRequests), systemImage: "bell.fill").foregroundStyle(.red) }
                }
            }
            if s.running, s.hasGithubToken {
                HStack(spacing: 8) {
                    Label("This sandbox still holds a personal GitHub token in its VM.", systemImage: "key.horizontal.fill").foregroundStyle(.orange)
                    Button("Switch to GitHub App") { Task { do { try await model.api.post("/v1/github/legacy/remove", NameBody(name: s.name)); await model.refresh() } catch { model.setBanner(error.localizedDescription) } } }
                        .controlSize(.small)
                        .help(L("Removes the token from the VM and from this Mac. Git then works through grants of your GitHub App (Settings → GitHub)."))
                }
            }
            if s.running, s.skillsMount == false {
                Label("Shared skills are not mounted in this VM yet. Stop and start the VM once; the mount is added automatically.", systemImage: "exclamationmark.triangle.fill")
                    .font(.caption).foregroundStyle(.orange)
                    .fixedSize(horizontal: false, vertical: true)
                    .help(L("Shared skills are not mounted in this VM yet. Stop and start the VM once; the mount is added automatically."))
            }
        }.font(.caption).foregroundStyle(.secondary)
    }

    var servicesSection: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(alignment: .top, spacing: 10) {
                ClaudeServiceCard(s: s)
                OpenCodeServiceCard(s: s)
            }.fixedSize(horizontal: false, vertical: true)
            BrowserServiceCard(s: s).fixedSize(horizontal: false, vertical: true)
            FoldersCard(s: s)
        }
    }

    @ViewBuilder var diskLabel: some View {
        let host = formatBytes(s.hostDiskUsed)
        Label(L("Disk %@", host), systemImage: "internaldrive")
            .help(L("On the Mac the VM disk uses %@ (sparse, at most %@). Inside the VM %@ are used.", host, formatBytes(s.disk), formatBytes(s.guestDiskUsed)))
    }

    @ViewBuilder var actions: some View {
        if s.running {
            Button("Stop") { Task { report(await model.runJob(AppModel.jobKey("stop", s.name), L("Stopping …"), "/v1/sandboxes/stop", NameBody(name: s.name))) } }.disabled(anyJob)
            Menu {
                Button(L("Shell in the VM (%@)", Terminal.appName)) { report(Terminal.shell(vm: s.vm)) }
                Button("Copy SSH command") {
                    if let c = Terminal.sshCommand(vm: s.vm) { NSPasteboard.general.clearContents(); NSPasteboard.general.setString(c, forType: .string) }
                }
            } label: { Label("Shell / SSH", systemImage: "terminal") }
        } else {
            Button("Start") { Task { report(await model.runJob(AppModel.jobKey("start", s.name), L("Starting …"), "/v1/sandboxes/start", NameBody(name: s.name))) } }
        }
        Menu {
            Button("Open “in” folder (approved files) in Finder") { openShared("in") }
            Button("Open “out” folder (files from the assistant) in Finder") { openShared("out") }
        } label: { Label("Files", systemImage: "folder") }
            .help(L("The two folders shared with this sandbox: in (read-only for the VM, files you approved) and out (the assistant can write here)."))
        Button(role: .destructive, action: delete) { Image(systemName: "trash") }.disabled(anyJob)
    }

    /// Opens ~/.bergfried/sandboxes/<name>/shared/<in|out> in Finder.
    func openShared(_ which: String) {
        let home = ProcessInfo.processInfo.environment["BERGFRIED_HOME"] ?? NSHomeDirectory() + "/.bergfried"
        let url = URL(fileURLWithPath: home + "/sandboxes/" + s.name + "/shared/" + which, isDirectory: true)
        guard FileManager.default.fileExists(atPath: url.path) else { model.setBanner(L("The folder %@ does not exist yet.", url.path)); return }
        NSWorkspace.shared.open(url)
    }

    func report(_ e: String?) { if let e { model.setBanner(e) } }
}

/// Changes the memory of a sandbox VM. A running VM has to restart for it, which the sheet says before the user confirms.
struct MemorySheet: View {
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) var dismiss
    let s: SandboxInfo
    @Local private var gib = 0

    static let gibBytes: Int64 = 1 << 30
    var current: Int { Int((Double(s.memory) / Double(Self.gibBytes)).rounded()) }
    /// 2 GiB stay free for macOS (the daemon enforces the same limit).
    var maximum: Int { max(2, Int(Int64(ProcessInfo.processInfo.physicalMemory) / Self.gibBytes) - 2) }
    var choices: [Int] {
        Array(Set([2, 4, 6, 8, 10, 12, 16, 20, 24, 32, 48, 64, 96, 128].filter { $0 <= maximum } + [current])).sorted()
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text(L("Memory of “%@”", s.name)).font(.title3.bold())
            Picker("Memory (RAM)", selection: $gib) {
                ForEach(choices, id: \.self) { Text(verbatim: "\($0) GiB").tag($0) }
            }
            Text(L("This Mac has %lld GiB. All running VMs share it with macOS.", Int(Int64(ProcessInfo.processInfo.physicalMemory) / Self.gibBytes)))
                .font(.caption).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            if s.running {
                Label("The VM will be restarted. Everything running in it is stopped: Claude sessions in the middle of a task, commands, servers and containers. Save your work first. Claude entries that were on and the OpenCode service are started again.", systemImage: "exclamationmark.triangle.fill")
                    .font(.callout).foregroundStyle(.orange).fixedSize(horizontal: false, vertical: true)
            } else {
                Text("The VM is stopped. The new value applies at the next start.")
                    .font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            }
            HStack {
                Spacer()
                Button("Cancel", role: .cancel) { dismiss() }.keyboardShortcut(.cancelAction)
                Button(s.running ? L("Restart VM and apply") : L("Apply")) { apply() }
                    .buttonStyle(.borderedProminent)
                    .disabled(gib == current || gib == 0 || !model.jobs(of: s.name).isEmpty)
            }
        }
        .padding(20).frame(width: 440)
        .onAppear { gib = current }
    }

    func apply() {
        let name = s.name, value = gib
        dismiss()
        Task {
            if let e = await model.runJob(AppModel.jobKey("memory", name), L("Changing memory …"), "/v1/sandboxes/memory", MemoryBody(name: name, memory_gib: value)) { model.setBanner(e) }
        }
    }
}

struct RuntimeIcon: View {
    let letter: String
    let tint: Color
    var body: some View {
        ZStack {
            RoundedRectangle(cornerRadius: 8).fill(tint.opacity(0.12)).frame(width: 34, height: 34)
            Text(letter).font(.headline).foregroundStyle(tint)
        }
    }
}

struct ClaudeServiceCard: View {
    @EnvironmentObject var model: AppModel
    let s: SandboxInfo
    @Local private var showStart = false

    var canSignIn: Bool { model.isReady(s) && s.claudeInstalled == true && s.claudeLoggedIn == false }
    var canStart: Bool { model.isReady(s) && s.claudeInstalled == true && s.claudeLoggedIn == true }
    var runningCount: Int { s.claudeSessions.filter { $0.running == true }.count }
    var restartReasons: [String] { Array(Set(s.claudeSessions.filter { $0.running == true }.flatMap { $0.restartReasons ?? [] })).sorted() }
    var busy: String? { model.jobs(of: s.name).first(where: { $0.key.hasPrefix("claude-start|") })?.label }

    var status: (String, Color) {
        if !s.running { return (L("not checked – start the sandbox"), .secondary) }
        if !model.isReady(s) { return (L("Sandbox is starting …"), .secondary) }
        switch s.claudeInstalled {
        case .some(false): return (L("not installed"), .secondary)
        case .some(true):
            switch s.claudeLoggedIn {
            case .some(true): return (L("installed · signed in"), .green)
            case .some(false): return (L("installed · not signed in"), .orange)
            default: return (L("installed"), .secondary)
            }
        default: return (L("checking …"), .secondary)
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .top, spacing: 10) {
                RuntimeIcon(letter: "C", tint: .purple)
                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text("Claude Code").font(.callout.weight(.semibold)).lineLimit(1).fixedSize()
                            .help(L("One Claude per folder, started in the folder list below – no git worktree, no new branch. Remote Control is available for every running Claude."))
                        if !restartReasons.isEmpty { RestartNeededLabel(help: L("Restart needed") + " – " + restartHelp(tool: "Claude", reasons: restartReasons, footer: L("Use “Restart Claude” in the folder's menu; the conversation continues."))) }
                    }
                    if model.isReady(s) {
                        HStack(spacing: 5) {
                            Circle().fill(runningCount > 0 ? .green : Color.secondary).frame(width: 6, height: 6)
                            Text(runningCount > 0 ? L("running in %lld folder(s)", runningCount) : L("not running"))
                                .font(.caption2).foregroundStyle(runningCount > 0 ? .green : .secondary).lineLimit(1)
                        }
                    }
                    Text(status.0).font(.caption).foregroundStyle(status.1).lineLimit(2)
                }
                Spacer(minLength: 0)
            }
            if canSignIn {
                HStack { Spacer(); Button("Sign in") { model.setBanner(Terminal.login(vm: s.vm, runtime: "claude")) }.controlSize(.small) }
            }
            if canStart {
                HStack(spacing: 8) {
                    Spacer()
                    if let b = busy {
                        ProgressView().controlSize(.small)
                        Text(b).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                    } else {
                        Button(L("Start Claude …")) { showStart = true }.controlSize(.small)
                            .buttonStyle(.borderedProminent)
                    }
                }
            }
        }
        .padding(10)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .background(Color.secondary.opacity(0.05), in: RoundedRectangle(cornerRadius: 9))
        .overlay(RoundedRectangle(cornerRadius: 9).stroke(Color.secondary.opacity(0.14)))
        .sheet(isPresented: $showStart) { StartClaudeSheet(sandbox: s) }
    }
}
struct OpenCodeServiceCard: View {
    @EnvironmentObject var model: AppModel
    let s: SandboxInfo
    @Local private var pairLink: String? = nil
    @Local private var pairing = false
    @Local private var showPairSheet = false
    @Local private var pairError: String? = nil

    var serviceRunning: Bool { s.opencodeRunning == true }
    var canSignIn: Bool { model.isReady(s) && s.opencodeInstalled == true && s.opencodeLoggedIn == false }
    var busy: String? { model.jobs(of: s.name).first(where: { $0.key.hasPrefix("opencode-") })?.label }

    var status: (String, Color) {
        if !s.running { return (L("not checked – start the sandbox"), .secondary) }
        if !model.isReady(s) { return (L("Sandbox is starting …"), .secondary) }
        switch s.opencodeInstalled {
        case .some(false): return (L("not installed – Start service installs it"), .secondary)
        case .some(true):
            switch s.opencodeLoggedIn {
            case .some(true): return (L("installed · signed in"), .green)
            case .some(false): return (L("installed · not signed in"), .orange)
            default: return (L("installed"), .secondary)
            }
        default: return (L("checking …"), .secondary)
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .top, spacing: 10) {
                RuntimeIcon(letter: "O", tint: .blue)
                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text("OpenCode").font(.callout.weight(.semibold)).lineLimit(1).fixedSize()
                            .help(L("One service for the whole sandbox. Opens the folders as projects in the desktop app."))
                        if serviceRunning, let r = s.opencodeRestartReasons, !r.isEmpty { RestartNeededLabel(help: L("Restart needed") + " – " + restartHelp(tool: "OpenCode", reasons: r, footer: L("Use “Restart service” in the menu."))) }
                    }
                    if model.isReady(s) {
                        HStack(spacing: 5) {
                            Circle().fill(serviceRunning ? .green : Color.secondary).frame(width: 6, height: 6)
                            Text(serviceRunning ? L("service running") : L("service stopped"))
                                .font(.caption2).foregroundStyle(serviceRunning ? .green : .secondary).lineLimit(1)
                        }
                    }
                    Text(status.0).font(.caption).foregroundStyle(status.1).lineLimit(2)
                }
                Spacer(minLength: 0)
            }
            if canSignIn {
                HStack { Spacer(); Button("Sign in") { model.setBanner(Terminal.login(vm: s.vm, runtime: "opencode")) }.controlSize(.small) }
            }
            if model.isReady(s) {
                HStack(spacing: 8) {
                    Spacer()
                    if let b = busy {
                        ProgressView().controlSize(.small)
                        Text(b).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                    } else if serviceRunning {
                        if pairing {
                            ProgressView().controlSize(.small).help(L("Preparing the connection …"))
                        } else {
                            Button(L("Connect desktop")) { pair() }.controlSize(.small)
                        }
                        Menu {
                            Button(L("Stop service")) { model.setBanner(nil); Task { if let e = await model.runJob(AppModel.jobKey("opencode-stop", s.name), L("Stopping the OpenCode service …"), "/v1/opencode/stop", NameBody(name: s.name)) { model.setBanner(e) } } }
                            Button(L("Restart service")) {
                                Task { if let e = await model.runJob(AppModel.jobKey("opencode-restart", s.name), L("Restarting the OpenCode service …"), "/v1/opencode/start", NameBody(name: s.name)) { model.setBanner(e) } }
                            }
                        } label: { Image(systemName: "ellipsis.circle") }
                        .menuStyle(.borderlessButton).fixedSize()
                    } else {
                        Button("Start service") { Task { if let e = await model.runJob(AppModel.jobKey("opencode-start", s.name), L("Starting the OpenCode service …"), "/v1/opencode/start", NameBody(name: s.name)) { model.setBanner(e) } } }.controlSize(.small).buttonStyle(.borderedProminent)
                    }
                }
            }
        }
        .padding(10)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .background(Color.secondary.opacity(0.05), in: RoundedRectangle(cornerRadius: 9))
        .overlay(RoundedRectangle(cornerRadius: 9).stroke(Color.secondary.opacity(0.14)))
        .sheet(isPresented: $showPairSheet) {
            PairSheet(link: pairLink, pairing: pairing, error: pairError, retry: { pair() })
        }
    }

    func pair() {
        pairLink = nil
        pairError = nil
        pairing = true
        showPairSheet = true
        Task {
            do {
                let r = try await model.api.send("POST", "/v1/sandboxes/pair", NameBody(name: s.name), as: PairLink.self)
                pairLink = r.url
            } catch { pairError = error.localizedDescription }
            pairing = false
        }
    }
}

struct PairSheet: View {
    let link: String?
    let pairing: Bool
    let error: String?
    let retry: () -> Void
    @Environment(\.dismiss) var dismiss

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("Connect the OpenCode desktop app").font(.title3.bold())
            if pairing {
                HStack(spacing: 10) {
                    ProgressView().controlSize(.small)
                    Text(L("Preparing the connection …")).font(.callout)
                }
                Text("The OpenCode service is restarted on this sandbox's own port and a one-time link is created. This can take a few seconds; sessions in the desktop app continue.")
                    .font(.caption).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                HStack {
                    Spacer()
                    Button("Cancel") { dismiss() }.keyboardShortcut(.cancelAction)
                }
            } else if let error {
                Label(error, systemImage: "exclamationmark.triangle.fill")
                    .foregroundStyle(.red).font(.callout)
                    .fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
                HStack {
                    Button("Try again", action: retry).buttonStyle(.borderedProminent)
                    Spacer()
                    Button("Close") { dismiss() }.keyboardShortcut(.cancelAction)
                }
            } else if let link {
                Text("1. Copy the one-time link below (valid for 5 minutes).\n2. In the desktop app choose \"Add server\" and paste the link.\n3. Open the sandbox's folders as projects; Claude is not required.")
                    .font(.callout).fixedSize(horizontal: false, vertical: true)
                Text(link)
                    .font(.caption.monospaced())
                    .textSelection(.enabled)
                    .lineLimit(4)
                    .padding(8).frame(maxWidth: .infinity, alignment: .leading)
                    .background(Color.secondary.opacity(0.1), in: RoundedRectangle(cornerRadius: 6))
                if let port = URL(string: link)?.port {
                    Text(L("Port %lld – this link belongs to this sandbox. A link on port 49374 is not from Bergfried; click Connect again.", port))
                        .font(.caption).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                }
                Text("Use the link immediately and only once. If you want the desktop app, do not open it in the browser first.")
                    .font(.caption).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                Text("The link only works on this Mac and cannot be used from the internet or your local network. If it expired, close this window and connect again.")
                    .font(.caption).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                HStack {
                    Button("Copy link") {
                        NSPasteboard.general.clearContents()
                        NSPasteboard.general.setString(link, forType: .string)
                    }
                    Button("Open in browser") {
                        if let u = URL(string: link) { NSWorkspace.shared.open(u) }
                    }
                    Spacer()
                    Button("Done") { dismiss() }.keyboardShortcut(.defaultAction)
                }
            } else {
                Text("No link received. Please try again.")
                    .font(.callout).foregroundStyle(.secondary)
                HStack {
                    Button("Try again", action: retry).buttonStyle(.borderedProminent)
                    Spacer()
                    Button("Close") { dismiss() }.keyboardShortcut(.cancelAction)
                }
            }
        }.padding(20).frame(width: 560)
    }
}

struct StartClaudeSheet: View {
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) var dismiss
    let sandbox: SandboxInfo
    @Local private var folders: [FolderEntry] = []
    @Local private var selected: String?
    @Local private var custom = ""
    @Local private var loading = true
    @Local private var loadError: String?
    @Local private var showBrowser = false

    var chosen: String {
        let c = custom.trimmingCharacters(in: .whitespaces)
        return c.isEmpty ? (selected ?? "") : c
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text(L("Start Claude")).font(.title3.bold())
            Text(L("Sandbox %@", sandbox.name)).font(.callout).foregroundStyle(.secondary)
            VStack(alignment: .leading, spacing: 4) {
                Text(L("Choose folder")).font(.callout.bold())
                Text(L("Claude works directly in this folder – no git worktree, no new branch."))
                    .font(.caption).foregroundStyle(.secondary)
            }
            if loading {
                HStack(spacing: 8) { ProgressView().controlSize(.small); Text(L("Loading folders …")).font(.caption).foregroundStyle(.secondary) }
            } else if folders.isEmpty {
                Text(L("No folders under ~/work found. Enter a path below."))
                    .font(.caption).foregroundStyle(.secondary)
            } else {
                ScrollView {
                    VStack(spacing: 6) {
                        ForEach(folders, id: \.folder) { f in
                            Button {
                                selected = f.folder; custom = ""
                            } label: {
                                HStack(spacing: 10) {
                                    Image(systemName: selected == f.folder ? "largecircle.fill.circle" : "circle")
                                        .foregroundStyle(selected == f.folder ? Color.accentColor : Color.secondary)
                                    VStack(alignment: .leading, spacing: 1) {
                                        Text(f.label.isEmpty ? f.folder : f.label).font(.callout.weight(.semibold))
                                        Text("~/"+f.folder).font(.caption.monospaced()).foregroundStyle(.secondary)
                                    }
                                    Spacer()
                                }
                                .contentShape(Rectangle())
                                .padding(8)
                                .background(selected == f.folder ? Color.accentColor.opacity(0.10) : Color.secondary.opacity(0.04), in: RoundedRectangle(cornerRadius: 7))
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }.frame(maxHeight: 190)
            }
            VStack(alignment: .leading, spacing: 4) {
                Text(L("Other folder")).font(.caption.bold()).foregroundStyle(.secondary)
                HStack(spacing: 8) {
                    TextField("~/work/…", text: $custom).textFieldStyle(.roundedBorder)
                    Button(L("Browse …")) { showBrowser = true }.controlSize(.regular)
                }
                Text(L("Opens the folder browser; you can also create a folder there."))
                    .font(.caption2).foregroundStyle(.secondary)
            }
            Text(L("Claude continues the last session in this folder if there is one. The folder remains when the entry is removed."))
                .font(.caption2).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            if let loadError { Text(loadError).foregroundStyle(.red).font(.caption).textSelection(.enabled) }
            HStack {
                Spacer()
                Button(L("Cancel")) { dismiss() }.keyboardShortcut(.cancelAction)
                Button(L("Start Claude")) {
                    let folder = chosen, name = sandbox.name
                    dismiss()
                    Task { if let e = await model.runJob(AppModel.jobKey("claude-start", name, AppModel.folderItem(folder)), L("Starting Claude …"), "/v1/claude/start", ClaudeBody(sandbox: name, folder: folder)) { model.setBanner(e) } }
                }.disabled(chosen.isEmpty).keyboardShortcut(.defaultAction)
            }
        }
        .padding(20).frame(width: 560)
        .sheet(isPresented: $showBrowser) {
            FolderBrowserSheet(sandbox: sandbox, startPath: custom.isEmpty ? "work" : custom) { folder in
                custom = folder
                selected = nil
            }
        }
        .task {
            do {
                let r: FolderBrowseResponse = try await model.api.get("/v1/claude/browse?sandbox=\(sandbox.name)&path=work")
                folders = r.folders
                selected = r.folders.first?.folder
            } catch { loadError = error.localizedDescription }
            loading = false
        }
    }
}

struct FolderBrowserSheet: View {
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) var dismiss
    let sandbox: SandboxInfo
    let startPath: String
    let onChoose: (String) -> Void

    @Local private var path = "work"
    @Local private var parent = ""
    @Local private var folders: [FolderEntry] = []
    @Local private var loading = true
    @Local private var loadError: String?
    @Local private var showHidden = false
    @Local private var creating = false
    @Local private var newName = ""
    @Local private var createError: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text(L("Choose folder")).font(.title3.bold())
            Text(L("Sandbox %@", sandbox.name)).font(.callout).foregroundStyle(.secondary)

            HStack(spacing: 6) {
                breadcrumb
                Spacer()
                if path != "work" {
                    Button(L("Back")) { load(parent) }.controlSize(.small)
                }
            }

            if loading {
                HStack(spacing: 8) { ProgressView().controlSize(.small); Text(L("Loading folders …")).font(.caption).foregroundStyle(.secondary) }
            } else if folders.isEmpty {
                Text(L("No subfolders here.")).font(.caption).foregroundStyle(.secondary)
            } else {
                ScrollView {
                    VStack(spacing: 6) {
                        ForEach(folders, id: \.folder) { f in
                            Button { load(f.folder) } label: {
                                HStack(spacing: 10) {
                                    Image(systemName: "folder").foregroundStyle(.secondary)
                                    VStack(alignment: .leading, spacing: 1) {
                                        Text(f.label).font(.callout.weight(.semibold))
                                        Text("~/"+f.folder).font(.caption.monospaced()).foregroundStyle(.secondary)
                                    }
                                    Spacer()
                                    Image(systemName: "chevron.right").font(.caption).foregroundStyle(.tertiary)
                                }
                                .contentShape(Rectangle())
                                .padding(8)
                                .background(Color.secondary.opacity(0.04), in: RoundedRectangle(cornerRadius: 7))
                            }.buttonStyle(.plain)
                        }
                    }
                }.frame(maxHeight: 220)
            }

            Toggle(L("Show hidden folders"), isOn: $showHidden)
                .onChange(of: showHidden) { _, _ in load(path) }

            if creating {
                HStack(spacing: 8) {
                    TextField(L("Folder name"), text: $newName).textFieldStyle(.roundedBorder)
                    Button(L("Create")) { createFolder() }.disabled(newName.trimmingCharacters(in: .whitespaces).isEmpty)
                    Button(L("Cancel")) { creating = false; createError = nil }.controlSize(.small)
                }
                if let createError { Text(createError).foregroundStyle(.red).font(.caption) }
            } else {
                Button { creating = true; createError = nil } label: { Label(L("New folder"), systemImage: "folder.badge.plus") }
                    .controlSize(.small)
            }

            if let loadError { Text(loadError).foregroundStyle(.red).font(.caption).textSelection(.enabled) }
            Text(L("Only folders under ~/work are shown. Files are hidden."))
                .font(.caption2).foregroundStyle(.secondary)

            HStack {
                Spacer()
                Button(L("Cancel")) { dismiss() }.keyboardShortcut(.cancelAction)
                Button(L("Choose this folder")) {
                    onChoose(path)
                    dismiss()
                }.buttonStyle(.borderedProminent).disabled(path == "work")
            }
        }
        .padding(20).frame(width: 600)
        .task { load(startPath) }
    }

    var breadcrumb: some View {
        let parts = path.split(separator: "/").map(String.init)
        return HStack(spacing: 4) {
            ForEach(Array(parts.enumerated()), id: \.offset) { i, part in
                if i > 0 { Text("›").foregroundStyle(.tertiary) }
                Button("~/" + parts.prefix(i + 1).joined(separator: "/")) {
                    load(parts.prefix(i + 1).joined(separator: "/"))
                }.buttonStyle(.plain).font(.caption)
            }
        }
    }

    func load(_ newPath: String) {
        path = newPath
        loading = true
        loadError = nil
        Task {
            do {
                let hidden = showHidden ? "1" : "0"
                let r: FolderBrowseResponse = try await model.api.get("/v1/claude/browse?sandbox=\(sandbox.name)&path=\(newPath)&hidden=\(hidden)")
                path = r.path
                parent = r.parent
                folders = r.folders
            } catch { loadError = error.localizedDescription }
            loading = false
        }
    }

    func createFolder() {
        let name = newName.trimmingCharacters(in: .whitespaces)
        Task {
            do {
                let r: NewFolderResult = try await model.api.send("POST", "/v1/claude/mkdir", NewFolderBody(sandbox: sandbox.name, parent: path, name: name), as: NewFolderResult.self)
                newName = ""; creating = false; createError = nil
                load(r.path)
            } catch { createError = error.localizedDescription }
        }
    }
}

struct CreateSandboxSheet: View {
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) var dismiss
    @Local private var name = ""
    @Local private var source = 0            // 0 empty, 1 git repo, 2 folder
    @Local private var repo = ""
    @Local private var token = ""
    @Local private var link = ""
    @Local private var hint = ""
    @Local private var folder = ""
    @Local private var preview: ImportPreview?
    @Local private var previewError: String?
    var valid: Bool { name.range(of: #"^[a-z][a-z0-9-]{0,23}$"#, options: .regularExpression) != nil && name != "base" && !name.hasPrefix("base-") }
    var sourceOK: Bool {
        switch source {
        case 1: return !repo.trimmingCharacters(in: .whitespaces).isEmpty && !token.trimmingCharacters(in: .whitespaces).isEmpty
        case 2: return preview != nil && previewError == nil
        default: return true
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("New sandbox").font(.title3.bold())
            VStack(alignment: .leading, spacing: 4) {
                Text("Name").font(.callout.bold())
                TextField("e.g. shop", text: $name).textFieldStyle(.roundedBorder)
                Text("a–z, 0–9 and -, at most 24 characters").font(.caption).foregroundStyle(.secondary)
            }
            Text("With a Git repo or a folder as code source the sandbox starts with the folder \"main\"; an empty sandbox has no folders yet (create one on the Folders card). Claude is not started automatically; OpenCode runs as a service for the whole sandbox.")
                .font(.caption).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            VStack(alignment: .leading, spacing: 6) {
                Text("Code source").font(.callout.bold())
                Picker("Code source", selection: $source) {
                    Text("Empty").tag(0)
                    Text("Git repo").tag(1)
                    Text("Folder").tag(2)
                }.pickerStyle(.segmented).labelsHidden()
            }
            if source == 1 {
                GroupBox {
                    VStack(alignment: .leading, spacing: 10) {
                        TextField("https://github.com/owner/repo", text: $repo).textFieldStyle(.roundedBorder)
                        Divider()
                        GitHubTokenSteps(link: link, hint: hint, token: $token)
                    }.frame(maxWidth: .infinity, alignment: .leading).padding(4)
                }
            }
            if source == 2 {
                GroupBox {
                    VStack(alignment: .leading, spacing: 8) {
                        HStack {
                            Text(folder.isEmpty ? L("No folder chosen") : folder).lineLimit(1).truncationMode(.middle).foregroundStyle(folder.isEmpty ? .secondary : .primary)
                            Spacer()
                            Button("Choose folder …") { chooseFolder() }
                        }
                        if let p = preview { Label(L("%lld files, %@ will be copied", p.files, formatBytes(p.bytes)), systemImage: "doc.on.doc").font(.callout) }
                        if let e = previewError { Label(e, systemImage: "xmark.octagon.fill").foregroundStyle(.red).font(.callout).fixedSize(horizontal: false, vertical: true) }
                        LT("The folder is **copied**, not mounted: the VM never sees your home. Not copied: blocklist entries, .env files, keys, symlinks, node_modules and caches. Credentials in .git/config are removed. For git the assistant will need a GitHub token later (it asks for it).")
                            .font(.caption).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                    }.frame(maxWidth: .infinity, alignment: .leading).padding(4)
                }
            }
            Text("The VM disk is at ~/.lima/bergfried-<name> (code in the VM at ~/work/main), the exchange folders at ~/.bergfried/sandboxes/<name>/shared/{in,out}.")
                .font(.caption).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            HStack {
                Spacer()
                Button("Cancel") { dismiss() }.keyboardShortcut(.cancelAction)
                Button("Create") {
                    let n = name, r = source == 1 ? repo : "", f = source == 2 ? folder : ""
                    dismiss()
                    Task { if let e = await model.runJob(AppModel.jobKey("create", n), L("%@ is being created …", n), "/v1/sandboxes/create", NameBody(name: n, repo: r, importPath: f, githubToken: source == 1 ? token : "")) { model.setBanner(e) } }
                }.disabled(!valid || !sourceOK).keyboardShortcut(.defaultAction)
            }
        }.padding(20).frame(width: 560).fixedSize(horizontal: false, vertical: true)
        .task(id: name) {
            // Pre-fill the link with the sandbox name (the token is then named bergfried-<name>)
            let q = valid ? name : "new"
            if let l: GitHubLink = try? await model.api.get("/v1/github/link?sandbox=\(q)") { link = l.url; hint = l.hint }
        }
    }

    func chooseFolder() {
        let p = NSOpenPanel()
        p.canChooseDirectories = true; p.canChooseFiles = false; p.allowsMultipleSelection = false
        p.directoryURL = URL(fileURLWithPath: NSHomeDirectory())
        p.prompt = L("Choose")
        p.message = L("Folder in your home directory that should be copied into the VM")
        guard p.runModal() == .OK, let url = p.url else { return }
        folder = url.path; preview = nil; previewError = nil
        Task {
            do { preview = try await model.api.send("POST", "/v1/import/preview", PathBody(path: url.path), as: ImportPreview.self) }
            catch { previewError = error.localizedDescription }
        }
    }
}

/// Tooltip of the "Restart needed" label: why a running assistant should be restarted and how.
func restartHelp(tool: String, reasons: [String], footer: String) -> String {
    var lines: [String] = []
    if reasons.contains("unknown") { lines.append(L("%@ was started before Bergfried tracked which instructions and tools it uses. Stop and start it again to be sure the current ones apply.", tool)) }
    if reasons.contains("guidance") { lines.append(L("The instructions for the assistant (bergfried.md) have changed.")) }
    if reasons.contains("mcp") { lines.append(L("The Bergfried tool for the assistant (bergfried-mcp) was updated.")) }
    lines.append(footer)
    return lines.joined(separator: "\n")
}

struct RestartNeededLabel: View {
    let help: String
    /// Icon only where horizontal space is tight, for example in folder rows.
    var compact = false
    @Local private var open = false
    var body: some View {
        // Hovering shows the reason at once as a popover (the system tooltip has a long delay); a click pins it.
        Button { open.toggle() } label: {
            if compact {
                Image(systemName: "arrow.clockwise.circle.fill")
            } else {
                Label("Restart needed", systemImage: "arrow.clockwise.circle.fill").lineLimit(1)
            }
        }
        .buttonStyle(.plain)
        .font(.caption).foregroundStyle(.orange).fixedSize()
        .onHover { inside in
            if inside { open = true } else { open = false }
        }
        .popover(isPresented: $open, arrowEdge: .bottom) {
            Text(help).font(.callout).fixedSize(horizontal: false, vertical: true).frame(width: 300, alignment: .leading).padding(12)
        }
    }
}
