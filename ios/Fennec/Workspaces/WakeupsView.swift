import SwiftUI

struct WakeThreadRef: Decodable, Hashable {
    var ref: String
    var number: Int
    var title: String?
}

struct WakeRecord: Decodable, Identifiable, Hashable {
    var id: String
    var at: String
    var finished: String?
    var causes: [String]?
    var summary: String
    var detail: String?
    var kind: String?
    var highlight: Bool?
    var threads: [WakeThreadRef]?
    var messages: [Int]?
    var tokens: Int?
    var outcome: String?
}

struct WakeHeatmapHour: Decodable, Hashable {
    var count: Int?
    var causes: [String: Int]?
}

struct WakeHeatmapDay: Decodable, Hashable {
    var date: String
    var hours: [WakeHeatmapHour]
}

struct WakeupsFeed: Decodable {
    var days: Int?
    var total: Int?
    var total24h: Int?
    var maxHour: Int?
    var tzOffset: Int?
    var heatmap: [WakeHeatmapDay]?
    var events: [WakeRecord]?
    var nextBefore: String?
    var hasMore: Bool?

    enum CodingKeys: String, CodingKey {
        case days, total, heatmap, events
        case total24h = "total_24h"
        case maxHour = "max_hour"
        case tzOffset = "tz_offset"
        case nextBefore = "next_before"
        case hasMore = "has_more"
    }
}

private struct SelectedWakeCell: Equatable {
    var dayIndex: Int
    var hour: Int
    var dateLabel: String
    var cell: WakeHeatmapHour
}

private enum RoutineGroupKind {
    case accepted, filed, updated
}

/// FEN-1385: one entry of an aggregated group with the threads it still leads
/// with after the day's de-duplication.
private struct AggregateRow: Identifiable {
    let ev: WakeRecord
    let threads: [WakeThreadRef]

    var id: String { ev.id }
}

/// Drops a parenthesized mention of threads the row already leads with, such
/// as the tail of "Shipped the patrol change (FEN-1383)". Parentheses holding
/// anything else stay.
func wakeSummaryWithoutLeadingRefs(_ summary: String, refs: [String]) -> String {
    guard !refs.isEmpty else { return summary }
    let shown = Set(refs.map { $0.lowercased() })
    let separators = CharacterSet.whitespacesAndNewlines.union(CharacterSet(charactersIn: ",/\u{FF0C}\u{3001}"))
    var out = ""
    var rest = Substring(summary)
    while let open = rest.firstIndex(where: { $0 == "(" || $0 == "\u{FF08}" }) {
        let after = rest[rest.index(after: open)...]
        guard let close = after.firstIndex(where: { $0 == ")" || $0 == "\u{FF09}" }) else { break }
        let tokens = String(after[..<close]).components(separatedBy: separators).filter { !$0.isEmpty }
        if !tokens.isEmpty && tokens.allSatisfy({ shown.contains($0.lowercased()) }) {
            var head = String(rest[..<open])
            while let last = head.last, last.isWhitespace { head.removeLast() }
            out += head
        } else {
            out += rest[...close]
        }
        rest = after[after.index(after: close)...]
    }
    out += rest
    let trimmed = out.trimmingCharacters(in: .whitespacesAndNewlines)
    return trimmed.isEmpty ? summary : trimmed
}

private enum TimelineNode: Identifiable {
    case highlight(WakeRecord)
    case aggregate(key: String, kind: RoutineGroupKind, rows: [AggregateRow])

    var id: String {
        switch self {
        case .highlight(let ev): return "h-\(ev.id)"
        case .aggregate(let key, _, _): return "a-\(key)"
        }
    }
}

struct WakeupsView: View {
    let workspaceID: String
    let openThread: (Int) -> Void

    @Environment(WorkspaceStore.self) private var workspaceStore
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var feed: WakeupsFeed?
    @State private var loading = false
    @State private var loadError: String?
    @State private var loadingMore = false
    @State private var selectedCell: SelectedWakeCell?
    /// FEN-1385: groups start expanded; this holds the ones the person collapsed.
    @State private var collapsedGroups: Set<String> = []

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                if let feed {
                    heatmapSection(feed)
                        .padding(.horizontal, 16)
                    activeThreadsSection
                    timelineSection(feed)
                        .padding(.horizontal, 16)
                } else if let loadError {
                    activeThreadsSection
                    VStack(spacing: 8) {
                        Text(L10n.text("desktop.load_failed"))
                            .font(.system(size: 13, weight: .medium))
                            .foregroundStyle(Theme.fg)
                        if !loadError.isEmpty {
                            Text(loadError)
                                .font(.system(size: 11.5))
                                .foregroundStyle(Theme.fg3)
                                .multilineTextAlignment(.center)
                        }
                        Button {
                            Task { await reload() }
                        } label: {
                            Text(L10n.text("desktop.k_retry"))
                                .font(.system(size: 13, weight: .medium))
                                .foregroundStyle(Theme.fg)
                                .padding(.horizontal, 14)
                                .padding(.vertical, 6)
                                .background(Theme.surface, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                                .overlay(
                                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                                        .strokeBorder(Theme.line, lineWidth: 1)
                                )
                        }
                        .buttonStyle(.plain)
                        .padding(.top, 4)
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.horizontal, 16)
                    .padding(.vertical, 36)
                } else {
                    activeThreadsSection
                    skeletonView
                        .padding(.horizontal, 16)
                }
            }
            .padding(.vertical, 12)
            .animation(activeRowAnimation, value: activeThreadsAnimationKey)
        }
        .background(Theme.bg)
        .navigationTitle(L10n.text("desktop.wakeups"))
        .navigationBarTitleDisplayMode(.inline)
        .task(id: workspaceID) { await reload() }
        .refreshable { await reload() }
    }

    private var activeNeedsYou: [BoardRequest] {
        workspaceStore.list(workspaceID)
            .filter { $0.status_.needsYou }
            .sorted { $0.updatedDate > $1.updatedDate }
    }

    private var activeRunning: [BoardRequest] {
        workspaceStore.list(workspaceID)
            .filter { $0.status_.running }
            .sorted { ($0.createdDate, $0.number) > ($1.createdDate, $1.number) }
    }

    private var hasActiveThreads: Bool {
        !activeNeedsYou.isEmpty || !activeRunning.isEmpty
    }

    private var activeThreadsAnimationKey: [String] {
        activeNeedsYou.map { "y-\($0.number)" } + activeRunning.map { "w-\($0.number)" }
    }

    private var activeRowAnimation: Animation? {
        reduceMotion ? nil : .timingCurve(0.23, 1.0, 0.32, 1.0, duration: 0.24)
    }

    private var activeRowTransition: AnyTransition {
        reduceMotion
            ? .identity
            : .asymmetric(
                insertion: .opacity,
                removal: .opacity.combined(with: .offset(y: -4))
            )
    }

    @ViewBuilder
    private var activeThreadsSection: some View {
        if let workspace = workspaceStore.workspaces.first(where: { $0.id == workspaceID }) {
            let needs = activeNeedsYou
            let running = activeRunning
            if !needs.isEmpty || !running.isEmpty {
                VStack(alignment: .leading, spacing: 0) {
                    if !needs.isEmpty {
                        activeThreadsGroup(
                            title: L10n.text("desktop.needs_you"),
                            rows: needs,
                            workspace: workspace,
                            topPadding: 0
                        )
                        .transition(activeRowTransition)
                    }
                    if !running.isEmpty {
                        activeThreadsGroup(
                            title: L10n.text("desktop.working"),
                            rows: running,
                            workspace: workspace,
                            topPadding: needs.isEmpty ? 0 : 8
                        )
                        .transition(activeRowTransition)
                    }
                }
            }
        }
    }

    @ViewBuilder
    private func activeThreadsGroup(
        title: String,
        rows: [BoardRequest],
        workspace: BoardWorkspace,
        topPadding: CGFloat
    ) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 6) {
                Text(title).font(.groupHeader).foregroundStyle(Theme.fg2)
                Text("\(rows.count)")
                    .font(.system(size: 13))
                    .foregroundStyle(Theme.fg3)
                    .monospacedDigit()
                    .contentTransition(reduceMotion ? .identity : .numericText())
                Spacer()
            }
            .padding(.horizontal, 18)
            .padding(.top, topPadding)
            .padding(.bottom, 4)

            ForEach(Array(rows.enumerated()), id: \.element.id) { idx, r in
                VStack(spacing: 0) {
                    Button { openThread(r.number) } label: {
                        RequestRow(request: r, workspace: workspace, line: r.latestLine)
                    }
                    .buttonStyle(.plain)
                    if idx + 1 < rows.count {
                        Rectangle()
                            .fill(Theme.line.opacity(0.6))
                            .frame(height: 0.5)
                            .padding(.horizontal, 18)
                    }
                }
                .transition(activeRowTransition)
            }
        }
    }

    private func reload() async {
        loading = true
        loadError = nil
        defer { loading = false }
        do {
            feed = try await workspaceStore.wakeups(workspaceID, limit: 50)
        } catch {
            loadError = error.localizedDescription
        }
    }

    private func loadMore() async {
        guard !loadingMore, let current = feed, current.hasMore == true,
              let cursor = current.nextBefore, !cursor.isEmpty else { return }
        loadingMore = true
        defer { loadingMore = false }
        if let page = try? await workspaceStore.wakeups(workspaceID, before: cursor, limit: 50) {
            var updated = current
            var existing = Set((updated.events ?? []).map(\.id))
            var merged = updated.events ?? []
            for ev in page.events ?? [] where existing.insert(ev.id).inserted {
                merged.append(ev)
            }
            updated.events = merged
            updated.nextBefore = page.nextBefore
            updated.hasMore = page.hasMore
            feed = updated
        }
    }

    @ViewBuilder
    private func heatmapSection(_ feed: WakeupsFeed) -> some View {
        let days = feed.heatmap ?? []
        let total = feed.total24h ?? heatmapLast24hTotal(days)
        let mergedBuckets: [[WakeHeatmapHour]] = days.map { day in
            (0..<6).map { slot in
                mergeHourRange(day.hours, start: slot * 4, end: slot * 4 + 4)
            }
        }
        let maxBucket = max(mergedBuckets.flatMap { $0 }.compactMap(\.count).max() ?? 0, 1)
        let totalLabel = total == 1
            ? L10n.text("desktop.wakeups_total_one")
            : L10n.text("desktop.wakeups_total", values: ["n": String(total)])

        let axisIndices: [Int] = days.count >= 4
            ? [0, days.count / 3, (days.count * 2) / 3, days.count - 1]
            : (days.isEmpty ? [] : [0, days.count - 1])

        VStack(alignment: .leading, spacing: 4) {
            Text(totalLabel)
                .font(.system(size: 11, weight: .regular))
                .foregroundStyle(Theme.fg3)

            // X-axis: 30 day columns (oldest → Today), evenly spaced labels.
            HStack(spacing: 5) {
                Color.clear.frame(width: 18, height: 1)
                HStack {
                    ForEach(Array(axisIndices.enumerated()), id: \.offset) { idx, col in
                        if idx > 0 { Spacer() }
                        let day = days[col]
                        let isToday = isTodayDate(day.date)
                        let label = isToday ? L10n.text("desktop.wakeups_today_short") : shortMonthDay(day.date)
                        Text(label)
                            .font(.system(size: 9.5, weight: .regular))
                            .foregroundStyle(isToday ? Theme.fg2 : Theme.fg3)
                            .lineLimit(1)
                    }
                }
            }

            // Y-axis: 6 four-hour rows (0–4, 4–8, 8–12, 12–16, 16–20, 20–24) × 30 day columns.
            VStack(spacing: 1.5) {
                ForEach(0..<6, id: \.self) { slot in
                    let startHour = slot * 4
                    let hourLabel: String = {
                        switch slot {
                        case 0: return "0"
                        case 2: return "8"
                        case 4: return "16"
                        case 5: return "20"
                        default: return ""
                        }
                    }()
                    HStack(spacing: 5) {
                        Text(hourLabel)
                            .font(.system(size: 9))
                            .monospacedDigit()
                            .foregroundStyle(Theme.fg3.opacity(0.75))
                            .frame(width: 18, alignment: .trailing)

                        HStack(spacing: 1.5) {
                            ForEach(Array(days.enumerated()), id: \.offset) { dayIdx, day in
                                let cell = mergedBuckets[dayIdx][slot]
                                let count = cell.count ?? 0
                                let selected = selectedCell?.dayIndex == dayIdx && selectedCell?.hour == startHour
                                let dateHeading = shortMonthDay(day.date)
                                RoundedRectangle(cornerRadius: 1.5, style: .continuous)
                                    .fill(heatColor(level: heatLevel(count: count, maxHour: maxBucket)))
                                    .overlay(
                                        RoundedRectangle(cornerRadius: 1.5, style: .continuous)
                                            .strokeBorder(selected ? Theme.fg2.opacity(0.6) : .clear, lineWidth: 1)
                                    )
                                    .frame(height: 6.5)
                                    .onTapGesture {
                                        toggleCell(dayIdx: dayIdx, hour: startHour, dateLabel: dateHeading, cell: cell)
                                    }
                                    .onLongPressGesture(minimumDuration: 0.25) {
                                        selectedCell = SelectedWakeCell(dayIndex: dayIdx, hour: startHour, dateLabel: dateHeading, cell: cell)
                                    }
                            }
                        }
                    }
                }
            }

            HStack(spacing: 3) {
                Spacer()
                Text(L10n.text("desktop.wakeups_less"))
                    .font(.system(size: 9.5))
                    .foregroundStyle(Theme.fg3.opacity(0.8))
                ForEach(0...4, id: \.self) { lvl in
                    RoundedRectangle(cornerRadius: 1.5, style: .continuous)
                        .fill(heatColor(level: lvl))
                        .frame(width: 7.5, height: 7.5)
                }
                Text(L10n.text("desktop.wakeups_more"))
                    .font(.system(size: 9.5))
                    .foregroundStyle(Theme.fg3.opacity(0.8))
            }
            .padding(.top, 2)

            if let sel = selectedCell {
                cellBreakdown(sel)
                    .padding(.top, 4)
            }
        }
    }

    @ViewBuilder
    private func cellBreakdown(_ sel: SelectedWakeCell) -> some View {
        let count = sel.cell.count ?? 0
        let endHour = sel.hour + 4
        let range = String(format: "%@, %02d:00–%02d:00", sel.dateLabel, sel.hour, endHour)
        let countText: String = {
            if count == 0 { return L10n.text("desktop.wakeups_cell_zero") }
            if count == 1 { return L10n.text("desktop.wakeups_cell_one") }
            return L10n.text("desktop.wakeups_cell_many", values: ["n": String(count)])
        }()
        let breakdown = (sel.cell.causes ?? [:])
            .filter { $0.value > 0 }
            .sorted { $0.value == $1.value ? $0.key < $1.key : $0.value > $1.value }

        VStack(alignment: .leading, spacing: 4) {
            Text("\(range) · \(countText)")
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(Theme.fg)
            ForEach(breakdown, id: \.key) { cause, n in
                HStack {
                    Text(causeLabel(cause))
                        .font(.system(size: 12))
                        .foregroundStyle(Theme.fg2)
                    Spacer()
                    Text(String(n))
                        .font(.system(size: 12, weight: .medium))
                        .monospacedDigit()
                        .foregroundStyle(Theme.fg)
                }
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .background(Theme.surface, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 1)
        )
    }

    @ViewBuilder
    private func timelineSection(_ feed: WakeupsFeed) -> some View {
        let events = feed.events ?? []
        if events.isEmpty {
            if !hasActiveThreads {
                Text(L10n.text("desktop.wakeups_none"))
                    .font(.system(size: 13))
                    .foregroundStyle(Theme.fg3)
                    .frame(maxWidth: .infinity, alignment: .center)
                    .padding(.vertical, 24)
            }
        } else {
            let months = groupByDay(events)
            VStack(alignment: .leading, spacing: 14) {
                ForEach(Array(months.enumerated()), id: \.offset) { monthIdx, month in
                    let nodes = buildDayNodes(dayIdx: monthIdx, events: month.events)
                    VStack(alignment: .leading, spacing: 0) {
                        HStack(spacing: 8) {
                            Text(month.label)
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(Theme.fg3)
                            Rectangle()
                                .fill(Theme.line.opacity(0.6))
                                .frame(height: 0.5)
                        }
                        .padding(.bottom, 8)

                        ForEach(Array(nodes.enumerated()), id: \.element.id) { idx, node in
                            timelineRow(node: node, isLast: idx + 1 == nodes.count)
                        }
                    }
                }

                if feed.hasMore == true {
                    Button {
                        Task { await loadMore() }
                    } label: {
                        Text(loadingMore ? L10n.text("desktop.ingestions_loading") : L10n.text("desktop.wakeups_load_more"))
                            .font(.system(size: 12.5, weight: .medium))
                            .foregroundStyle(Theme.fg2)
                            .frame(maxWidth: .infinity)
                            .padding(.vertical, 8)
                    }
                    .buttonStyle(.plain)
                    .disabled(loadingMore)
                }
            }
        }
    }

    @ViewBuilder
    private func timelineRow(node: TimelineNode, isLast: Bool) -> some View {
        HStack(alignment: .top, spacing: 8) {
            VStack(spacing: 0) {
                Circle()
                    .fill(Theme.fg3.opacity(0.5))
                    .frame(width: 4.5, height: 4.5)
                    .padding(.top, 6)
                if !isLast {
                    Rectangle()
                        .fill(Theme.line.opacity(0.6))
                        .frame(width: 1)
                        .frame(maxHeight: .infinity)
                        .padding(.top, 4)
                }
            }
            .frame(width: 10)

            VStack(alignment: .leading, spacing: 5) {
                switch node {
                case .highlight(let ev):
                    highlightBody(ev)
                case .aggregate(let key, let kind, let rows):
                    aggregateBody(key: key, kind: kind, rows: rows)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.bottom, isLast ? 4 : 20)
        }
    }

    @ViewBuilder
    private func highlightBody(_ ev: WakeRecord) -> some View {
        let primaryThread = ev.threads?.first

        HStack(alignment: .top, spacing: 8) {
            Text(ev.summary)
                .font(.system(size: 13, weight: .regular))
                .foregroundStyle(Theme.fg.opacity(0.85))
                .frame(maxWidth: .infinity, alignment: .leading)
            Text(formatShortDate(ev.at))
                .font(.system(size: 11))
                .foregroundStyle(Theme.fg3.opacity(0.75))
                .padding(.top, 1)
        }

        if let tr = primaryThread {
            Button { openThread(tr.number) } label: {
                Text((tr.title ?? "").isEmpty ? tr.ref : "\(tr.ref) · \(tr.title ?? "")")
                    .font(.system(size: 11.5, weight: .regular))
                    .foregroundStyle(Theme.fg3)
                    .lineLimit(1)
                    .truncationMode(.tail)
            }
            .buttonStyle(.plain)
        }

        if let detail = ev.detail, !detail.isEmpty {
            Text(detail)
                .font(.system(size: 11.5))
                .foregroundStyle(Theme.fg3.opacity(0.85))
        }

        if let extra = ev.threads?.dropFirst(), !extra.isEmpty {
            HStack(spacing: 10) {
                ForEach(Array(extra), id: \.ref) { tr in
                    Button { openThread(tr.number) } label: {
                        Text(tr.ref)
                            .font(.system(size: 11, weight: .regular))
                            .foregroundStyle(Theme.fg3.opacity(0.8))
                            .underline()
                    }
                    .buttonStyle(.plain)
                }
            }
        }
    }

    /// FEN-1385: one aggregated group. Groups start expanded; each row leads
    /// with its thread numbers, then the summary, with the time on the right.
    @ViewBuilder
    private func aggregateBody(key: String, kind: RoutineGroupKind, rows: [AggregateRow]) -> some View {
        if rows.count == 1, let row = rows.first {
            // A lone entry needs no group heading: it is the row itself.
            aggregateRow(row, standalone: true)
        } else {
            // The heading counts threads, not entries; an entry that names no thread counts as one.
            let count = rows.reduce(0) { $0 + max($1.threads.count, 1) }
            let expanded = !collapsedGroups.contains(key)
            let headline: String = {
                switch kind {
                case .accepted: return L10n.text("desktop.wakeups_agg_accepted", values: ["n": String(count)])
                case .filed: return L10n.text("desktop.wakeups_agg_filed", values: ["n": String(count)])
                case .updated: return L10n.text("desktop.wakeups_agg_updated", values: ["n": String(count)])
                }
            }()

            Button {
                withAnimation(reduceMotion ? nil : .easeInOut(duration: 0.18)) {
                    if expanded { collapsedGroups.insert(key) } else { collapsedGroups.remove(key) }
                }
            } label: {
                HStack(spacing: 6) {
                    Text(headline)
                        .font(.system(size: 13, weight: .regular))
                        .foregroundStyle(Theme.fg.opacity(0.8))
                        .frame(maxWidth: .infinity, alignment: .leading)
                    if let first = rows.first {
                        Text(formatShortDate(first.ev.at))
                            .font(.system(size: 11))
                            .foregroundStyle(Theme.fg3.opacity(0.75))
                    }
                    Image(systemName: "chevron.right")
                        .font(.system(size: 9.5, weight: .regular))
                        .foregroundStyle(Theme.fg3.opacity(0.75))
                        .rotationEffect(.degrees(expanded ? 90 : 0))
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if expanded {
                VStack(alignment: .leading, spacing: 6) {
                    ForEach(rows) { row in
                        aggregateRow(row, standalone: false)
                    }
                }
                .padding(.top, 2)
                .transition(reduceMotion ? .opacity : .opacity.combined(with: .move(edge: .top)))
            } else {
                // Collapsed: a compact line of the group's thread numbers (up to 5).
                let refs = Array(rows.flatMap(\.threads).prefix(5))
                if !refs.isEmpty {
                    HStack(spacing: 10) {
                        ForEach(refs, id: \.ref) { tr in
                            Button { openThread(tr.number) } label: {
                                Text(tr.ref)
                                    .font(.system(size: 11, weight: .regular))
                                    .foregroundStyle(Theme.fg3)
                                    .underline()
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }
            }
        }
    }

    /// One entry of a group. `standalone` is an entry shown without a group
    /// heading, in the heading's text style.
    @ViewBuilder
    private func aggregateRow(_ row: AggregateRow, standalone: Bool) -> some View {
        HStack(alignment: .top, spacing: 8) {
            if !row.threads.isEmpty {
                // Several thread numbers stack so the summary keeps its width on a phone.
                VStack(alignment: .leading, spacing: 2) {
                    ForEach(row.threads, id: \.ref) { tr in
                        Button { openThread(tr.number) } label: {
                            Text(tr.ref)
                                .font(.system(size: 11.5, weight: .medium))
                                .foregroundStyle(Theme.fg2)
                                .lineLimit(1)
                                .fixedSize()
                        }
                        .buttonStyle(.plain)
                    }
                }
                .padding(.top, standalone ? 1.5 : 0.5)
            }
            Text(wakeSummaryWithoutLeadingRefs(row.ev.summary, refs: row.threads.map(\.ref)))
                .font(.system(size: standalone ? 13 : 12))
                .foregroundStyle(standalone ? Theme.fg.opacity(0.8) : Theme.fg2)
                .frame(maxWidth: .infinity, alignment: .leading)
            Text(formatShortDate(row.ev.at))
                .font(.system(size: 11))
                .foregroundStyle(standalone ? Theme.fg3.opacity(0.75) : Theme.fg3)
                .padding(.top, standalone ? 1 : 0)
        }
    }

    private func classifyRecord(_ ev: WakeRecord) -> RoutineGroupKind? {
        if ev.highlight == true || !(ev.detail ?? "").isEmpty { return nil }
        switch ev.kind {
        case "accepted": return .accepted
        case "filed": return .filed
        case "update": return .updated
        default: return nil
        }
    }

    /// One local day's timeline nodes from its events, newest first.
    ///
    /// FEN-1385: within a day a thread appears once across the Filed, Accepted
    /// and Updated groups. Its newest entry decides the group and the summary;
    /// older entries lose that thread, and an entry left with no thread of its
    /// own is dropped.
    private func buildDayNodes(dayIdx: Int, events: [WakeRecord]) -> [TimelineNode] {
        var accepted: [AggregateRow] = []
        var filed: [AggregateRow] = []
        var updated: [AggregateRow] = []
        var highlights: [WakeRecord] = []
        var seen: Set<String> = []
        for ev in events {
            guard let kind = classifyRecord(ev) else {
                highlights.append(ev)
                continue
            }
            let all = ev.threads ?? []
            let threads = all.filter { seen.insert($0.ref).inserted }
            if threads.isEmpty && !all.isEmpty { continue }
            let row = AggregateRow(ev: ev, threads: threads)
            switch kind {
            case .accepted: accepted.append(row)
            case .filed: filed.append(row)
            case .updated: updated.append(row)
            }
        }
        var nodes: [TimelineNode] = []
        if !filed.isEmpty { nodes.append(.aggregate(key: "m\(dayIdx)-filed", kind: .filed, rows: filed)) }
        for ev in highlights { nodes.append(.highlight(ev)) }
        if !accepted.isEmpty { nodes.append(.aggregate(key: "m\(dayIdx)-accepted", kind: .accepted, rows: accepted)) }
        if !updated.isEmpty { nodes.append(.aggregate(key: "m\(dayIdx)-updated", kind: .updated, rows: updated)) }
        return nodes
    }

    private var skeletonView: some View {
        VStack(alignment: .leading, spacing: 10) {
            RoundedRectangle(cornerRadius: 4).fill(Theme.surface2).frame(width: 150, height: 11)
            RoundedRectangle(cornerRadius: 6).fill(Theme.surface2).frame(height: 76)
            ForEach(0..<4, id: \.self) { _ in
                VStack(alignment: .leading, spacing: 5) {
                    RoundedRectangle(cornerRadius: 4).fill(Theme.surface2).frame(width: 210, height: 12)
                    RoundedRectangle(cornerRadius: 4).fill(Theme.surface2).frame(width: 120, height: 10)
                }
                .padding(.vertical, 5)
            }
        }
    }

    private func toggleCell(dayIdx: Int, hour: Int, dateLabel: String, cell: WakeHeatmapHour) {
        if selectedCell?.dayIndex == dayIdx && selectedCell?.hour == hour {
            selectedCell = nil
        } else {
            selectedCell = SelectedWakeCell(dayIndex: dayIdx, hour: hour, dateLabel: dateLabel, cell: cell)
        }
    }

    private func heatLevel(count: Int, maxHour: Int) -> Int {
        if count <= 0 { return 0 }
        let ratio = Double(count) / Double(max(maxHour, 1))
        if ratio <= 0.25 { return 1 }
        if ratio <= 0.50 { return 2 }
        if ratio <= 0.75 { return 3 }
        return 4
    }

    private func heatmapLast24hTotal(_ days: [WakeHeatmapDay]) -> Int {
        let currentHour = Calendar.current.component(.hour, from: Date())
        var sum = 0
        if let today = days.last {
            for h in 0...min(currentHour, 23) where h < today.hours.count {
                sum += today.hours[h].count ?? 0
            }
        }
        if days.count >= 2 && currentHour < 23 {
            let yesterday = days[days.count - 2]
            for h in (currentHour + 1)..<24 where h < yesterday.hours.count {
                sum += yesterday.hours[h].count ?? 0
            }
        }
        return sum
    }

    private func heatColor(level: Int) -> Color {
        // Single amber-orange hue with rising opacity for low levels (receding into
        // the background), then full-strength amber and deepest burnt amber for the
        // highest wake counts.
        let dark = colorScheme == .dark
        let mid = dark
            ? Color(red: 0xD6 / 255.0, green: 0x79 / 255.0, blue: 0x16 / 255.0)
            : Color(red: 0xE6 / 255.0, green: 0x84 / 255.0, blue: 0x1A / 255.0)
        let deep = dark
            ? Color(red: 0x9C / 255.0, green: 0x46 / 255.0, blue: 0x0B / 255.0)
            : Color(red: 0xA8 / 255.0, green: 0x4A / 255.0, blue: 0x08 / 255.0)
        switch (level, dark) {
        case (0, true): return Theme.fg.opacity(0.05)
        case (1, true): return mid.opacity(0.30)
        case (2, true): return mid.opacity(0.50)
        case (3, true): return mid
        case (_, true): return deep
        case (0, false): return Theme.fg.opacity(0.05)
        case (1, false): return mid.opacity(0.28)
        case (2, false): return mid.opacity(0.50)
        case (3, false): return mid
        case (_, false): return deep
        }
    }

    private func causeLabel(_ cause: String) -> String {
        switch cause {
        case "person": return L10n.text("desktop.wakeup_cause_person")
        case "thread": return L10n.text("desktop.wakeup_cause_thread")
        case "monitor": return L10n.text("desktop.wakeup_cause_monitor")
        case "external": return L10n.text("desktop.wakeup_cause_external")
        case "work_session": return L10n.text("desktop.wakeup_cause_work_session")
        default: return L10n.text("desktop.wakeup_cause_scheduled")
        }
    }

    private func parseDay(_ ymd: String) -> Date? {
        let f = DateFormatter()
        f.dateFormat = "yyyy-MM-dd"
        f.locale = Locale(identifier: "en_US_POSIX")
        return f.date(from: ymd)
    }

    private func isTodayDate(_ ymd: String) -> Bool {
        guard let d = parseDay(ymd) else { return false }
        return Calendar.current.isDateInToday(d)
    }

    private func monthDayFormatter(language: String = L10n.language) -> DateFormatter {
        let f = DateFormatter()
        f.locale = Locale(identifier: language)
        f.setLocalizedDateFormatFromTemplate("MMMd")
        return f
    }

    /// FEN-1135: day headings for the Activities timeline in the user's time zone, matching
    /// Desktop: "Mon Dec 7" in English or localized month-day + weekday in zh-CN; other years
    /// add the year ("Mon Dec 7, 2025"). English uses a fixed format so iOS doesn't add Apple's comma.
    private func dayHeadingFormatter(withYear: Bool, language: String = L10n.language) -> DateFormatter {
        let f = DateFormatter()
        f.timeZone = .current
        if language == "zh-CN" {
            f.locale = Locale(identifier: language)
            f.setLocalizedDateFormatFromTemplate(withYear ? "EEEMMMdyyyy" : "EEEMMMd")
        } else {
            f.locale = Locale(identifier: "en_US_POSIX")
            f.dateFormat = withYear ? "EEE MMM d, yyyy" : "EEE MMM d"
        }
        return f
    }

    private func shortMonthDay(_ ymd: String) -> String {
        guard let d = parseDay(ymd) else { return ymd }
        return monthDayFormatter().string(from: d)
    }

    private func parseRFC3339(_ raw: String) -> Date? {
        let f1 = ISO8601DateFormatter()
        f1.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let d = f1.date(from: raw) { return d }
        let f2 = ISO8601DateFormatter()
        f2.formatOptions = [.withInternetDateTime]
        return f2.date(from: raw)
    }

    private func groupByDay(_ events: [WakeRecord]) -> [(label: String, events: [WakeRecord])] {
        var groups: [(label: String, events: [WakeRecord])] = []
        let thisYear = dayHeadingFormatter(withYear: false)
        let otherYear = dayHeadingFormatter(withYear: true)
        let calendar = Calendar.current
        let now = Date()
        for ev in events {
            let label = parseRFC3339(ev.at).map { d in
                calendar.isDate(d, equalTo: now, toGranularity: .year) ? thisYear.string(from: d) : otherYear.string(from: d)
            } ?? ""
            if let last = groups.last, last.label == label {
                groups[groups.count - 1].events.append(ev)
            } else {
                groups.append((label: label, events: [ev]))
            }
        }
        return groups
    }

    private func mergeHourRange(_ hours: [WakeHeatmapHour], start: Int, end: Int) -> WakeHeatmapHour {
        var total = 0
        var causes: [String: Int] = [:]
        for h in start..<end where h < hours.count {
            let item = hours[h]
            total += item.count ?? 0
            for (k, v) in item.causes ?? [:] {
                causes[k, default: 0] += v
            }
        }
        return WakeHeatmapHour(count: total, causes: causes.isEmpty ? nil : causes)
    }

    private func formatShortDate(_ raw: String) -> String {
        guard let d = parseRFC3339(raw) else { return "" }
        let secs = Int(Date().timeIntervalSince(d))
        if secs < 60 {
            return L10n.text("desktop.ago_now")
        }
        if secs < 3600 {
            return L10n.text("desktop.ago_minutes", values: ["n": String(secs / 60)])
        }
        if secs < 48 * 3600 {
            return L10n.text("desktop.ago_hours", values: ["n": String(secs / 3600)])
        }
        if secs < 14 * 86400 {
            return L10n.text("desktop.ago_days", values: ["n": String(secs / 86400)])
        }
        return monthDayFormatter().string(from: d)
    }
}
