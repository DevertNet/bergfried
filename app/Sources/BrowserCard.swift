import SwiftUI
import AppKit

/// The visible browser of a sandbox (Chromium on a virtual display, shown through noVNC). The assistant drives it with Playwright MCP;
/// "Show browser" opens it in the Mac's default browser so the user can watch and log in.
struct BrowserServiceCard: View {
    @EnvironmentObject var model: AppModel
    let s: SandboxInfo
    @Local private var confirmReset = false

    var enabled: Bool { s.browserEnabled == true }
    var busy: String? { model.jobs(of: s.name).first(where: { $0.key.hasPrefix("browser-") })?.label }

    func run(_ kind: String, _ label: String, _ path: String) {
        model.setBanner(nil)
        Task { if let e = await model.runJob(AppModel.jobKey(kind, s.name), label, path, NameBody(name: s.name)) { model.setBanner(e) } }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .top, spacing: 10) {
                RuntimeIcon(letter: "B", tint: .teal)
                VStack(alignment: .leading, spacing: 3) {
                    Text("Browser").font(.callout.weight(.semibold)).lineLimit(1).fixedSize()
                        .help(L("A visible Chromium in the sandbox. The assistant operates it; you can watch and sign in. Logins stay in the sandbox and are available to the assistant."))
                    HStack(spacing: 5) {
                        Circle().fill(enabled ? .green : Color.secondary).frame(width: 6, height: 6)
                        Text(enabled ? L("browser on") : L("browser off"))
                            .font(.caption2).foregroundStyle(enabled ? .green : .secondary).lineLimit(1)
                    }
                    Text(enabled ? L("The assistant can use it; logins stay available to it.") : L("First start installs a few packages."))
                        .font(.caption).foregroundStyle(.secondary).lineLimit(2)
                }
                Spacer(minLength: 0)
            }
            if model.isReady(s) {
                HStack(spacing: 8) {
                    Spacer()
                    if let b = busy {
                        ProgressView().controlSize(.small)
                        Text(b).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                    } else if enabled {
                        Button(L("Show browser")) {
                            if let u = s.browserUrl, let url = URL(string: u) { NSWorkspace.shared.open(url) }
                        }.controlSize(.small)
                        Menu {
                            Button(L("Stop browser")) { run("browser-stop", L("Stopping the browser …"), "/v1/browser/stop") }
                            Button(L("Restart browser")) { run("browser-restart", L("Restarting the browser …"), "/v1/browser/start") }
                            Divider()
                            Button(L("Delete logins …")) { confirmReset = true }
                        } label: { Image(systemName: "ellipsis.circle") }
                        .menuStyle(.borderlessButton).fixedSize()
                    } else {
                        Button(L("Start browser")) { run("browser-start", L("Starting the browser …"), "/v1/browser/start") }
                            .controlSize(.small).buttonStyle(.borderedProminent)
                    }
                }
            }
        }
        .padding(10)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .background(Color.secondary.opacity(0.05), in: RoundedRectangle(cornerRadius: 9))
        .overlay(RoundedRectangle(cornerRadius: 9).stroke(Color.secondary.opacity(0.14)))
        .confirmationDialog(L("Delete the browser's logins?"), isPresented: $confirmReset) {
            Button(L("Delete logins and stop browser"), role: .destructive) { run("browser-reset", L("Deleting the browser profile …"), "/v1/browser/reset") }
        } message: {
            Text("Cookies and logins in the sandbox's browser are deleted and the browser is stopped.")
        }
    }
}
