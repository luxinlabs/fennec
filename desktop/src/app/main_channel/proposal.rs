//! FEN-441: the owner agent's proposals in the channel: a trigger to add,
//! change or retire (a watcher, in code), a thread to file (FEN-451), the
//! week's agenda or an alignment of it (FEN-471). The person approves or
//! rejects it with one click; #494: a trigger started without asking only
//! says so.
//!
//! FEN-477 (#727): a proposal is a plain agent message, not a card: its
//! title in bold, the agent's why (a thread proposal adds the lines it comes
//! from), and its buttons in the bubble where a reply's Mark done goes:
//! Approve is Mark done's button, Reject / Keep / Ignore the quiet one. No
//! head naming the kind, no frame, no icon. Decided, the buttons give way to
//! one label at the bottom right, like "✓ Done": "✓ Approved", a muted
//! "Rejected" / "Ignored" / "Changed" / "Stopped". A trigger is stopped from
//! its detail page in the Triggers tab, never from the channel (#588).
//! #713: the labels are the app's, in the app's language; only what the
//! agent wrote keeps its own. New interactions follow this: a message with
//! buttons in it, not a new kind of card.
//!
//! A decision shows at once (the board's answer replaces it); a failed
//! write puts the buttons back.
use super::*;

impl FennecWindow {
    /// The proposal's text as the message's Markdown: its title in bold,
    /// the agent's why, and for a thread proposal the lines it comes from
    /// (one short line each; the whole text is in the thread it names).
    pub(super) fn proposal_text(&self, key: &str, m: &board::MainMessage, p: &board::WatcherProposal) -> String {
        if p.action == "logic" {
            return m.body.trim().to_owned();
        }
        let demand = p.demand.as_ref().filter(|_| p.action == "request");
        let title = proposal_title_in(p, crate::i18n::language());
        let mut text = if title.is_empty() { String::new() } else { format!("**{title}**\n\n") };
        text.push_str(m.body.trim());
        if let Some(d) = demand {
            let lines: Vec<String> = d
                .evidence
                .iter()
                .take(3)
                .map(|e| format!("- {} {}", reference(&e.reference, key), short(&e.text, 60)))
                .collect();
            if !lines.is_empty() {
                text.push_str("\n\n");
                text.push_str(&lines.join("\n"));
            }
        }
        text
    }

    /// The buttons a pending proposal carries, or the one label a decided
    /// (or stopped) one ends in; nothing for a trigger that just started.
    pub(super) fn proposal_actions(
        &self,
        project: &str,
        key: &str,
        id: u64,
        p: &board::WatcherProposal,
        window: &mut Window,
        cx: &Context<Self>,
    ) -> Vec<AnyElement> {
        if p.action == "logic" { return vec![]; }
        if p.action == "create" && matches!(p.state.as_str(), "started" | "stopped") {
            if p.state != "stopped" {
                return vec![];
            }
            return vec![div()
                .debug_selector(move || format!("proposal-state-{id}"))
                .child(self.state_badge(false, t("ingestion_stopped"), None, 12.0))
                .into_any_element()];
        }
        self.proposal_footer(project, key, id, p, window, cx)
    }

    fn proposal_footer(&self, project: &str, key: &str, id: u64, p: &board::WatcherProposal, window: &mut Window, cx: &Context<Self>) -> Vec<AnyElement> {
        let retire = p.action == "retire";
        let decision = p.action == "decision";
        let action_decision = decision && p.decision.as_ref().is_some_and(|d| d.is_action());
        if p.state == "pending" {
            // FEN-545 / FEN-571: a decision about a thread reads "Approve / Disagree"
            // by default, or "I did it / Not now" when asking the person to do an action.
            let (yes, no) = if retire {
                ("watcher_retire", "watcher_keep")
            } else if action_decision {
                ("decision_action_done", "decision_action_later")
            } else if decision {
                ("decision_approve", "decision_decline")
            } else {
                ("watcher_approve", "watcher_reject")
            };
            let mut out = Vec::new();
            if let Some(err) = self.main.proposal_errors.get(&(project.to_owned(), id)) {
                out.push(
                    div()
                        .debug_selector(move || format!("proposal-error-{id}"))
                        .flex_1()
                        .min_w_0()
                        .self_center()
                        .text_size(px(12.0))
                        .text_color(c("f_muted"))
                        .child(err.clone())
                        .into_any_element(),
                );
            }
            // FEN-477 (#689): Approve is Mark done's button (`message_button`),
            // not a filled one; #723: Reject (Keep on a retire card) is the
            // quiet one, like an agenda card's Ignore.
            let reject = {
                let project = project.to_owned();
                let forget = SharedString::from(format!("proposal-reject-{id}"));
                crate::app::mark_done::quiet_message_button(forget.clone(), t(no), window)
                    .debug_selector(move || format!("proposal-reject-{id}"))
                    .on_click(cx.listener(move |this, _, window, cx| {
                        cx.stop_propagation();
                        crate::app::hover_fade::forget(&forget);
                        this.decide_proposal(project.clone(), id, "reject", window, cx);
                    }))
            };
            let approve = {
                let project = project.to_owned();
                let forget = SharedString::from(format!("proposal-approve-{id}"));
                crate::app::mark_done::message_button(forget.clone(), Some("check"), t(yes), window)
                    .debug_selector(move || format!("proposal-approve-{id}"))
                    .on_click(cx.listener(move |this, _, window, cx| {
                        cx.stop_propagation();
                        crate::app::hover_fade::forget(&forget);
                        this.decide_proposal(project.clone(), id, "approve", window, cx);
                    }))
            };
            out.push(reject.into_any_element());
            out.push(approve.into_any_element());
            return out;
        }
        // FEN-456 (#598): decided, the card ends in the Done label of review
        // replies and nothing else: "✓ Approved" (with the thread a thread
        // proposal filed), a quiet "Rejected" without the check.
        // FEN-545 / FEN-571: an approved decision names the thread its answer went to
        // ("✓ Approved KEY-n" for approve, "✓ Done KEY-n" for action).
        let (mark, label, filed) = match p.state.as_str() {
            "approved" if action_decision => (true, "resolved", decision_ref(p, key)),
            "rejected" if action_decision => (false, "decision_action_deferred", None),
            "closed" if action_decision => (false, "decision_action_closed", None),
            "approved" if decision => (true, "proposal_approved", decision_ref(p, key)),
            "rejected" if decision => (false, "decision_declined", None),
            "closed" if decision => (false, "decision_closed", None),
            "closed" => (false, "decision_action_closed", None),
            "approved" | "auto" => (true, "proposal_approved", (p.action == "request").then(|| demand_ref(p, key)).flatten()),
            "rejected" => (false, "proposal_rejected", None),
            _ => (false, "watcher_superseded", None),
        };
        vec![div()
            .debug_selector(move || format!("proposal-state-{id}"))
            .child(self.state_badge(mark, t(label), filed, 12.0))
            .into_any_element()]
    }

    /// FEN-585: keeps optimistic/confirmed proposal states intact across
    /// concurrent or stale channel refreshes, and clears error hints once the
    /// server confirms a non-pending state (approved, superseded, closed, …).
    pub(super) fn reconcile_proposals(&mut self, project: &str, channel: &mut board::MainChannel) {
        for m in channel.messages.iter_mut() {
            let Some(p) = m.proposal.as_mut() else { continue };
            let key = (project.to_owned(), m.id);
            if p.state == "pending" {
                if let Some(opt) = self.main.proposal_in_flight.get(&key) {
                    p.state = opt.clone();
                } else if let Some(confirmed) = self.main.proposal_decided.get(&key) {
                    *p = confirmed.clone();
                }
            } else {
                self.main.proposal_errors.remove(&key);
                if !self.main.proposal_in_flight.contains_key(&key) {
                    self.main.proposal_decided.remove(&key);
                }
            }
        }
    }

    /// Approves or rejects a card: it shows the decision at once; the
    /// board's answer replaces the card. On failure it checks whether the
    /// server already moved the card (e.g. superseded or closed); otherwise
    /// it restores the buttons with a short localized hint instead of
    /// silently rolling back.
    pub(in crate::app) fn decide_proposal(&mut self, project: String, id: u64, decision: &'static str, window: &mut Window, cx: &mut Context<Self>) {
        let Some(scope) = self.board_scope.clone() else { return };
        let key = (project.clone(), id);
        if self.main.proposal_in_flight.contains_key(&key) {
            return;
        }
        // "stop" (a started notice) is the detail page's path since FEN-456,
        // through the same board call.
        let state = match decision {
            "approve" => "approved",
            "stop" => "stopped",
            "ignore" => "ignored",
            _ => "rejected",
        };
        let Some(before) = self.set_proposal_state(&project, id, state) else { return };
        self.main.proposal_errors.remove(&key);
        self.main.proposal_in_flight.insert(key.clone(), state.to_owned());
        cx.notify();
        let me = self.author();
        let response_scope = scope.clone();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let posting = project.clone();
            let answer = cx
                .background_spawn(async move {
                    match scope.run(|| board::decide_proposal(&posting, id, decision, &me, "")) {
                        Ok(m) => Ok(m),
                        Err(e) => {
                            let refreshed = scope
                                .run(|| board::main_page(&posting, 0, board::MAIN_PAGE))
                                .ok()
                                .and_then(|ch| ch.messages.into_iter().find(|m| m.id == id))
                                .and_then(|m| m.proposal)
                                .filter(|p| p.state != "pending");
                            Err((e, refreshed))
                        }
                    }
                })
                .await;
            let _ = this.update_in(cx, |this, _, cx| {
                if this.board_scope.as_ref() != Some(&response_scope) {
                    return;
                }
                this.main.proposal_in_flight.remove(&key);
                match answer {
                    Ok(m) => {
                        this.main.proposal_errors.remove(&key);
                        if let Some(p) = m.proposal.clone() {
                            if p.state != "pending" {
                                this.main.proposal_decided.insert(key.clone(), p.clone());
                            }
                            if let Some(card) = this.main_message_mut(&project, id) {
                                card.proposal = Some(p);
                            }
                        }
                    }
                    Err((e, refreshed)) => {
                        tracing::warn!("watcher proposal {id}: {decision} failed: {e:#}");
                        if let Some(server_proposal) = refreshed {
                            this.main.proposal_errors.remove(&key);
                            this.main.proposal_decided.insert(key.clone(), server_proposal.clone());
                            if let Some(card) = this.main_message_mut(&project, id) {
                                card.proposal = Some(server_proposal);
                            }
                        } else if let Some(card) = this.main_message_mut(&project, id) {
                            let still_optimistic = card
                                .proposal
                                .as_ref()
                                .is_some_and(|p| p.state == state);
                            if still_optimistic {
                                card.proposal = Some(before);
                                this.main.proposal_errors.insert(key.clone(), t("proposal_failed"));
                            }
                        }
                    }
                }
                cx.notify();
            });
        }));
    }

    /// Sets an undecided card's state where the channel is kept; the card
    /// as it was.
    fn set_proposal_state(&mut self, project: &str, id: u64, state: &str) -> Option<board::WatcherProposal> {
        let p = self.main_message_mut(project, id)?.proposal.as_mut()?;
        if p.state != "pending" && p.state != "started" {
            return None;
        }
        let before = p.clone();
        p.state = state.to_owned();
        Some(before)
    }

    pub(super) fn main_message_mut(&mut self, project: &str, id: u64) -> Option<&mut board::MainMessage> {
        let channel = if self.main.project.as_deref() == Some(project) {
            &mut self.main.channel
        } else {
            &mut self.main.kept.get_mut(project)?.channel
        };
        channel.messages.iter_mut().find(|m| m.id == id)
    }
}

/// Localized heading for a proposal card: built-in routines map by stable id
/// to the app language (never showing raw id or English fallback), while
/// custom routines, roadmap cards, and thread proposals keep their own title.
fn proposal_title_in(p: &board::WatcherProposal, language: &str) -> String {
    if p.action == "request" {
        if let Some(d) = p.demand.as_ref() {
            return d.title.trim().to_owned();
        }
    }
    if matches!(p.action.as_str(), "create" | "update" | "retire") {
        if let Some(title) = builtin_title_in(&p.watcher.name, language) {
            return title;
        }
    }
    p.watcher.title.trim().to_owned()
}

fn builtin_title_in(name: &str, language: &str) -> Option<String> {
    let key = match name {
        "board-patrol" => "ingestion_title_board_patrol",
        "demand-review" => "ingestion_title_demand_review",
        "work-progress" | "work_progress" | "agenda" => "ingestion_title_work_progress",
        _ => return None,
    };
    Some(crate::i18n::text_in(key, language))
}

/// FEN-451: the thread an approved thread proposal filed, for its label.
fn demand_ref(p: &board::WatcherProposal, key: &str) -> Option<String> {
    p.demand.as_ref().map(|d| d.thread).filter(|n| *n > 0).map(|n| reference(&n.to_string(), key))
}

/// FEN-545: the thread an approved decision answered, for its label.
fn decision_ref(p: &board::WatcherProposal, key: &str) -> Option<String> {
    let d = p.decision.as_ref()?;
    if !d.reference.is_empty() {
        return Some(d.reference.clone());
    }
    (d.number > 0).then(|| reference(&d.number.to_string(), key))
}

/// `text` on one line, at most `max` characters, ending in "…" when cut.
fn short(text: &str, max: usize) -> String {
    let line = text.split_whitespace().collect::<Vec<_>>().join(" ");
    if line.chars().count() <= max {
        return line;
    }
    let cut: String = line.chars().take(max - 1).collect();
    format!("{}…", cut.trim_end())
}

fn reference(r: &str, key: &str) -> String {
    let r = r.trim();
    if !key.is_empty() && r.chars().all(|c| c.is_ascii_digit()) { format!("{key}-{r}") } else { r.to_owned() }
}

#[cfg(test)]
mod tests {
    use super::{proposal_title_in, reference, short};

    /// FEN-595: built-in routine proposal cards map by stable id to the app
    /// language (never showing raw id or legacy English title), while custom
    /// routines, roadmap cards, and thread proposals keep their own title.
    #[test]
    fn builtin_routine_proposal_titles_localize_in_both_languages() {
        let han = |s: &str| s.chars().any(|ch| ('\u{4E00}'..='\u{9FFF}').contains(&ch));
        let builtins = [
            ("board-patrol", "board_patrol", "Board patrol"),
            ("demand-review", "demand_review", "Demand review"),
            ("work-progress", "work_progress", "Work progress"),
            ("agenda", "work_progress", "Work progress"),
        ];
        for action in ["update", "create", "retire"] {
            for (name, key, legacy_title) in builtins {
                for stored_title in [legacy_title, ""] {
                    let p = crate::board::WatcherProposal {
                        action: action.into(),
                        state: "approved".into(),
                        watcher: crate::board::Watcher { name: name.into(), title: stored_title.into(), ..Default::default() },
                        ..Default::default()
                    };
                    let en = proposal_title_in(&p, "en-US");
                    let zh = proposal_title_in(&p, "zh-CN");
                    assert_eq!(en, crate::i18n::text_in(&format!("ingestion_title_{key}"), "en-US"), "{action}/{name}");
                    assert_eq!(zh, crate::i18n::text_in(&format!("ingestion_title_{key}"), "zh-CN"), "{action}/{name}");
                    assert!(!han(&en) && en != name && en != "Board patrol", "{action}/{name}: {en}");
                    assert!(han(&zh) && zh != name && zh != "Board patrol", "{action}/{name}: {zh}");
                }
            }
        }

        // Custom user/project routines keep their original title in both languages.
        let custom = crate::board::WatcherProposal {
            action: "update".into(),
            state: "pending".into(),
            watcher: crate::board::Watcher { name: "ci-main-standing-fix".into(), title: "Keep CI green".into(), ..Default::default() },
            ..Default::default()
        };
        assert_eq!(proposal_title_in(&custom, "en-US"), "Keep CI green");
        assert_eq!(proposal_title_in(&custom, "zh-CN"), "Keep CI green");

        // Demand request cards keep their own titles.
        let demand_card = crate::board::WatcherProposal {
            action: "request".into(),
            state: "pending".into(),
            watcher: crate::board::Watcher { name: "demand-review".into(), title: "Add dark mode".into(), ..Default::default() },
            demand: Some(crate::board::DemandIdea { title: "Add dark mode".into(), ..Default::default() }),
            ..Default::default()
        };
        assert_eq!(proposal_title_in(&demand_card, "en-US"), "Add dark mode");
        assert_eq!(proposal_title_in(&demand_card, "zh-CN"), "Add dark mode");
    }

    /// FEN-477 (#713): every word a card draws itself comes from the app's
    /// catalog, in both languages, so an English app shows "Approved" under
    /// a Chinese card and a Chinese app its Chinese label.
    #[test]
    fn card_labels_are_the_apps_in_both_languages() {
        let keys = [
            "watcher_retire", "watcher_keep", "watcher_approve", "watcher_reject", "proposal_approved",
            "proposal_rejected", "proposal_failed", "watcher_superseded", "ingestion_stopped", "resolve", "resolved",
            "decision_approve", "decision_decline", "decision_declined", "decision_closed",
            "decision_action_done", "decision_action_later", "decision_action_deferred", "decision_action_closed",
        ];
        let han = |s: &str| s.chars().any(|ch| ('\u{4E00}'..='\u{9FFF}').contains(&ch));
        for key in keys {
            let (en, zh) = (crate::i18n::text_in(key, "en-US"), crate::i18n::text_in(key, "zh-CN"));
            assert!(en != key && !han(&en), "{key}: {en}");
            assert!(han(&zh), "{key}: {zh}");
        }
    }

    #[test]
    fn evidence_lines_are_short() {
        assert_eq!(short("one\n two", 60), "one two");
        assert_eq!(short("abcdefghij", 5), "abcd…");
    }

    #[test]
    fn thread_numbers_get_the_project_key() {
        assert_eq!(reference("257", "FEN"), "FEN-257");
        assert_eq!(reference("FEN-257", "FEN"), "FEN-257");
        assert_eq!(reference("12", ""), "12");
    }

    use crate::app::request_attachments::main_draft;
    use crate::app::{FennecWindow, Route};
    use crate::board::{test_board, MainChannel, Project};
    use gpui::{px, size, Entity, TestAppContext, VisualTestContext};
    use serde_json::json;

    fn proposal_msg(id: u64, state: &str, name: &str, title: &str) -> serde_json::Value {
        json!({
            "id": id,
            "author": "owner",
            "agent": true,
            "at": "2026-12-02T09:03:16Z",
            "body": "Fix schedule timestamp to 12-03 01:30 (UTC+8).",
            "proposal": {
                "action": "update",
                "state": state,
                "watcher": {"name": name, "title": title}
            }
        })
    }

    fn proposal_window<'a>(project: &str, messages: Vec<serde_json::Value>, cx: &'a mut TestAppContext) -> (Entity<FennecWindow>, &'a mut VisualTestContext) {
        cx.update(gpui_base::init);
        let project_id = project.to_owned();
        let (app, cx) = cx.add_window_view(move |window, cx| {
            let (_, receive) = async_channel::unbounded();
            let mut app = FennecWindow::build(receive, window, cx, false);
            app.projects = vec![Project { id: project_id.clone(), name: "MacOS".into(), key: "MAC".into(), ..Default::default() }];
            app.route = Some(Route::Project(project_id.clone()));
            app.main.switch_channel(main_draft(&project_id), window, cx);
            app.main.project = Some(project_id.clone());
            app.main.polling = Some(project_id.clone());
            let next = messages.iter().filter_map(|m| m["id"].as_u64()).max().unwrap_or(0) + 1;
            let channel: MainChannel = serde_json::from_value(json!({"messages": messages, "handled": 1, "next": next})).unwrap();
            app.show_main(channel, false, cx);
            app
        });
        cx.simulate_resize(size(px(1200.0), px(800.0)));
        cx.run_until_parked();
        (app, cx)
    }

    #[gpui::test]
    fn proposal_approve_succeeds_and_stays_approved_across_refresh(cx: &mut TestAppContext) {
        let project = "fen585-approve-ok";
        let (app, cx) = proposal_window(project, vec![proposal_msg(153, "pending", "mac-14-recheck", "Recheck macbook-m1")], cx);
        assert!(cx.debug_bounds("proposal-approve-153").is_some());
        assert!(cx.debug_bounds("proposal-state-153").is_none());

        test_board::set(
            &format!("/v1/projects/{project}/main/forms/153"),
            proposal_msg(153, "approved", "mac-14-recheck", "Recheck macbook-m1"),
        );
        cx.update(|window, cx| app.update(cx, |app, cx| app.decide_proposal(project.into(), 153, "approve", window, cx)));
        cx.run_until_parked();

        assert!(cx.debug_bounds("proposal-state-153").is_some(), "approved badge stays visible");
        assert!(cx.debug_bounds("proposal-approve-153").is_none(), "buttons are gone after approval");
        assert!(cx.debug_bounds("proposal-error-153").is_none());

        // A stale full refresh still carrying "pending" must not revert the confirmed approval.
        let stale: MainChannel = serde_json::from_value(json!({
            "messages": [proposal_msg(153, "pending", "mac-14-recheck", "Recheck macbook-m1")],
            "handled": 1,
            "next": 154
        })).unwrap();
        cx.update(|_, cx| app.update(cx, |app, cx| app.show_main(stale, false, cx)));
        cx.run_until_parked();
        assert!(cx.debug_bounds("proposal-state-153").is_some(), "stale refresh cannot revert approved state");
        assert!(cx.debug_bounds("proposal-approve-153").is_none());

        // A caught-up refresh carrying "approved" keeps the badge and clears the fence.
        let fresh: MainChannel = serde_json::from_value(json!({
            "messages": [proposal_msg(153, "approved", "mac-14-recheck", "Recheck macbook-m1")],
            "handled": 1,
            "next": 154
        })).unwrap();
        cx.update(|_, cx| app.update(cx, |app, cx| app.show_main(fresh, false, cx)));
        cx.run_until_parked();
        assert!(cx.debug_bounds("proposal-state-153").is_some());
        assert!(cx.debug_bounds("proposal-approve-153").is_none());
    }

    #[gpui::test]
    fn proposal_approve_failure_shows_inline_hint_instead_of_silent_rollback(cx: &mut TestAppContext) {
        let project = "fen585-approve-fail";
        let (app, cx) = proposal_window(project, vec![proposal_msg(153, "pending", "mac-14-recheck", "Recheck macbook-m1")], cx);
        test_board::set(&format!("/v1/projects/{project}/main/forms/153"), json!({"test_error": "HTTP 500 internal database locked"}));
        test_board::set(
            &format!("/v1/projects/{project}/main/last/{}", crate::board::MAIN_PAGE),
            json!({"messages": [proposal_msg(153, "pending", "mac-14-recheck", "Recheck macbook-m1")], "handled": 1, "next": 154}),
        );

        cx.update(|window, cx| app.update(cx, |app, cx| app.decide_proposal(project.into(), 153, "approve", window, cx)));
        cx.run_until_parked();

        assert!(cx.debug_bounds("proposal-approve-153").is_some(), "buttons restored so the person can retry");
        assert!(cx.debug_bounds("proposal-error-153").is_some(), "inline failure hint is shown");
        let err_text = app.read_with(cx, |app, _| {
            app.main.proposal_errors.get(&(project.into(), 153)).cloned().unwrap_or_default()
        });
        assert!(!err_text.is_empty() && !err_text.contains("500") && !err_text.contains("database"), "hint must not leak raw error: {err_text}");

        // Retrying and succeeding clears the error hint and shows Approved.
        test_board::set(
            &format!("/v1/projects/{project}/main/forms/153"),
            proposal_msg(153, "approved", "mac-14-recheck", "Recheck macbook-m1"),
        );
        cx.update(|window, cx| app.update(cx, |app, cx| app.decide_proposal(project.into(), 153, "approve", window, cx)));
        cx.run_until_parked();
        assert!(cx.debug_bounds("proposal-state-153").is_some());
        assert!(cx.debug_bounds("proposal-error-153").is_none());
    }

    #[gpui::test]
    fn proposal_superseded_by_newer_proposal_updates_instead_of_reverting(cx: &mut TestAppContext) {
        let project = "fen585-superseded";
        let (app, cx) = proposal_window(project, vec![proposal_msg(153, "pending", "mac-14-recheck", "Recheck macbook-m1")], cx);

        // Server rejects approving #153 because #156 replaced it, and the latest channel page shows #153 as superseded.
        test_board::set(&format!("/v1/projects/{project}/main/forms/153"), json!({"test_error": "409 conflict: this proposal was already decided"}));
        test_board::set(
            &format!("/v1/projects/{project}/main/last/{}", crate::board::MAIN_PAGE),
            json!({
                "messages": [
                    proposal_msg(153, "superseded", "mac-14-recheck", "Recheck macbook-m1"),
                    proposal_msg(156, "pending", "mac-14-recheck", "Recheck macbook-m1 v2")
                ],
                "handled": 1,
                "next": 157
            }),
        );

        cx.update(|window, cx| app.update(cx, |app, cx| app.decide_proposal(project.into(), 153, "approve", window, cx)));
        cx.run_until_parked();

        assert!(cx.debug_bounds("proposal-state-153").is_some(), "card updates to superseded badge instead of reverting to buttons");
        assert!(cx.debug_bounds("proposal-approve-153").is_none());
        assert!(cx.debug_bounds("proposal-error-153").is_none());
        let state = app.read_with(cx, |app, _| {
            app.main.channel.messages.iter().find(|m| m.id == 153).and_then(|m| m.proposal.as_ref()).map(|p| p.state.clone())
        });
        assert_eq!(state.as_deref(), Some("superseded"));
    }
}
