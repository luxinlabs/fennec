import SwiftUI

enum WorkspaceRoute: Hashable {
    case thread(String, Int)
    case settings(String)
    case workers(String)
    case wakeups(String)
    case usages
    case chat(String)
    /// The blank page of a new request for an agent (FEN-110).
    case newRequest(String, AgentKind)
    case account
    case agents
}

/// Destinations of the home screen's navigation stack.
struct WorkspaceDestinations: ViewModifier {
    @Binding var path: [WorkspaceRoute]
    func body(content: Content) -> some View {
        content.navigationDestination(for: WorkspaceRoute.self) { route in
            switch route {
            case let .thread(workspace, number): RequestThreadView(workspaceID: workspace, number: number, path: $path)
            case .settings(let workspace): WorkspaceSettingsView(workspaceID: workspace, path: $path)
            case .workers(let workspace): WorkspaceWorkersView(workspaceID: workspace)
            case .wakeups(let workspace): WakeupsView(workspaceID: workspace, openThread: { path.append(.thread(workspace, $0)) })
            case .usages: UsagesView()
            case .chat(let id): ChatView(sessionID: id)
            case let .newRequest(workspace, agent): NewRequestView(workspaceID: workspace, agent: agent, path: $path)
            case .account: AccountView(openAgents: { path.append(.agents) })
            case .agents: AgentsView()
            }
        }
    }
}

/// 18 Home: the cloud computer's live sessions, or (homeMode "tasks") a
/// workspace's Activities.
struct WorkspacesView: View {
    @Environment(AppModel.self) private var app
    @State private var creditUsage = AccountUsage()
    @Environment(WorkspaceStore.self) private var workspaceStore
    @Environment(SessionStore.self) private var store
    @Environment(RuntaAuth.self) private var auth
    @State private var path: [WorkspaceRoute] = []
    @State private var searching = false
    /// The agent home's + started a request with before FEN-285, one for
    /// every workspace. Now only the fallback for a workspace with no pick of its own.
    @AppStorage("newRequestAgent") private var newRequestAgent = ""
    /// FEN-285: the agent picked for each workspace, as JSON `{workspace id: agent}`.
    /// Picking one in a workspace leaves the other workspaces' picks alone.
    @AppStorage("newRequestAgentByWorkspace") private var newRequestAgentByWorkspace = ""
    @State private var creatingWorkspace = false
    /// What home shows: "sessions" (every live session, the default, with a
    /// plain title) or "tasks" (the selected workspace's requests, with the
    /// workspace menu). Only a launch argument picks tasks: UI tests pass
    /// -homeMode tasks.
    @AppStorage("homeMode") private var homeMode = "sessions"
    private var showingSessions: Bool { homeMode != "tasks" }
    @State private var refreshTick = 0
    /// FEN-764: the board has been unreachable for `LoadFailure.after`.
    @State private var unavailableLong = false
    @Environment(\.scenePhase) private var scenePhase

    #if DEBUG || PERF_BENCHMARK
    private var homeReadyForPerformance: Bool {
        workspaceStore.loaded && workspaceStore.selected.flatMap { workspaceStore.requests[$0.id] } != nil
    }
    #endif

    var body: some View {
        NavigationStack(path: $path) {
            Group {
                if showingSessions {
                    if store.loaded { SessionsList(path: $path, onStartRequest: startRequest(with:)) } else { ListSkeleton() }
                } else {
                    // FEN-764: reads that fail keep the skeleton while they are
                    // tried again; only after `LoadFailure.after` does the page
                    // say so.
                    switch workspaceStore.homeState {
                    case .empty: loadFailure
                    case .failed: if unavailableLong { LoadFailedView() } else { ListSkeleton() }
                    case .loading: ListSkeleton()
                    case .ready:
                        if let workspace = workspaceStore.selected {
                            if workspaceStore.requests[workspace.id] != nil {
                                WakeupsView(workspaceID: workspace.id, openThread: { path.append(.thread(workspace.id, $0)) })
                                    .id(workspace.id)
                            }
                            else if workspaceStore.unavailable && unavailableLong { LoadFailedView() }
                            else { ListSkeleton() }
                        }
                    }
                }
            }
            .pageBackground()
            .safeAreaInset(edge: .top, spacing: 0) {
                if creditUsage.billing?.outOfCredits == true {
                    OutOfCreditsCard().padding(.horizontal, 16).padding(.bottom, 8)
                } else if let status = creditUsage.billing?.accountStatus {
                    Text(status).font(.system(size: 14)).foregroundStyle(Theme.fg2).padding(16)
                }
            }
            .task(id: "credits/\(path.isEmpty)/\(scenePhase == .active)") {
                guard path.isEmpty, scenePhase == .active else { return }
                if app.preview { creditUsage.showDemo(); return }
                while !Task.isCancelled {
                    await creditUsage.loadBilling(auth.core)
                    do { try await Task.sleep(for: .seconds(30)) } catch { return }
                }
            }
            .refreshable { if showingSessions { await store.refresh() } else { await workspaceStore.refresh() } }
            .task(id: "\(showingSessions)/\(path.isEmpty)/\(scenePhase == .active)") {
                // The sessions home reads the list, and each changed session's
                // latest line, every 4 seconds while it is on screen.
                guard showingSessions, path.isEmpty, scenePhase == .active else { return }
                while !Task.isCancelled {
                    await store.refresh()
                    try? await Task.sleep(for: .seconds(4))
                }
            }
            .task(id: "\(refreshTick)/\(workspaceStore.selected?.id ?? "")") {
                do { try await Task.sleep(for: .seconds(10)) } catch { return }
                if workspaceStore.homeState == .loading || workspaceStore.selected.map({ workspaceStore.requests[$0.id] == nil }) == true {
                    workspaceStore.unavailable = true
                }
            }
            .task(id: workspaceStore.unavailable) {
                // FEN-764: how long the board has been unreachable; the list
                // keeps reading meanwhile (the loop below).
                guard workspaceStore.unavailable else { unavailableLong = false; return }
                guard !unavailableLong else { return }
                try? await Task.sleep(for: .seconds(LoadFailure.after))
                if !Task.isCancelled { unavailableLong = workspaceStore.unavailable }
            }
            .task(id: refreshTick) {
                // FEN-60: the board pushes changes over one stream while the
                // app is in front (WorkspaceStore.startWatching). Polling is only
                // the fallback: rarely while pushes arrive, otherwise every
                // 2 s on the list and 5 s under a thread. Back from the
                // background, or back on the list, restarts this, so nothing
                // waits for the next tick.
                guard scenePhase == .active else { return }
                workspaceStore.startWatching()
                while !Task.isCancelled {
                    // FEN-248: an opening stream sends the whole list first.
                    // Reading it as well downloaded it twice at the moment the
                    // link is slowest (a new connection), so wait for the
                    // stream and read only if it doesn't answer. While it is
                    // live, it keeps the list current: no reads.
                    let deadline = Date.now.addingTimeInterval(6)
                    while workspaceStore.watchPending, Date.now < deadline, !Task.isCancelled {
                        try? await Task.sleep(for: .milliseconds(100))
                    }
                    if !workspaceStore.live || workspaceStore.selected.map({ workspaceStore.requests[$0.id] == nil }) == true { await workspaceStore.refresh() }
                    // The board can't be read: ask the cloud client why
                    // (signed out, computer stopped, no network), for the banner.
                    if workspaceStore.unavailable { await store.refresh(transcripts: false) }
                    // Which agents the + menu offers (FEN-110, as FEN-73 did
                    // for new sessions): at most once a minute.
                    Task { await store.loadCloudAgentsIfStale() }
                    try? await Task.sleep(for: .seconds(workspaceStore.live ? 30 : path.isEmpty ? 2 : 5))
                    workspaceStore.startWatching() // reopens a stream that went quiet
                }
            }
            // FEN-830: a tapped notification opens its thread.
            .onChange(of: PushNotifications.shared.openThread, initial: true) { _, thread in
                guard let thread else { return }
                PushNotifications.shared.openThread = nil
                workspaceStore.selectedID = thread.workspace
                path = [.thread(thread.workspace, thread.number)]
            }
            .onChange(of: scenePhase) { _, phase in
                // The stream closes a little after the app leaves the screen
                // (BackgroundGrace in FennecApp, FEN-234), not here.
                if phase == .active { refreshTick += 1 }
                #if DEBUG || PERF_BENCHMARK
                if phase == .background {
                    PerfWarmReadyProbe.shared.didEnterBackground()
                } else if phase == .active {
                    PerfWarmReadyProbe.shared.didBecomeActive(homeReady: homeReadyForPerformance)
                }
                #endif
            }
            .onChange(of: path.isEmpty) { _, onList in if onList { refreshTick += 1 } }
            // FEN-631: sign new writes and show the person's messages with the account's name.
            .onChange(of: auth.profile, initial: true) { _, profile in workspaceStore.accountName = profile?.name }
            .navigationBarTitleDisplayMode(.inline)
            .safeAreaInset(edge: .top, spacing: 0) { banners }
            .safeAreaInset(edge: .bottom, spacing: 0) { if !workspaceStore.workspaces.isEmpty { bottomBar } }
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button { path.append(.account) } label: {
                        AccountAvatar(core: auth.core, url: auth.profile?.avatarURL, size: 28) {
                            Text(auth.profile?.initials.isEmpty == false ? auth.profile!.initials : L10n.text("ios.me"))
                                .font(.system(size: 13, weight: .medium))
                        }
                    }
                    .accessibilityLabel(L10n.text("ui.account"))
                }
                ToolbarItem(placement: .principal) { if showingSessions { sessionsTitle } else { workspaceMenu } }
                ToolbarItem(placement: .topBarTrailing) {
                    HStack(spacing: 16) {
                        Button { searching = true } label: { Image(systemName: "magnifyingglass").regularIconWeight() }
                            .disabled(workspaceStore.workspaces.isEmpty)
                            .accessibilityLabel(L10n.text("ios.search_requests"))
                            .accessibilityIdentifier("search-requests")
                            #if DEBUG || PERF_BENCHMARK
                            .task(id: homeReadyForPerformance) {
                                if homeReadyForPerformance {
                                    PerfHomeReadyProbe.shared.start()
                                    PerfLoginReadyProbe.shared.homeReady()
                                    if scenePhase == .active {
                                        PerfWarmReadyProbe.shared.didBecomeActive(homeReady: true)
                                    }
                                }
                            }
                            #endif
                    }
                }
            }
            .modifier(WorkspaceDestinations(path: $path))
            .onChange(of: workspaceStore.unsent) { _, unsent in
                // A new request the board refused (FEN-58): leave its thread
                // and open its blank page again with it.
                guard let unsent else { return }
                path.removeAll { $0 == .thread(unsent.workspace, unsent.number) }
                let agent = unsent.agent ?? workspaceStore.workspace(unsent.workspace)?.firstAgent ?? .codex
                path.append(.newRequest(unsent.workspace, agent))
            }
            .sheet(isPresented: $creatingWorkspace) { NewWorkspaceSheet() }
            .sheet(isPresented: $searching) {
                RequestSearchSheet { route in
                    searching = false
                    path.append(route)
                }
            }
            .workspaceActionAlert()
        }
        .tint(Theme.fg)
    }

    // MARK: New request (33)

    /// The agent a new request in the open workspace runs with: the one last
    /// picked in this workspace at the bottom left (FEN-285), while it's still
    /// offered, else the first offered (FEN-184).
    private var currentAgent: AgentKind? {
        let agents = store.newSessionAgents
        let picked = workspaceStore.selected.flatMap { agentPicks[$0.id] } ?? newRequestAgent
        return agents.first { $0.rawValue == picked } ?? agents.first
    }

    private var agentPicks: [String: String] {
        (try? JSONDecoder().decode([String: String].self, from: Data(newRequestAgentByWorkspace.utf8))) ?? [:]
    }

    /// Remember `agent` for the open workspace only (FEN-285).
    private func pickAgent(_ agent: AgentKind) {
        guard let workspace = workspaceStore.selected?.id else { return }
        var picks = agentPicks
        picks[workspace] = agent.rawValue
        if let data = try? JSONEncoder().encode(picks) {
            newRequestAgentByWorkspace = String(decoding: data, as: UTF8.self)
        }
    }

    private func startRequest(with agent: AgentKind) {
        pickAgent(agent)
        if let workspace = workspaceStore.selected { path.append(.newRequest(workspace.id, agent)) }
    }

    /// Bottom bar within thumb reach (FEN-184): one + button. Tapping it
    /// lists the agents ready on the cloud computer (FEN-110, FEN-73), each
    /// with its own mark and none checked; picking one opens its blank page.
    private var bottomBar: some View {
        HStack {
            Spacer(minLength: 0)
            Menu {
                let agents = store.newSessionAgents
                ForEach(agents) { agent in
                    Button { startRequest(with: agent) } label: {
                        Label { Text(agent.displayName) } icon: { AgentIcon(agent: agent, size: 20) }
                    }
                    .accessibilityIdentifier("new-request-agent-\(agent.rawValue)")
                }
                if agents.isEmpty {
                    Text(L10n.text("ios.no_cloud_agents"))
                }
            } label: {
                Image(systemName: "plus").font(.system(size: 22, weight: .medium))
                    .foregroundStyle(Theme.fg)
                    .frame(width: 50, height: 50)
                    .contentShape(Circle())
            }
            // Codex at the top, as listed: a menu opening upward would otherwise
            // put the first agent nearest the button, at the bottom.
            .menuOrder(.fixed)
            .buttonStyle(.plain)
            .glassEffect(.regular.interactive(), in: Circle())
            .disabled(workspaceStore.selected == nil)
            .accessibilityLabel(L10n.text("desktop.new_request"))
            .accessibilityIdentifier("new-request")
        }
        .padding(.horizontal, 16)
        .padding(.bottom, 4)
    }

    /// The sessions home's title: no menu, since workspaces, New workspace and
    /// Usages are not offered on the phone's sessions home.
    private var sessionsTitle: some View {
        VStack(spacing: 0) {
            Text(L10n.text("ui.sessions")).font(.system(size: 15, weight: .semibold))
            Text(sessionsSummary).font(.system(size: 11)).foregroundStyle(Theme.fg3).monospacedDigit()
        }
        .foregroundStyle(Theme.fg)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("home-title")
    }

    // MARK: Workspace menu (19)

    private var workspaceMenu: some View {
        Menu {
            Section {
                Button { homeMode = "sessions" } label: {
                    if showingSessions { Label(L10n.text("ui.sessions"), systemImage: "checkmark") }
                    else { Text(L10n.text("ui.sessions")) }
                    Text(sessionsSummary)
                }
                .accessibilityIdentifier("home-sessions")
            }
            Section {
                ForEach(workspaceStore.workspaces) { workspace in
                    Button {
                        homeMode = "tasks"
                        workspaceStore.selectedID = workspace.id
                        Task { await workspaceStore.refresh() }
                    } label: {
                        if !showingSessions, workspace.id == workspaceStore.selected?.id { Label(workspace.name, systemImage: "checkmark") }
                        else { Text(workspace.name) }
                        Text(workspaceSummary(workspace))
                    }
                }
                Button(L10n.text("desktop.new_project"), systemImage: "plus") { creatingWorkspace = true }
            }
            Section {
                Button(L10n.text("desktop.usages"), systemImage: "gauge.with.needle") { path.append(.usages) }
            }
        } label: {
            VStack(spacing: 0) {
                HStack(spacing: 3) {
                    Text(showingSessions ? L10n.text("ui.sessions") : workspaceStore.selected?.name ?? L10n.text("ios.workspaces"))
                        .font(.system(size: 15, weight: .semibold))
                    Image(systemName: "chevron.down").regularIconWeight().font(.system(size: 10, weight: .semibold))
                }
                if showingSessions {
                    Text(sessionsSummary)
                        .font(.system(size: 11)).foregroundStyle(Theme.fg3).monospacedDigit()
                } else if let workspace = workspaceStore.selected {
                    Text(workspaceSummary(workspace))
                        .font(.system(size: 11)).foregroundStyle(Theme.fg3).monospacedDigit()
                }
            }
            .foregroundStyle(Theme.fg)
        }
        .accessibilityIdentifier("workspace-menu")
    }

    /// "2 in progress": the live sessions working now.
    private var sessionsSummary: String {
        L10n.text("desktop.in_progress", values: ["n": String(store.sessions.filter { $0.state == .working }.count)])
    }

    private func workspaceSummary(_ workspace: BoardWorkspace) -> String {
        let list = workspaceStore.list(workspace.id)
        let working = list.filter { $0.status_.running }.count
        return L10n.text("desktop.in_progress", values: ["n": String(working)])
    }

    // MARK: List (18, 21)

    // MARK: Banners (38)

    @ViewBuilder
    private var banners: some View {
        if showingSessions, let issue = store.issue {
            ConnectionIssueBanner(issue: issue, onSignIn: { auth.signOut() })
                .padding(.horizontal, 16).padding(.bottom, 4)
        } else if workspaceStore.unavailable, !workspaceStore.workspaces.isEmpty, let issue = store.issue {
            ConnectionIssueBanner(issue: issue, onSignIn: { auth.signOut() })
                .padding(.horizontal, 16).padding(.bottom, 4)
        } else if workspaceStore.unavailable, unavailableLong, let workspace = workspaceStore.selected, workspaceStore.requests[workspace.id] != nil {
            // FEN-764: a list on screen stays as it is while reads are
            // retried; the banner only for a long outage.
            HStack {
                WorkspaceBanner(icon: workspaceStore.lastSync == nil ? "icloud.slash" : "arrow.triangle.2.circlepath",
                        text: workspaceStore.lastSync.map { L10n.text("ios.workspaces_stale", values: ["age": age($0)]) }
                            ?? L10n.text("desktop.board_unavailable"))
                Button(L10n.text("desktop.k_retry")) { Task { await workspaceStore.refresh() } }
                    .padding(.trailing, 16)
            }
        }
    }

    private var loadFailure: some View {
        VStack(spacing: 12) {
            Text(L10n.text("ios.list_load_failed")).foregroundStyle(Theme.fg2)
            Button(L10n.text("desktop.k_retry")) { Task { await workspaceStore.refresh() } }
                .accessibilityIdentifier("workspaces-retry")
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private func age(_ date: Date) -> String {
        let minutes = Int(Date.now.timeIntervalSince(date) / 60)
        if minutes < 60 { return L10n.text("desktop.minutes", values: ["n": String(max(minutes, 1))]) }
        return L10n.text("desktop.hours", values: ["n": String(minutes / 60)])
    }
}

struct WorkspaceBanner: View {
    var icon: String
    var text: String
    var body: some View {
        HStack(spacing: 10) {
            Image(systemName: icon).regularIconWeight().foregroundStyle(Theme.fg3)
            Text(text).font(.system(size: 13.5)).foregroundStyle(Theme.fg2)
            Spacer(minLength: 0)
        }
        .padding(12)
        .background(Theme.surface, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
        .padding(.horizontal, 16).padding(.bottom, 4)
    }
}

extension BoardRequest {
    /// The second line of a row: who said what last.
    var latestLine: String {
        if status_ == .failed, !(failure_code ?? "").isEmpty || !(failure ?? "").isEmpty {
            return "\(status_.label) · \(BoardFailure.text(code: failure_code, failure: failure))"
        }
        // FEN-545: a request that needs you says what it is waiting on.
        if status_ == .you, let waiting, !waiting.isEmpty {
            return "\(status_.label) · \(waiting)"
        }
        let text = (latest?.displayBody ?? "").replacingOccurrences(of: "\n", with: " ")
        return status_.needsYou ? "\(status_.label) · \(text)" : text
    }
}

/// One request: agent icon (no status dot once done), title and time, then reference and latest line.
struct RequestRow: View {
    var request: BoardRequest
    var workspace: BoardWorkspace
    var line: String

    var body: some View {
        HStack(spacing: 13) {
            RequestIcon(request: request, workspace: workspace)
            VStack(alignment: .leading, spacing: 2) {
                HStack(alignment: .firstTextBaseline, spacing: 7) {
                    Text(request.title).font(.rowTitle).lineLimit(1)
                    Spacer(minLength: 4)
                    Group {
                        if request.status_ == .working {
                            TimelineView(.everyMinute) { context in
                                Text(request.runningTime(at: context.date))
                            }
                        } else {
                            Text(shortTime(request.updatedDate))
                        }
                    }.font(.system(size: 12.5)).foregroundStyle(Theme.fg3).monospacedDigit()
                }
                // The reference leads the second line so the title gets the full
                // width of the first one on a phone (FEN-54).
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Text(request.reference(workspace.key)).font(.system(size: 11.5, design: .monospaced)).foregroundStyle(Theme.fg3)
                        .fixedSize()
                    Text(line).font(.rowBody).foregroundStyle(Theme.fg2).lineLimit(1)
                }
            }
        }
        .padding(.horizontal, 18)
        .padding(.vertical, 9)
        .contentShape(Rectangle())
        .accessibilityIdentifier("request-\(request.number)")
    }
}

struct RequestIcon: View {
    var request: BoardRequest
    var workspace: BoardWorkspace
    var size: CGFloat = 30

    var body: some View {
        if let agent = request.agentKind ?? workspace.firstAgent {
            // Status dot at the bottom-right, like the session list's StatusDot (FEN-66).
            // A done request shows the plain agent icon: the Done page already
            // says it is done, so a checkmark on every row repeats it (FEN-116).
            AgentIcon(agent: agent, size: size)
                .overlay(alignment: .bottomTrailing) {
                    if request.status_ != .resolved {
                        Circle().fill(request.status_.color).frame(width: 7, height: 7)
                            .background(Circle().stroke(Theme.bg, lineWidth: 4))
                    }
                }
        } else if request.status_ == .resolved {
            tile(Image(systemName: "checkmark"), Theme.working)
        } else {
            tile(Image(systemName: "circle.fill"), request.status_.color)
        }
    }

    private func tile(_ image: Image, _ color: Color) -> some View {
        image.font(.system(size: size * 0.45, weight: .medium)).regularIconWeight().foregroundStyle(color)
            .frame(width: size, height: size)
            .background(Theme.surface, in: RoundedRectangle(cornerRadius: size * 0.3, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: size * 0.3, style: .continuous).strokeBorder(Theme.line))
    }
}

extension View {
    /// Shows what the last workspace change failed with.
    func workspaceActionAlert() -> some View { modifier(WorkspaceActionAlert()) }
}

private struct WorkspaceActionAlert: ViewModifier {
    @Environment(WorkspaceStore.self) private var workspaceStore
    func body(content: Content) -> some View {
        content.alert(L10n.text("desktop.action_failed"), isPresented: Binding(
            get: { workspaceStore.actionError != nil }, set: { if !$0 { workspaceStore.actionError = nil } })) {
            Button(L10n.text("ui.ok"), role: .cancel) {}
        } message: { Text(workspaceStore.actionError ?? "") }
    }
}

// MARK: Search (24)

/// Requests and thread messages in every workspace, from home's search bar.
struct RequestSearchSheet: View {
    var open: (WorkspaceRoute) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var query = ""
    // The search bar takes the keyboard as the sheet opens: search is why it opened.
    @FocusState private var searchFocused: Bool

    var body: some View {
        NavigationStack {
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 0) {
                    RequestSearchResults(query: query, open: open)
                }
            }
            // Home's rows stay behind the sheet with the same identifiers.
            .accessibilityIdentifier("search-results")
            .pageBackground()
            .navigationTitle(L10n.text("ios.search"))
            .navigationBarTitleDisplayMode(.inline)
            .searchable(text: $query, placement: .navigationBarDrawer(displayMode: .always),
                        prompt: L10n.text("ios.search_requests"))
            .searchFocused($searchFocused)
            .task { searchFocused = true }
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button(L10n.text("desktop.cancel")) { dismiss() } }
            }
        }
    }
}

struct RequestSearchResults: View {
    @Environment(WorkspaceStore.self) private var workspaceStore
    var query: String
    var open: (WorkspaceRoute) -> Void

    var body: some View {
        let q = query.trimmingCharacters(in: .whitespaces)
        let hits = results(q)
        if !hits.requests.isEmpty {
            GroupHeader(title: L10n.text("ios.requests"), count: hits.requests.count)
            ForEach(hits.requests, id: \.1.number) { workspace, r in
                Button { open(.thread(workspace.id, r.number)) } label: {
                    RequestRow(request: r, workspace: workspace, line: "\(workspace.name) · \(r.status_.label)")
                }
                .buttonStyle(.plain)
            }
        }
        if !hits.messages.isEmpty {
            GroupHeader(title: L10n.text("ios.in_threads"), count: hits.messages.count)
            ForEach(Array(hits.messages.enumerated()), id: \.offset) { _, hit in
                Button { open(.thread(hit.0.id, hit.1.number)) } label: {
                    HStack(alignment: .top, spacing: 13) {
                        Text(hit.1.reference(hit.0.key)).font(.system(size: 11.5, design: .monospaced)).foregroundStyle(Theme.fg3)
                            .frame(width: 58, alignment: .leading).padding(.top, 2)
                        VStack(alignment: .leading, spacing: 3) {
                            Text(hit.2).font(.system(size: 14)).foregroundStyle(Theme.fg).lineLimit(3)
                            Text(hit.1.title).font(.system(size: 12)).foregroundStyle(Theme.fg3).lineLimit(1)
                        }
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 18).padding(.vertical, 8).contentShape(Rectangle())
                }
                .buttonStyle(.plain)
            }
        }
    }

    private func results(_ q: String) -> (requests: [(BoardWorkspace, BoardRequest)], messages: [(BoardWorkspace, BoardRequest, String)]) {
        guard !q.isEmpty else { return ([], []) }
        let digits = q.uppercased().split(separator: "-").last.map(String.init) ?? q
        var requests: [(BoardWorkspace, BoardRequest)] = []
        var messages: [(BoardWorkspace, BoardRequest, String)] = []
        for workspace in workspaceStore.workspaces {
            for r in workspaceStore.list(workspace.id) {
                if r.title.localizedCaseInsensitiveContains(q) || String(r.number) == digits
                    || r.reference(workspace.key).localizedCaseInsensitiveContains(q) {
                    requests.append((workspace, r))
                }
                let thread = workspaceStore.thread(workspace.id, r.number)
                for message in thread?.messages ?? [r.latest].compactMap({ $0 }) where message.displayBody.localizedCaseInsensitiveContains(q) {
                    messages.append((workspace, r, snippet(message.displayBody, q)))
                }
            }
        }
        return (Array(requests.prefix(30)), Array(messages.prefix(30)))
    }

    private func snippet(_ body: String, _ q: String) -> String {
        let flat = body.replacingOccurrences(of: "\n", with: " ")
        guard let range = flat.range(of: q, options: .caseInsensitive) else { return flat }
        let start = flat.index(range.lowerBound, offsetBy: -40, limitedBy: flat.startIndex) ?? flat.startIndex
        return (start == flat.startIndex ? "" : "…") + flat[start...]
    }
}
