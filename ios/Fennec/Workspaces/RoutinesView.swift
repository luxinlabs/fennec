import SwiftUI

struct ChannelReplyQuote: Equatable {
    var messageID: Int
    var body: String

    init(message: RoutineMessage) {
        self.messageID = message.id
        self.body = FormResponseText.readable(message.body ?? "")
    }
}

struct RoutineChannelView: View {
    @FocusState private var composerFocused: Bool
    var workspaceID: String
    @State var draft: String
    @Environment(WorkspaceStore.self) private var workspaceStore
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var scenePhase
    @State private var channel: RoutineChannel?
    @State private var replying: ChannelReplyQuote?
    @State private var failed = false
    @State private var busy = false
    @State private var hasOlder = false
    @State private var loadingOlder = false
    @State private var expandedReopenMessages: Set<Int> = []

    init(workspaceID: String, draft: String = "", initialQuote: ChannelReplyQuote? = nil) {
        self.workspaceID = workspaceID
        _draft = State(initialValue: draft)
        _replying = State(initialValue: initialQuote)
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 20) {
                    if hasOlder {
                        Button(L10n.text("desktop.routine_older")) { Task { await older() } }.disabled(loadingOlder)
                    }
                    let visible = RoutineChannel.visibleMessages(channel?.messages ?? [])
                    let liveComputerID = RoutineChannel.liveComputerMessageID(in: visible)
                    ForEach(visible) { message in
                        let endedScreen = message.screenEndedLabel(liveMessageID: liveComputerID)
                        VStack(alignment: .leading, spacing: 8) {
                            if let quote = message.quote {
                                Text(channelPlainText(quote.body ?? "")).font(.caption).foregroundStyle(.secondary).lineLimit(2)
                            }
                            Text(message.agent == true ? "Fennec" : workspaceStore.shownAuthor(message.author))
                                .font(.caption).foregroundStyle(.secondary)
                            if let proposal = message.proposal, proposal.isRoutine, let routine = proposal.watcher {
                                Text(routine.displayTitle).fontWeight(.medium)
                            }
                            if let summary = message.reopenSummaryLayout(workspaceKey: workspaceKey) {
                                reopenSummaryView(message.id, summary)
                            } else if message.form?.fields?.count != 1 || message.form?.fields?.first?.label.trimmingCharacters(in: .whitespacesAndNewlines) != message.body?.trimmingCharacters(in: .whitespacesAndNewlines) {
                                MarkdownText(text: FormResponseText.readable(message.body ?? "")).textSelection(.enabled)
                            }
                            ChannelMessageImages(workspaceID: workspaceID, message: message)
                            if let form = message.form {
                                MessageFormView(workspaceID: workspaceID, messageID: message.id, form: form, refresh: { await load() }, returnFocus: { composerFocused = true }, screenEnded: endedScreen)
                            }
                            if let proposal = message.proposal, proposal.isRoutine || proposal.isDecision {
                                proposalActions(message.id, proposal)
                            }
                            if let ended = endedScreen, message.form == nil || ["pending", "closed"].contains(message.form?.state) {
                                HStack {
                                    Spacer()
                                    Text(ended).font(.caption).foregroundStyle(.secondary)
                                }.accessibilityIdentifier("screen-ended-\(message.id)")
                            }
                        }.frame(maxWidth: .infinity, alignment: .leading)
                            .onAppear { Telemetry.shared.reply("client_reply_displayed", traces: message.traces ?? []) }
                            .padding(message.form?.kind == "form" ? 16 : 0)
                            .background(message.form?.kind == "form" ? Theme.formSurface : .clear, in: RoundedRectangle(cornerRadius: 24))
                            .contentShape(Rectangle())
                            .contextMenu {
                                Button { replying = ChannelReplyQuote(message: message); composerFocused = true } label: {
                                    Label(L10n.text("desktop.main_quote_reply"), systemImage: "arrowshape.turn.up.left")
                                }
                                Button { UIPasteboard.general.string = channelPlainText(message.body ?? "") } label: {
                                    Label(L10n.text("desktop.context_copy_text"), systemImage: "doc.on.doc")
                                }
                                ForEach(channelLinks(FormResponseText.readable(message.body ?? "")), id: \.self) { link in
                                    Button { UIPasteboard.general.url = link } label: {
                                        Label(L10n.text("desktop.context_copy_link"), systemImage: "link")
                                    }
                                }
                                ForEach((message.attachments ?? []).filter { $0.media_type?.hasPrefix("image/") == true }) { image in
                                    Button {
                                        Task {
                                            do {
                                                let data = try await workspaceStore.imageData(image)
                                                guard let decoded = UIImage(data: data) else { failed = true; return }
                                                UIPasteboard.general.image = decoded
                                            } catch { failed = true }
                                        }
                                    } label: {
                                        Label(L10n.text("desktop.context_copy_image"), systemImage: "photo")
                                    }
                                }
                            }
                    }
                    if channel?.working == true { ProgressView() }
                    if failed {
                        Button(L10n.text("desktop.k_retry")) { Task { await load() } }
                        Text(L10n.text("desktop.routine_action_failed")).font(.caption).foregroundStyle(.secondary)
                    }
                }.padding()
            }
            .defaultScrollAnchor(.bottom)
            .safeAreaInset(edge: .bottom) {
                VStack(spacing: 6) {
                if let replying {
                    HStack {
                        Text(channelPlainText(replying.body)).font(.caption).lineLimit(2)
                        Spacer()
                        Button { self.replying = nil } label: { Image(systemName: "xmark") }
                            .buttonStyle(CircularDismissButtonStyle())
                            .accessibilityLabel(L10n.text("desktop.cancel"))
                    }.padding(.horizontal)
                }
                HStack(alignment: .bottom) {
                    TextField(L10n.text("desktop.routine_message"), text: $draft, axis: .vertical).lineLimit(1...6)
                        .accessibilityIdentifier("owner-channel-composer")
                        .focused($composerFocused).tint(.primary)
                    Button { Task { await send() } } label: { Image(systemName: "arrow.up") }
                        .buttonStyle(.bordered).disabled(busy || draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                        .accessibilityLabel(L10n.text("desktop.send"))
                        .accessibilityIdentifier("owner-channel-send")
                }.padding().background(.bar)
                }
            }
            .navigationTitle(L10n.text("desktop.routine_channel"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .topBarTrailing) { Button(L10n.text("desktop.routine_close")) { dismiss() } } }
            .onAppear {
                if replying != nil {
                    composerFocused = true
                }
            }
            .task(id: scenePhase) {
                guard scenePhase == .active else { return }
                repeat {
                    await load()
                    do { try await Task.sleep(for: .seconds(4)) } catch { return }
                } while !Task.isCancelled
            }
        }
    }

    private var workspaceKey: String {
        workspaceStore.workspaces.first(where: { $0.id == workspaceID })?.key ?? ""
    }

    @ViewBuilder private func reopenSummaryView(_ messageID: Int, _ summary: ReopenSummaryLayout) -> some View {
        let expanded = expandedReopenMessages.contains(messageID)
        let toggleLabel: String = if expanded {
            L10n.text("desktop.reopen_summary_less")
        } else if summary.rows.count == 1 {
            L10n.text("desktop.reopen_summary_one")
        } else {
            L10n.text("desktop.reopen_summary_more", values: ["n": "\(summary.rows.count)"])
        }

        if !summary.lead.isEmpty {
            MarkdownText(text: summary.lead).textSelection(.enabled)
        }
        VStack(alignment: .leading, spacing: 4) {
            if expanded {
                ForEach(summary.rows) { row in
                    let status = workspaceStore.requests[workspaceID]?.first(where: { $0.number == row.number })?.status
                    HStack(spacing: 8) {
                        HStack(spacing: 6) {
                            Text(row.reference)
                                .font(.subheadline.weight(.medium))
                                .underline()
                                .fixedSize(horizontal: true, vertical: false)
                            if !row.summary.isEmpty {
                                Text(row.summary)
                                    .font(.subheadline)
                                    .lineLimit(1)
                                    .truncationMode(.tail)
                            }
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        if status == nil || status == "resolved" {
                            Button(L10n.text("desktop.reopen")) {
                                Task { await workspaceStore.reopen(workspaceID, row.number) }
                            }
                            .font(.caption.weight(.medium))
                            .foregroundStyle(.secondary)
                            .padding(.horizontal, 8)
                            .padding(.vertical, 3)
                            .contentShape(Capsule())
                            .buttonStyle(.plain)
                            .disabled(busy)
                        } else {
                            Text(L10n.text("desktop.ingestion_a_reopen"))
                                .font(.caption.weight(.medium))
                                .foregroundStyle(.secondary)
                        }
                    }
                    .frame(minHeight: 24)
                }
            }
            HStack {
                Spacer()
                Button(toggleLabel) {
                    withAnimation(.easeInOut(duration: 0.15)) {
                        if expandedReopenMessages.contains(messageID) {
                            expandedReopenMessages.remove(messageID)
                        } else {
                            expandedReopenMessages.insert(messageID)
                        }
                    }
                }
                .font(.caption.weight(.medium))
                .foregroundStyle(.secondary)
                .padding(.horizontal, 8)
                .padding(.vertical, 3)
                .contentShape(Capsule())
                .buttonStyle(.plain)
            }
            .padding(.top, expanded ? 2 : 0)
        }
        if !summary.tail.isEmpty {
            MarkdownText(text: summary.tail).textSelection(.enabled)
        }
    }

    @ViewBuilder private func proposalActions(_ id: Int, _ proposal: RoutineProposal) -> some View {
        HStack {
            Spacer()
            if proposal.state == "pending" {
                Button(L10n.text(proposal.isActionDecision ? "desktop.decision_action_later" : proposal.isDecision ? "desktop.decision_decline" : proposal.action == "retire" ? "desktop.watcher_keep" : "desktop.watcher_reject")) {
                    Task { await decide(id, "reject") }
                }.buttonStyle(.plain).disabled(busy)
                Button {
                    Task { await decide(id, "approve") }
                } label: {
                    Label(L10n.text(proposal.isActionDecision ? "desktop.decision_action_done" : proposal.isDecision ? "desktop.decision_approve" : proposal.action == "retire" ? "desktop.watcher_retire" : "desktop.watcher_approve"), systemImage: "checkmark")
                        .font(.system(size: 14, weight: .medium)).padding(.horizontal, 16).frame(height: 36)
                }.buttonStyle(.plain).glassEffect(.regular.interactive(), in: Capsule()).disabled(busy)
            } else if proposal.isDecision && proposal.state == "approved" {
                // FEN-545 / FEN-571: "✓ Approved FEN-n" or "✓ Done FEN-n".
                let doneKey = proposal.isActionDecision ? "desktop.resolved" : "desktop.proposal_approved"
                Text("✓ " + L10n.text(doneKey) + ((proposal.decision?.ref).map { " " + $0 } ?? ""))
                    .font(.caption).foregroundStyle(.secondary)
            } else if proposal.state != "started" {
                Text(L10n.text(proposal.isDecision ? decisionKey(proposal) : stateKey(proposal.state))).font(.caption).foregroundStyle(.secondary)
            }
        }
    }

    private func decisionKey(_ proposal: RoutineProposal) -> String {
        switch proposal.state {
        case "rejected": proposal.isActionDecision ? "desktop.decision_action_deferred" : "desktop.decision_declined"
        case "closed": proposal.isActionDecision ? "desktop.decision_action_closed" : "desktop.decision_closed"
        default: "desktop.watcher_superseded"
        }
    }

    private func stateKey(_ state: String?) -> String {
        switch state {
        case "approved", "auto": "desktop.proposal_approved"
        case "rejected": "desktop.proposal_rejected"
        case "stopped": "desktop.ingestion_stopped"
        default: "desktop.watcher_superseded"
        }
    }

    private func load() async {
        let span = channel == nil ? Telemetry.shared.begin(.channelOpen) : nil
        do {
            let page = try await workspaceStore.routineChannel(workspaceID)
            if channel == nil { hasOlder = page.older == true }
            merge(page)
            failed = false
            Telemetry.shared.finish(span)
        }
        catch {
            Telemetry.shared.finish(span, error: error)
            failed = true
        }
    }

    private func merge(_ page: RoutineChannel, isOlder: Bool = false) {
        var messages = Dictionary((channel?.messages ?? []).map { ($0.id, $0) }, uniquingKeysWith: { _, newer in newer })
        if let removed = page.removed, !removed.isEmpty {
            for id in removed { messages.removeValue(forKey: id) }
        }
        for message in page.messages ?? [] { messages[message.id] = message }
        let sorted = messages.values.sorted { $0.id < $1.id }
        channel = RoutineChannel(messages: sorted, working: page.working, older: hasOlder)
    }

    private func older() async {
        guard let before = channel?.messages?.map(\.id).min() else { return }
        loadingOlder = true
        defer { loadingOlder = false }
        do {
            let page = try await workspaceStore.routineChannel(workspaceID, before: before)
            hasOlder = page.older == true
            merge(page, isOlder: true)
        } catch { failed = true }
    }

    private func send() async {
        let text = draft.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty, !busy else { return }
        busy = true
        defer { busy = false }
        do {
            try await workspaceStore.sendRoutineMessage(
                workspaceID,
                text: text,
                quote: replying?.messageID
            )
            draft = ""
            replying = nil
            await load()
        }
        catch { failed = true }
    }

    private func decide(_ id: Int, _ decision: String) async {
        busy = true
        defer { busy = false }
        do { try await workspaceStore.decideRoutine(workspaceID, message: id, decision: decision); await load() }
        catch { failed = true }
    }
}

@MainActor func channelPlainText(_ source: String) -> String {
    MarkdownBlock.blocks(FormResponseText.readable(source)).map { block in
        switch block {
        case .paragraph(let text), .heading(_, let text), .quote(let text):
            return String(MarkdownBlock.inline(text).characters)
        case .code(let text), .mermaid(let text): return text
        case .list(let items): return items.map { String(MarkdownBlock.inline($0.text).characters) }.joined(separator: "\n")
        case .table(let header, _, let rows):
            return ([header] + rows).map { row in row.map { String(MarkdownBlock.inline($0).characters) }.joined(separator: "\t") }.joined(separator: "\n")
        case .rule: return ""
        }
    }.filter { !$0.isEmpty }.joined(separator: "\n")
}

/// Building an NSDataDetector costs far more than a scan, and menus call this
/// once per row; NSDataDetector is immutable and safe to share (FEN-835).
private let channelLinkDetector = try? NSDataDetector(types: NSTextCheckingResult.CheckingType.link.rawValue)

func channelLinks(_ source: String) -> [URL] {
    let links = channelLinkDetector?.matches(in: source, range: NSRange(source.startIndex..., in: source)).compactMap(\.url) ?? []
    var seen = Set<URL>()
    return links.filter { seen.insert($0).inserted }
}

private struct ChannelMessageImages: View {
    var workspaceID: String
    var message: RoutineMessage
    @Environment(WorkspaceStore.self) private var workspaceStore
    @State private var thumbnails: [String: String] = [:]

    private var images: [BoardAttachment] {
        (message.attachments ?? []).map { attachment in
            var image = attachment
            image.thumbnail = thumbnails[image.id] ?? image.thumbnail
            return image
        }
    }

    var body: some View {
        AttachmentThumbnails(attachments: images, trailing: message.agent != true)
            .task(id: "\(workspaceID)/\(message.id)") {
                guard images.contains(where: { $0.thumbnail?.isEmpty != false }) else { return }
                while !Task.isCancelled {
                    do {
                        thumbnails = try await workspaceStore.channelThumbnails(workspaceID, message: message.id)
                        return
                    } catch {
                        do { try await Task.sleep(for: .seconds(5)) } catch { return }
                    }
                }
            }
    }
}
