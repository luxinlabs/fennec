//! Projects and requests, stored on the cloud computer (docs/desktop-app.md).
//! On a Mac the daemon relays `board.call`; on the cloud computer itself the
//! window runs `fennec-terminal board-call` (FENNEC_BOARD_CMD overrides it).

use anyhow::{Context as _, Result, bail};
use serde::Deserialize;
use serde_json::{Value, json};
#[cfg(not(test))]
use std::io::Write;
use std::process::Stdio;

/// Capture at the UI action, then keep every RPC in that action on its board.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Scope(pub String);

thread_local! {
    static CALL_SCOPE: std::cell::RefCell<Option<String>> = const { std::cell::RefCell::new(None) };
}

impl Scope {
    pub fn current() -> Result<Self> {
        if crate::preview::active() || !crate::control::available() || crate::core_bin::cloud() {
            return Ok(Self::default());
        }
        let value = crate::control::call("board.context", json!({}))?;
        let scope = value["scope"].as_str().context("missing board scope")?;
        if scope != "local" && (scope.len() != 64 || !scope.bytes().all(|b| b.is_ascii_hexdigit())) {
            bail!("invalid board scope");
        }
        Ok(Self(scope.to_owned()))
    }

    pub fn run<T>(&self, action: impl FnOnce() -> T) -> T {
        struct Restore(Option<String>);
        impl Drop for Restore {
            fn drop(&mut self) { CALL_SCOPE.with(|s| { s.replace(self.0.take()); }); }
        }
        let _restore = Restore(CALL_SCOPE.with(|s| s.replace(Some(self.0.clone()))));
        action()
    }
}

pub fn control_call(method: &str, mut params: Value) -> Result<Value> {
    if !crate::core_bin::cloud() {
        let scope = CALL_SCOPE.with(|s| s.borrow().clone()).context("board scope not loaded")?;
        params["scope"] = json!(scope);
    }
    crate::control::call(method, params)
}

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct Worker {
    pub agent: String,
    pub model: String,
    pub on: bool,
}

/// Workspace is the primary Fennec Desktop unit (FEN-1133). `Project` remains
/// as a compatibility alias for wire and internal callers during migration.
pub type Workspace = Project;

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct Project {
    pub icon: String,
    /// The icon for dark appearance (FEN-474); empty uses `icon`.
    pub icon_dark: String,
    pub id: String,
    pub org: String,
    pub key: String,
    pub name: String,
    pub description: String,
    pub repository: String,
    pub color: String,
    pub sync_status: String,
    /// When this Mac's board replica last synced with the cloud (RFC 3339).
    pub synced_at: String,
    pub workers: Vec<Worker>,
    /// How threads get their agent (FEN-491): "single" sends them all to
    /// `agent`; empty or "multiple" picks by what is left of each plan.
    pub dispatch: String,
    pub agent: String,
    /// The agents "multiple" picks among (#896); empty (projects from
    /// before) picks among the turned-on workers.
    pub agents: Vec<String>,
    pub open: usize,
    pub needs_you: usize,
    /// FEN-619: archived projects stay in the board with all history intact
    /// but are hidden from the active sidebar list and shown read-only.
    pub archived: bool,
}

impl Project {
    /// The project's turned-on agents, in order.
    pub fn agents_on(&self) -> Vec<String> {
        let mut out: Vec<String> = Vec::new();
        for w in self.workers.iter().filter(|w| w.on) {
            if !out.contains(&w.agent) {
                out.push(w.agent.clone());
            }
        }
        out
    }

    /// What "multiple" picks among: the chosen agents, else the turned-on
    /// ones (#896, as the board's `Project.Pool`).
    pub fn pool(&self) -> Vec<String> {
        if self.agents.is_empty() { self.agents_on() } else { self.agents.clone() }
    }

    /// The agent every thread goes to when set to one (FEN-491): `agent`,
    /// else the first turned-on one, as the board picks it.
    pub fn single_agent(&self) -> Option<String> {
        if self.dispatch != "single" {
            return None;
        }
        let on = self.agents_on();
        Some(if self.agent.is_empty() { on.first().cloned().unwrap_or_default() } else { self.agent.clone() })
    }

    pub fn display_name(&self) -> String {
        self.display_copy("starter_project_name", &self.name, crate::i18n::language())
    }

    pub fn display_description(&self) -> String {
        self.display_copy("starter_project_description", &self.description, crate::i18n::language())
    }

    /// The project every board starts with, or the one put back after the
    /// last was deleted (`starter-2`, …; FEN-231). It wears Fennec's icon.
    pub fn is_starter(&self) -> bool {
        self.id == "starter"
            || self.id.strip_prefix("starter-").is_some_and(|n| !n.is_empty() && n.bytes().all(|b| b.is_ascii_digit()))
    }

    fn display_copy(&self, key: &str, stored: &str, language: &str) -> String {
        if self.is_starter() {
            crate::i18n::default_copy(key, stored, language)
        } else {
            stored.to_owned()
        }
    }

    /// The flat fox (FEN-380) for a starter project without its own icon.
    pub fn default_icon(&self) -> Option<&'static str> {
        (self.is_starter() && self.icon.is_empty()).then_some("fennec-project.png")
    }
}

/// The project colors new projects take in turn (the mockup's).
pub const COLORS: &[&str] = &[
    "#f38d25", "#d97b6f", "#c9a23d", "#5fb08a", "#4fa3b5", "#6f8fd9", "#9a7bd1", "#8a8f98",
];

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Message {
    pub id: u64,
    pub author: String,
    pub agent: String,
    pub body: String,
    pub at: String,
    pub attachments: Vec<Attachment>,
    /// Set on a person's answer to a permission prompt (THI-197): the thread
    /// draws it as a status line instead of the body.
    pub permission: Option<PermissionAnswer>,
    /// Set on Feedback (FEN-222): the author is someone outside the project,
    /// e.g. a player on Discord. Messages with neither this nor `agent` are
    /// the project's own people, shown with an Owner badge.
    pub external: Option<External>,
    /// An agent's reply on a traced request (FEN-1028), reported as
    /// client_reply_received like the channel's replies.
    pub trace: Option<crate::telemetry::Trace>,
}

/// FEN-1028: the traced agent replies in these threads, once each.
fn report_thread_replies<'a>(requests: impl IntoIterator<Item = &'a Request>) {
    let traces: Vec<crate::telemetry::Trace> =
        requests.into_iter().flat_map(|r| r.messages.iter().filter_map(|m| m.trace.clone())).collect();
    if !traces.is_empty() {
        crate::telemetry::reply("client_reply_received", &traces);
    }
}

/// Authors the board writes itself, never a person's account (FEN-631).
const BOARD_AUTHORS: &[&str] = &["system", "agenda", "owner"];

impl Message {
    /// FEN-631: the name to show for the message's author. The board belongs
    /// to one account, so a message from neither an agent nor someone outside
    /// the project (`external`) is that account's own, whichever device sent
    /// it: it shows the account's name. Older records hold the sending Mac's
    /// login name (`$USER`) and stay as written; only the shown name changes,
    /// and without an account name the recorded one is shown.
    pub fn shown_author(&self, account: Option<&str>) -> String {
        if !self.agent.is_empty() {
            return self.agent.clone();
        }
        if let Some(e) = self.external.as_ref().filter(|e| !e.name.is_empty()) {
            return e.name.clone();
        }
        person_name(&self.author, account)
    }
}

/// FEN-631: a person's message on this account's board shows the account's
/// name; the board's own authors and an unknown account keep `author`.
pub fn person_name(author: &str, account: Option<&str>) -> String {
    match account.map(str::trim).filter(|a| !a.is_empty()) {
        Some(account) if !BOARD_AUTHORS.contains(&author) => account.to_owned(),
        _ => author.to_owned(),
    }
}

/// The author of Feedback: their name on a channel, and the setup they sent
/// it from. The board's `reply_ref` is for channel adapters, not clients.
#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct External {
    pub name: String,
    /// discord, widget, slack or x.
    pub channel: String,
    pub context: Option<FeedbackContext>,
}

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct FeedbackContext {
    pub version: String,
    pub device: String,
    pub os: String,
}

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct PermissionAnswer {
    pub allow: bool,
    /// What the agent asked to run: "Bash: rm -rf build".
    pub command: String,
    /// What to do instead, given with a denial.
    pub text: String,
}

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct Attachment {
	pub preview: Option<PreviewReference>,
    pub id: String,
    pub name: String,
    pub media_type: String,
    pub size: u64,
    pub width: u32,
    pub height: u32,
    pub thumbnail: String,
}

impl Attachment {
    pub fn is_image(&self) -> bool {
        if self.preview.is_some() && self.width == 0 { return false; }
        matches!(self.media_type.as_str(), "image/png" | "image/jpeg" | "image/webp")
            || (self.media_type.is_empty() && (self.width > 0 || !self.thumbnail.is_empty()))
    }

    pub fn display_size(&self) -> String {
        format_bytes(self.size)
    }
}

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct PreviewReference {
    pub session: String,
    pub r#ref: String,
    pub title: String,
    pub name: String,
    pub mime: String,
    pub size: u64,
}

pub fn format_bytes(bytes: u64) -> String {
    const KB: f64 = 1024.0;
    const MB: f64 = 1024.0 * 1024.0;
    if bytes < 1024 {
        format!("{bytes} B")
    } else if (bytes as f64) < MB {
        let kb = bytes as f64 / KB;
        if kb < 10.0 {
            format!("{kb:.1} KB")
        } else {
            format!("{} KB", kb.round() as u64)
        }
    } else {
        let mb = bytes as f64 / MB;
        format!("{mb:.1} MB")
    }
}

/// FEN-938: the catalog key (without `desktop.`) for a request's structured
/// `failure_code`. The board keeps English `failure` text for agents and older
/// clients; the person sees fixed, translated copy keyed by `failure_code`,
/// never the raw error text. iOS has the same mapping (`BoardFailure.key`).
pub fn failure_key(code: &str) -> &'static str {
    match code {
        "stalled" => "stalled",
        "stopped" => "failure_stopped",
        "session_ended" => "failure_session_ended",
        "could_not_start" => "failure_could_not_start",
        "unconfirmed" => "failure_unconfirmed",
        "not_submitted" => "failure_not_submitted",
        "no_agent" => "failure_no_agent",
        "images_missing" => "failure_images_missing",
        "messages_missing" => "failure_messages_missing",
        "agent_sign_in" => "failure_agent_sign_in",
        _ => "failure_other",
    }
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Request {
    pub number: u64,
    pub title: String,
    pub status: String,
    pub author: String,
    pub created: String,
    pub updated: String,
    pub running_since: String,
    pub agent: String,
    /// FEN-743: the model the thread asked for, with its agent (board
    /// Request.Model); empty for the agent's default.
    pub model: String,
    pub session: String,
    pub run_location: String,
    pub failure: String,
    pub failure_code: String,
    pub votes: u64,
    pub replies: u64,
    pub latest: Option<Message>,
    pub messages: Vec<Message>,
    pub runs: Vec<Run>,
    /// Links and backlinks to other requests of the project (THI-103); only
    /// a single-request fetch carries them.
    pub related: Vec<Related>,
    /// What the agent of an asking run is asking in its session, and the
    /// answer given to it from the thread (board.Question/Answer, THI-176).
    pub question: Option<Question>,
    pub answer: Option<Answer>,
    /// Set when the agent closed the request itself with a reason
    /// (board.Closure, FEN-220); the thread ends with it while resolved.
    pub closed: Option<Closure>,
    /// FEN-330: one line of what was asked, for the Sessions card (lists
    /// only): the person's own words, else the first message.
    pub snippet: String,
    /// FEN-545: for a needs-you request, the one line it is waiting on
    /// (lists only); the Sessions card shows it in place of `snippet`.
    pub waiting: String,
    /// FEN-330: the person's own words from the project's channel, when the
    /// owner agent filed the thread (single-request fetch only).
    pub origin: Option<Origin>,
    /// #570 / FEN-548: routine that opened the thread; empty for human threads.
    pub trigger: String,
}

/// What the person said in the project's channel that a thread was filed
/// from (board.Origin, FEN-330).
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Origin {
    pub author: String,
    pub body: String,
    pub attachments: Vec<Attachment>,
    pub at: String,
}

/// An agent closing its request with a reason (board.Closure).
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Closure {
    pub by: String,
    pub reason: String,
    pub at: String,
}

/// An agent's question in its session (board.Question): AskUserQuestion's
/// questions (`items`) or a permission prompt (`kind` "permission", `text`
/// "approve Bash: …").
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Question {
    pub id: String,
    pub app: String,
    pub kind: String,
    pub text: String,
    pub items: Vec<QuestionItem>,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct QuestionItem {
    pub header: String,
    pub question: String,
    pub multi_select: bool,
    pub options: Vec<QuestionOption>,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct QuestionOption {
    pub label: String,
    pub description: String,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Answer {
    pub question: String,
    pub sent: bool,
    /// A permission prompt's answer: allowed or denied.
    pub allow: Option<bool>,
}

impl Question {
    pub fn permission(&self) -> bool {
        self.kind == "permission"
    }

    /// What a permission prompt wants to run: "Bash: rm -rf build".
    pub fn command(&self) -> &str {
        self.text.strip_prefix("approve ").unwrap_or(&self.text)
    }

    /// The tool a permission prompt asks about and what it runs or touches.
    pub fn call(&self) -> Option<(String, String)> {
        split_call(self.command())
    }
}

/// "Bash: rm -rf build" as ("Bash", "rm -rf build"); a bare tool name has
/// nothing after it. None when the prompt didn't name its call: Claude Code's
/// status can say only "permission prompt" (THI-205), and answers stored
/// before the scheduler read the transcript keep those words.
pub fn split_call(command: &str) -> Option<(String, String)> {
    let command = command.trim();
    if command.is_empty() || command == "permission prompt" {
        return None;
    }
    let tool_name = |t: &str| !t.is_empty() && !t.contains(char::is_whitespace);
    match command.split_once(": ") {
        Some((tool, what)) if tool_name(tool) => Some((tool.to_owned(), what.to_owned())),
        _ if tool_name(command) => Some((command.to_owned(), String::new())),
        _ => Some((String::new(), command.to_owned())),
    }
}

/// One linked request as the board reports it (board.Related): kind is
/// related, duplicate or mention; incoming means the other one links here.
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Related {
    pub number: u64,
    pub title: String,
    pub status: String,
    pub kind: String,
    pub incoming: bool,
    /// Where an incoming mention was written (board.Mention), oldest first.
    pub mentions: Vec<Mention>,
}

/// One message of another request that mentions this one; message 0 is
/// that request's title.
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Mention {
    pub message: u64,
    pub author: String,
    pub agent: String,
    pub at: String,
    pub excerpt: String,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Run {
    pub id: String,
    pub session: String,
    pub location: String,
    pub state: String,
    /// FEN-743: what the run's agent started on, when the computer knew.
    pub model: String,
}

impl Request {
    /// FEN-743: the model the thread really runs: its latest run's, else
    /// the one it asked for; empty when neither is known.
    pub fn running_model(&self) -> &str {
        match self.runs.last() {
            Some(run) if !run.model.is_empty() => &run.model,
            _ => &self.model,
        }
    }

    pub fn age_timestamp(&self) -> &str {
        // "queued": legacy status from old boards (FEN-332).
        if self.status == "working" || self.status == "queued" {
            if is_set(&self.running_since) { &self.running_since } else { &self.created }
        } else {
            &self.updated
        }
    }

    pub fn resolved(&self) -> bool {
        self.status == "resolved"
    }

    /// The question an asking run's agent waits on (THI-176): only while the
    /// request needs you and its run is "asking", so a stale one never shows.
    pub fn asking(&self) -> Option<&Question> {
        (self.status == "you" && self.runs.last().is_some_and(|run| run.state == "asking"))
            .then_some(self.question.as_ref())
            .flatten()
    }

    pub fn active_session<'a>(
        &self,
        sessions: &'a [crate::sessions::Session],
    ) -> Option<&'a crate::sessions::Session> {
        self.runs
            .iter()
            .rev()
            .find_map(|run| sessions.iter().find(|s| s.name == run.session))
            .or_else(|| sessions.iter().find(|s| s.name == self.session))
    }
}

#[cfg(test)]
mod running_model_tests {
    use super::Request;

    // FEN-743: the thread shows what its latest run started on, else the
    // model it asked for.
    #[test]
    fn the_latest_run_names_the_model() {
        let asked: Request = serde_json::from_str(r#"{"agent":"kimi","model":"kimi-code/k3","runs":[{"id":"a"}]}"#).unwrap();
        assert_eq!(asked.running_model(), "kimi-code/k3");
        let started: Request =
            serde_json::from_str(r#"{"agent":"codex","runs":[{"id":"a","model":"gpt-6"},{"id":"b","model":"gpt-6.2-sol"}]}"#).unwrap();
        assert_eq!(started.running_model(), "gpt-6.2-sol");
        assert_eq!(Request::default().running_model(), "");
    }
}

#[cfg(test)]
mod running_time_tests {
    use super::Request;
    use crate::sessions::{age, rfc3339_ms};

    #[test]
    fn continuous_activity_preserves_running_age_until_new_input() {
        let mut request: Request = serde_json::from_value(serde_json::json!({
            "status": "working", "created": "2026-12-03T06:00:00Z",
            "running_since": "2026-12-03T08:00:00Z", "updated": "2026-12-03T08:13:00Z"
        })).unwrap();
        let now = rfc3339_ms(&request.updated);
        let label = |request: &Request, now| age(rfc3339_ms(request.age_timestamp()), now);
        assert_eq!(label(&request, now), crate::i18n::tf("minutes", &[("n", "13")]));
        request.updated = "2026-12-03T08:13:59Z".into();
        assert_eq!(label(&request, now + 59_000), label(&request, now));
        assert_eq!(label(&request, now + 60_000), crate::i18n::tf("minutes", &[("n", "14")]));
        assert_eq!(label(&request, now + 47 * 60_000), crate::i18n::tf("hours", &[("n", "1")]));
        request.running_since = request.updated.clone();
        assert_eq!(label(&request, now + 59_000), crate::i18n::t("now"));
        for status in ["review", "you", "failed", "unknown", "resolved"] {
            request.status = status.into();
            assert_eq!(request.age_timestamp(), request.updated);
        }
        request.status = "working".into();
        request.running_since.clear();
        assert_eq!(request.age_timestamp(), request.created);
    }
}

/// What a window test's board answers (FEN-457), by path, so a test can
/// drive the real reads; tests use their own project ids, so they don't
/// see each other's answers.
#[cfg(test)]
pub(crate) mod test_board {
    use serde_json::Value;
    use std::cell::RefCell;
    use std::collections::HashMap;

    thread_local! {
        /// FEN-806: each test's own answers. libtest runs every test on its
        /// own thread, and a gpui test runs its tasks on that thread too.
        /// Shared answers let one test's `/v1/projects` replace another's
        /// projects mid-test whenever they ran at the same time.
        static ANSWERS: RefCell<HashMap<String, Value>> = RefCell::new(HashMap::new());
    }

    pub(crate) fn set(path: &str, value: Value) {
        ANSWERS.with(|answers| answers.borrow_mut().insert(path.to_owned(), value));
    }

    pub(super) fn get(path: &str) -> Option<Value> {
        ANSWERS.with(|answers| answers.borrow().get(path).cloned())
    }
}

#[cfg(test)]
mod failure_tests {
    use super::failure_key;
    use crate::i18n::text_in;

    /// FEN-938: every structured failure_code the board sends reads as fixed,
    /// translated copy; unknown or missing codes fall back to failure_other.
    #[test]
    fn board_failures_are_translated_and_hide_the_raw_error() {
        let cases = [
            ("stalled", "stalled"),
            ("stopped", "failure_stopped"),
            ("session_ended", "failure_session_ended"),
            ("could_not_start", "failure_could_not_start"),
            ("unconfirmed", "failure_unconfirmed"),
            ("not_submitted", "failure_not_submitted"),
            ("no_agent", "failure_no_agent"),
            ("images_missing", "failure_images_missing"),
            ("messages_missing", "failure_messages_missing"),
            ("agent_sign_in", "failure_agent_sign_in"),
            ("other", "failure_other"),
            ("", "failure_other"),
        ];
        for (code, key) in cases {
            assert_eq!(failure_key(code), key, "{code}");
            for language in ["en-US", "zh-CN"] {
                let shown = text_in(key, language);
                assert_ne!(shown, key, "{key} has no {language} copy");
                for raw in ["exec:", "tmux", "New Request box", "dial tcp", "fen agent login"] {
                    assert!(!shown.contains(raw), "{language} {key}: {shown}");
                }
            }
        }
        assert!(text_in("failure_stopped", "zh-CN").chars().any(|c| ('\u{4e00}'..='\u{9fff}').contains(&c)));
    }
}

#[cfg(test)]
mod thread_tests {
    #[test]
    fn own_messages_show_the_account_name_fen631() {
        use super::{External, Message};
        let from_mac = Message { author: "fenqa608".into(), ..Default::default() };
        assert_eq!(from_mac.shown_author(Some("Jordan Lee")), "Jordan Lee");
        assert_eq!(from_mac.shown_author(Some("  ")), "fenqa608", "no account name: the recorded author");
        assert_eq!(from_mac.shown_author(None), "fenqa608");
        let agent = Message { author: "claude".into(), agent: "claude".into(), ..Default::default() };
        assert_eq!(agent.shown_author(Some("Jordan Lee")), "claude");
        let outside = Message {
            author: "Casey".into(),
            external: Some(External { name: "Casey".into(), channel: "discord".into(), context: None }),
            ..Default::default()
        };
        assert_eq!(outside.shown_author(Some("Jordan Lee")), "Casey");
        assert_eq!(super::person_name("system", Some("Jordan Lee")), "system");
        assert_eq!(super::person_name("jordanlee", Some("Jordan Lee")), "Jordan Lee");
    }

    #[test]
    fn starter_defaults_follow_language_without_changing_saved_copy() {
        let mut project = super::Project {
            id: "starter".into(),
            name: "My tasks".into(),
            description: crate::i18n::text_in("starter_project_description", "en-US"),
            ..Default::default()
        };
        for language in ["en-US", "en-GB", "zh-CN"] {
            for (key, value) in [("starter_project_name", &project.name), ("starter_project_description", &project.description)] {
                assert_eq!(project.display_copy(key, value, language), crate::i18n::text_in(key, language));
            }
        }
        assert_eq!(project.name, "My tasks");
        let before_fen207 = "Send what you need here. Agents take it in turn and reply to you. Delete this queue if you don't need it.";
        assert_eq!(
            project.display_copy("starter_project_description", before_fen207, "zh-CN"),
            crate::i18n::text_in("starter_project_description", "zh-CN")
        );
        for before_fen231 in [
            "Send what you need here. Agents take it in turn and reply to you. Delete this project if you don't need it.",
            "\u{628a}\u{8981}\u{505a}\u{7684}\u{4e8b}\u{53d1}\u{5230}\u{8fd9}\u{91cc}\u{ff0c}Agent \u{4f1a}\u{4f9d}\u{6b21}\u{63a5}\u{624b}\u{5e76}\u{56de}\u{590d}\u{4f60}\u{3002}\u{4e0d}\u{9700}\u{8981}\u{53ef}\u{4ee5}\u{5220}\u{9664}\u{3002}",
        ] {
            assert_eq!(
                project.display_copy("starter_project_description", before_fen231, "en-US"),
                crate::i18n::text_in("starter_project_description", "en-US")
            );
        }
        project.name = crate::i18n::text_in("starter_project_name", "zh-CN");
        assert_eq!(project.display_copy("starter_project_name", &project.name, "en-US"), "My tasks");
        project.name = "Personal work".into();
        assert_eq!(project.display_copy("starter_project_name", &project.name, "zh-CN"), "Personal work");
        project.id = "custom-project".into();
        project.name = "My tasks".into();
        assert_eq!(project.display_copy("starter_project_name", &project.name, "zh-CN"), "My tasks");
    }

    #[test]
    fn starter_icon_is_the_flat_fox_unless_customized() {
        let mut project = super::Project { id: "starter".into(), ..Default::default() };
        assert_eq!(project.default_icon(), Some("fennec-project.png"));
        project.icon = "data:image/png;base64,custom".into();
        assert!(project.default_icon().is_none());
        project.icon.clear();
        project.id = "starter-2".into();
        assert_eq!(project.default_icon(), Some("fennec-project.png"));
        project.id = "starter-abc123".into();
        assert!(project.default_icon().is_none());
        project.id = "custom-project".into();
        assert!(project.default_icon().is_none());
    }

    #[test]
    fn a_new_project_uses_the_ready_agents() {
        let body = super::new_project_body(serde_json::json!({"name": "x"}), &["codex".into(), "kimi".into(), "codex".into()]);
        assert_eq!(body["agents"], serde_json::json!(["codex", "kimi"]));
        assert_eq!(body["workers"].as_array().unwrap().len(), 2);
        assert_eq!(body["workers"][0]["agent"], "codex");
        let none = super::new_project_body(serde_json::json!({"name": "x"}), &[]);
        assert!(none.get("agents").is_none());
        assert_eq!(none["workers"], serde_json::json!([{"agent": "claude", "model": "", "on": true}]));
    }

    #[test]
    fn thread_link_prefers_latest_active_conversation_over_sidebar_order() {
        let request: super::Request = serde_json::from_value(
            serde_json::json!({"runs":[{"session":"older"},{"session":"latest"}]}),
        )
        .unwrap();
        let sessions = crate::sessions::from_terminals(&[
            serde_json::json!({"address":"t1","state":"live","labels":{"fennec.session":"older"}}),
            serde_json::json!({"address":"t2","state":"live","labels":{"fennec.session":"latest"}}),
        ]);
        assert_eq!(request.active_session(&sessions).unwrap().address, "t2");
        assert_eq!(
            request.active_session(&sessions[..1]).unwrap().address,
            "t1"
        );
        assert!(request.active_session(&[]).is_none());
    }

    #[test]
    fn old_json_with_tags_still_reads() {
        let r: super::Request = serde_json::from_value(
            serde_json::json!({"number":7,"tag":"bug","tags":["bug","ios"],"tag_auto":true}),
        )
        .unwrap();
        assert_eq!(r.number, 7);
        let p: super::Project = serde_json::from_value(serde_json::json!({
            "id":"fennec","tags":[{"id":"bug","label":"Bug"}],
            "channels":[{"id":"discord-1","kind":"discord","tags":["discord"],"on":true}]
        }))
        .unwrap();
        assert_eq!(p.id, "fennec");
    }

    #[test]
    fn permission_calls_split_into_tool_and_subject() {
        let call = |s: &str| super::split_call(s);
        assert_eq!(call("Bash: rm -f \"$D\""), Some(("Bash".into(), "rm -f \"$D\"".into())));
        assert_eq!(call("Edit"), Some(("Edit".into(), String::new())));
        assert_eq!(call("trust this folder"), Some((String::new(), "trust this folder".into())));
        assert_eq!(call("permission prompt"), None);
    }
}

#[cfg(not(test))]
fn command() -> Option<String> {
    if let Some(c) = std::env::var_os("FENNEC_BOARD_CMD") {
        return Some(c.to_string_lossy().into_owned());
    }
    let home = std::env::var_os("HOME")?;
    let local = std::path::Path::new(&home).join(".local/fennec/bin/fennec-terminal");
    local.exists().then(|| local.to_string_lossy().into_owned())
}

pub fn seal_form_submission(project: &str, message: u64, form: &MessageForm, submission: Value) -> Result<Value> {
    let has_secrets = submission["secrets"].as_object().is_some_and(|fields| fields.values().any(|value| value.as_str().is_some_and(|text| !text.is_empty())));
    if !has_secrets { return Ok(submission); }
    if crate::core_bin::cloud() { bail!("Secure input unavailable"); }
    let fields: Vec<Value> = form.fields.iter().map(|field| json!({"id":field.id, "use":field.r#use.as_ref().map(|target| json!({
        "url":target.url, "method":target.method, "header":target.header, "prefix":target.prefix, "json_field":target.json_field, "body":target.body
    }))})).collect();
    let home = std::env::var_os("HOME").context("Secure input unavailable")?;
    let executable = std::path::Path::new(&home).join(".local/fennec/bin/fennec-terminal");
    let mut child = std::process::Command::new(executable).arg("form-seal")
        .stdin(Stdio::piped()).stdout(Stdio::piped()).stderr(Stdio::null()).spawn()?;
    let write_result = (|| -> Result<()> {
        let mut input = child.stdin.take().context("Secure input unavailable")?;
        serde_json::to_writer(&mut input, &json!({"project":project, "message":message, "form":{"session":form.session,"fields":fields}, "submission":submission}))?;
        Ok(())
    })();
    if write_result.is_err() { let _ = child.kill(); }
    let output = child.wait_with_output()?;
    write_result?;
    if !output.status.success() { bail!("Secure input unavailable"); }
    serde_json::from_slice(&output.stdout).map_err(Into::into)
}

/// One board call. Blocking: run it from a background task.
pub fn call(method: &str, path: &str, body: Option<Value>) -> Result<Value> {
    if let Some(result) = crate::preview::call(method, path) {
        return result;
    }
    #[cfg(test)]
    if let Some(value) = test_board::get(path) {
        // A test's failing read (FEN-483): {"test_error": "<message>"}.
        if let Some(message) = value.get("test_error").and_then(Value::as_str) {
            bail!("{message}");
        }
        return Ok(value);
    }
    // FEN-806: a test never reaches a real board. On a computer running
    // Fennec (Jarvis, which also runs the macOS CI) an unstubbed read went
    // to the person's live board: its project list replaced the test's and
    // the page drew nothing. Unstubbed reads fail as when
    // Fennec isn't running.
    #[cfg(test)]
    {
        let _ = body;
        bail!("no test answer for {method} {path}")
    }
    #[cfg(not(test))]
    live_call(method, path, body)
}

/// A board call through the running Fennec: its control socket, else its
/// `board-call` command.
#[cfg(not(test))]
fn live_call(method: &str, path: &str, body: Option<Value>) -> Result<Value> {
    if crate::control::available() {
        return control_call(
            if crate::core_bin::cloud() {
                "board.call"
            } else {
                "board.local.call"
            },
            json!({"method": method, "path": path, "body": body}),
        );
    }
    let Some(program) = command() else {
        bail!("Fennec isn't running")
    };
    let mut child = crate::spawn::command(&program)
        .args(["board-call", method, path])
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .with_context(|| format!("cannot run {program}"))?;
    if let Some(body) = body {
        child
            .stdin
            .take()
            .unwrap()
            .write_all(&serde_json::to_vec(&body)?)?;
    }
    drop(child.stdin.take());
    let out = child.wait_with_output()?;
    if !out.status.success() {
        bail!(
            "{}",
            String::from_utf8_lossy(&out.stderr)
                .trim()
                .trim_start_matches("board-call: ")
        );
    }
    Ok(serde_json::from_slice(&out.stdout)?)
}

/// The local board's change stamp as soon as it differs from `since`, or
/// after `wait` with it unchanged (`board.wait`, FEN-193). `since` "" returns
/// the current stamp at once. None when the daemon can't wait (preview, an
/// older daemon, no board yet): the caller polls instead. Blocking.
pub fn wait_change(since: &str, wait: std::time::Duration) -> Option<String> {
    if crate::preview::active() || !crate::control::available() {
        return None;
    }
    let reply = control_call(
        "board.wait",
        json!({"since": since, "wait_ms": wait.as_millis() as u64}),
    )
    .ok()?;
    reply["stamp"]
        .as_str()
        .filter(|stamp| !stamp.is_empty())
        .map(str::to_owned)
}

pub fn projects() -> Result<Vec<Project>> {
    Ok(serde_json::from_value(call("GET", "/v1/projects", None)?)?)
}

pub fn requests(project: &str) -> Result<Vec<Request>> {
    let requests: Vec<Request> = serde_json::from_value(call(
        "GET",
        &format!("/v1/projects/{project}/requests"),
        None,
    )?)?;
    report_thread_replies(&requests);
    Ok(requests)
}

/// FEN-5: deletes request `n` from its project on every device.
pub fn delete_request(project: &str, n: u64) -> Result<Value> {
    call("DELETE", &format!("/v1/projects/{project}/requests/{n}"), None)
}

/// FEN-330: one request with its whole thread (the modal's overview).
pub fn request(project: &str, n: u64) -> Result<Request> {
    let request: Request = serde_json::from_value(call(
        "GET",
        &format!("/v1/projects/{project}/requests/{n}"),
        None,
    )?)?;
    report_thread_replies([&request]);
    Ok(request)
}

pub fn set_status(project: &str, n: u64, status: &str) -> Result<Value> {
    if status == "resolved" {
        return call("POST", &format!("/v1/projects/{project}/requests/{n}/actions"), Some(json!({"action": "done"})));
    }
    call(
        "PATCH",
        &format!("/v1/projects/{project}/requests/{n}"),
        Some(json!({"status": status})),
    )
}

pub fn create_project(
    name: &str,
    org: &str,
    description: &str,
    repository: &str,
    color: &str,
    agents: &[String],
    created_by: &str,
    language: &str,
) -> Result<Project> {
    let mut body = json!({"name": name, "org": org, "description": description, "repository": repository, "color": color});
    if !created_by.trim().is_empty() {
        body["created_by"] = json!(created_by.trim());
    }
    if !language.trim().is_empty() {
        body["language"] = json!(language.trim());
    }
    Ok(serde_json::from_value(call("POST", "/v1/projects", Some(new_project_body(body, agents)))?)?)
}

/// FEN-603: a new project uses every agent ready on the cloud computer
/// (`ready_agents`) as its "Multiple agents" set and workers, like the
/// starter (`board.WithReadyAgents`). None known: Claude Code, as before.
pub fn new_project_body(mut body: Value, agents: &[String]) -> Value {
    let mut picked: Vec<&str> = Vec::new();
    for a in agents {
        if !a.is_empty() && !picked.contains(&a.as_str()) {
            picked.push(a);
        }
    }
    if picked.is_empty() {
        body["workers"] = json!([{"agent": "claude", "model": "", "on": true}]);
    } else {
        body["workers"] = picked.iter().map(|a| json!({"agent": a, "model": "", "on": true})).collect();
        body["agents"] = json!(picked);
    }
    body
}

/// Puts the projects in this order (FEN-281, dragged in the rail).
pub fn reorder_projects(order: &[String]) -> Result<()> {
    call("POST", "/v1/projects/order", Some(json!({ "order": order })))?;
    Ok(())
}

/// Changes some of a project's settings (only the fields in `change`).
pub fn update_project(id: &str, change: Value) -> Result<Project> {
    Ok(serde_json::from_value(call(
        "PATCH",
        &format!("/v1/projects/{id}"),
        Some(change),
    )?)?)
}

// What the window asks the Mac daemon besides the board.

/// Starts a session on the cloud computer (no Mac folder); its name.
pub fn start_session(agent: &str) -> Result<String> {
    let r = crate::control::call(
        "sessions.start",
        json!({"agent": agent, "project": "", "model": "", "message": ""}),
    )?;
    Ok(r["session_id"].as_str().unwrap_or_default().to_owned())
}

/// FEN-1363: builds the explicit Fenbase `sessions.start` payload.
/// FEN-1388: `request` names this launch; the daemon and the server make one
/// session for it however often the request reaches them.
fn start_fenbase_session_params(agent: &str, context: &str, request: &str) -> Value {
    json!({
        "backend": "fenbase",
        "expected_runtime_id": format!("fenbase:{context}"),
        "agent": agent,
        "project": "",
        "model": "",
        "message": "",
        "request_id": request
    })
}

/// FEN-1388: a new identifier for one New session: this process, the time
/// and a count, so no two launches share one.
fn launch_request_id() -> String {
    static COUNT: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let count = COUNT.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
    format!("desktop-{}-{nanos}-{count}", std::process::id())
}

/// FEN-1363: starts a session on the selected Fenbase context; its name.
/// The daemon honors Fenbase's per-agent cloud/local location preference.
pub fn start_fenbase_session(agent: &str, context: &str) -> Result<String> {
    let r = crate::control::call(
        "sessions.start",
        start_fenbase_session_params(agent, context, &launch_request_id()),
    )?;
    Ok(r["session_id"].as_str().unwrap_or_default().to_owned())
}

/// The working directory for an agent session started on this Mac: a folder
/// Fennec made and Claude Code trusts, so it doesn't stop at "Quick safety
/// check" (it never remembers trust for the home folder). None keeps the home
/// folder, also when the daemon can't be asked.
pub fn local_folder(agent: &str, name: &str) -> Option<String> {
    let r = crate::control::call(
        "sessions.local_folder",
        json!({"agent": agent, "name": name}),
    )
    .ok()?;
    r["directory"]
        .as_str()
        .filter(|d| !d.is_empty())
        .map(str::to_owned)
}


/// One line of a project's main channel (FEN-291; one channel and owner
/// agent per project since FEN-298): the person's message, or the owner
/// agent's answer (`agent`).
#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct MainMessage {
    pub client_message_id: String,
    pub trace: Option<crate::telemetry::Trace>,
    pub traces: Vec<crate::telemetry::Trace>,
    pub form: Option<MessageForm>,
    pub computer: Option<ComputerMessage>,
    pub id: u64,
    pub author: String,
    pub agent: bool,
    /// FEN-550: owner agent requested a notification sound with this message.
    pub notify: bool,
    /// FEN-688: monotonic notify revision when an in-place edit requested sound.
    pub notify_rev: u64,
    /// FEN-688: timestamp of the last in-place edit, if any.
    pub edited_at: String,
    pub body: String,
    pub notice: String,
    /// Images pasted with the message (FEN-294).
    pub attachments: Vec<Attachment>,
    pub at: String,
    /// FEN-312: a thread event ("FEN-302 → review · title"), neither the
    /// person's nor the owner agent's.
    pub system: bool,
    pub event: Option<MainEvent>,
    /// FEN-338: the threads an owner agent's reply asks the person to
    /// accept (it reports their review event). Mark done shows for these
    /// only, never for a thread the text merely names.
    pub reviews: Vec<u64>,
    /// FEN-338: some of `reviews` anchored inside `body`: each item of a
    /// review list gets its Mark done right after it.
    pub review_items: Vec<ReviewItem>,
    /// FEN-366: the earlier message this one replies to (a quote reply),
    /// as the board copied it when the reply was posted.
    pub quote: Option<MainQuote>,
    /// FEN-441: the owner agent's watcher proposal card; `body` says why.
    pub proposal: Option<WatcherProposal>,
}

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct MessageForm {
    pub kind: String,
    pub state: String,
    pub fields: Vec<FormField>,
    pub stepwise: bool,
    pub response: Option<FormResponse>,
    pub session: String,
}

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct FormField {
    pub id: String,
    pub label: String,
    pub kind: String,
    pub required: bool,
    pub options: Vec<FormOption>,
    pub other: bool,
    pub format: String,
    pub r#use: Option<FormSecretUse>,
}

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct FormSecretUse {
    pub url: String,
    pub method: String,
    pub header: String,
    pub prefix: String,
    pub json_field: String,
    pub body: std::collections::HashMap<String, String>,
}

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct FormOption { pub id: String, pub label: String }

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct FormValue {
    pub text: String,
    pub picks: Vec<String>,
    pub other: String,
    pub secret_ref: String,
}

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct FormResponse {
    pub action: String,
    pub values: std::collections::HashMap<String, FormValue>,
}

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct ComputerMessage {
    pub id: String,
    pub state: String,
}

/// FEN-441: a watcher proposal card: what the owner agent wants to start,
/// change or retire, and what the person decided.
#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct WatcherProposal {
    /// create, update or retire.
    pub action: String,
    pub watcher: Watcher,
    /// pending, approved, rejected or superseded for a card; started or
    /// stopped for a new watcher's notice (#494); auto on old cards.
    pub state: String,
    pub by: String,
    pub reason: String,
    /// FEN-451: a proposed thread (action "request"): its title, the
    /// evidence it comes from, and the thread filed once approved.
    pub demand: Option<DemandIdea>,
    /// FEN-545: a decision about a thread (action "decision"): Approve
    /// sends the owner agent's prepared answer to it.
    pub decision: Option<Decision>,
}

/// FEN-545: the thread a decision message is about.
#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct Decision {
    pub number: u64,
    #[serde(rename = "ref")]
    pub reference: String,
    /// FEN-571: "approve" (default/empty) or "action" (I did it / Not now).
    pub kind: String,
    pub sent: bool,
}

impl Decision {
    pub fn is_action(&self) -> bool {
        self.kind == "action"
    }
}

/// FEN-451: what a proposal card for a new thread carries; the message
/// body is the one line of what the thread does.
#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct DemandIdea {
    pub title: String,
    pub evidence: Vec<DemandEvidence>,
    pub thread: u64,
}

/// FEN-451: a thread or channel message a proposal comes from.
#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct DemandEvidence {
    #[serde(rename = "ref")]
    pub reference: String,
    pub text: String,
}

/// #546: a standing fix: the thread title it files when it fires.
#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct FixRule {
    pub title: String,
}

/// FEN-441: one watcher's declaration, as far as the card shows it.
#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct Watcher {
    pub name: String,
    pub title: String,
    /// What it watches, in the person's words.
    pub what: String,
    /// FEN-445: the icon the owner agent drew (sanitized SVG).
    pub icon: String,
    pub watch: WatchSource,
    /// Spans like "30m", "1d12h".
    pub every: String,
    pub first: String,
    pub wake: WatcherWake,
    pub retire: WatcherRetire,
    /// How often the owner agent expects it to wake it, in the person's words.
    pub expect: String,
    /// #546: the thread it was learned from ("FEN-257"), and its fix rule
    /// when it files a thread to fix what it sees.
    pub from: String,
    pub fix: Option<FixRule>,
    pub stats: WatcherStats,
}

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct WatchSource {
    /// thread, command or timer.
    pub kind: String,
    #[serde(rename = "ref")]
    pub reference: String,
    pub run: String,
}

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct WatcherWake {
    pub on: String,
    pub statuses: Vec<String>,
}

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct WatcherRetire {
    pub after: String,
    pub until: Option<String>,
    pub wakes: u32,
    pub thread_done: bool,
}

#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct WatcherStats {
    pub checks: u64,
    pub wakes: u64,
}

/// FEN-366: the message a quote reply answers: its id, author and start.
#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct MainQuote {
    pub id: u64,
    pub author: String,
    pub agent: bool,
    pub body: String,
    /// How many images the quoted message carries.
    pub images: usize,
}

impl MainQuote {
    /// The quote of `m`, as the board makes it (for a reply still on its way).
    pub fn of(m: &MainMessage) -> Self {
        Self { id: m.id, author: m.author.clone(), agent: m.agent, body: m.body.trim().to_owned(), images: m.attachments.len() }
    }
}

/// A review-list item: its thread and the byte offset in the body where
/// the item ends (FEN-338).
#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct ReviewItem {
    pub number: u64,
    pub end: usize,
    /// FEN-688: self-accepted summary item offering one-click Reopen.
    pub reopen: bool,
}

/// The thread a system line is about (FEN-312).
#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct MainEvent {
    pub number: u64,
    pub r#ref: String,
    pub state: String,
    /// The request status: review, resolved, you or failed.
    pub status: String,
    pub title: String,
    /// #570 / FEN-548: routine that opened the thread, when any.
    pub trigger: String,
}

/// A channel's newest state, cheap to poll: the id of the owner agent's
/// newest message drives the sidebar's unread dot (FEN-312).
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct MainHead {
    pub next: u64,
    pub agent: u64,
    /// FEN-550: newest owner-agent message id that requested a notification sound.
    pub notify: u64,
    /// FEN-688: channel notify revision for in-place edits with new actionable items.
    pub notify_rev: u64,
    /// FEN-318: the start of the newest message from the person or the
    /// owner agent, the sidebar row's second line.
    pub preview: String,
    pub notice: String,
}

pub fn main_head(project: &str) -> Result<MainHead> {
    Ok(serde_json::from_value(call("GET", &format!("/v1/projects/{project}/main/head"), None)?)?)
}

/// Every project's channel head and a stamp naming them (FEN-468).
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct MainHeads {
    pub stamp: String,
    pub heads: std::collections::HashMap<String, MainHead>,
}

/// Every project's channel head as soon as they differ from `since` (a
/// stamp this returned; "" answers at once), or after `wait`. Blocking. An
/// error from a cloud computer without it: read `main_head` per project.
pub fn main_heads(since: &str, wait: std::time::Duration) -> Result<MainHeads> {
    let path = format!("/v1/main/heads?since={since}&wait_ms={}", wait.as_millis());
    let heads: MainHeads = serde_json::from_value(call("GET", &path, None)?)?;
    if heads.stamp.is_empty() {
        bail!("no channel heads");
    }
    Ok(heads)
}

/// The main channel as the cloud board keeps it; `working` while an owner
/// agent handles it.
#[derive(Clone, Debug, Default, Deserialize, serde::Serialize, PartialEq)]
#[serde(default)]
pub struct MainChannel {
    pub messages: Vec<MainMessage>,
    pub working: bool,
    /// FEN-336: the person's last message an owner agent was given; None
    /// from a board that doesn't say.
    pub handled: Option<u64>,
    pub next: u64,
    /// FEN-688: increments whenever an existing message is edited in place.
    pub revision: u64,
    /// FEN-688: increments whenever an in-place edit adds a new actionable item.
    pub notify_rev: u64,
    /// FEN-358: there is history before the first message here, read a
    /// page at a time as the person scrolls up (`main_page`).
    pub older: bool,
    /// FEN-1139: IDs of hidden/superseded messages omitted from `messages`
    /// that clients should drop from their local copy on merge.
    pub removed: Vec<u64>,
}

impl MainChannel {
    /// What the board's `/v1/projects/{id}/main/wait/{stamp}` compares against.
    pub fn stamp(&self) -> String {
        if self.revision > 0 {
            format!("{}-{}-{}", self.next.max(1), u8::from(self.working), self.revision)
        } else {
            format!("{}-{}", self.next.max(1), u8::from(self.working))
        }
    }

    /// FEN-336: a message from the person that no owner agent has taken
    /// yet (posted, but the runner hasn't started on it). The channel shows
    /// the typing bubble for it too, so the bubble doesn't drop out between
    /// the send and `working`.
    pub fn awaiting_agent(&self) -> bool {
        self.handled
            .is_some_and(|handled| self.messages.iter().any(|m| !m.agent && !m.system && m.id > handled))
    }

    /// The newest message's id; 0 for an empty channel.
    pub fn last_id(&self) -> u64 {
        self.messages.last().map_or(0, |m| m.id)
    }

    /// FEN-358: puts an earlier page (`main_page` before the first message
    /// here) in front; `older` becomes the page's. Deduplicates by id.
    pub fn prepend(&mut self, page: MainChannel) {
        let first = self.messages.first().map_or(u64::MAX, |m| m.id);
        let mut seen = std::collections::HashSet::new();
        let mut earlier: Vec<MainMessage> = page
            .messages
            .into_iter()
            .filter(|m| m.id < first && seen.insert(m.id))
            .collect();
        earlier.sort_by_key(|m| m.id);
        earlier.extend(std::mem::take(&mut self.messages));
        if !page.removed.is_empty() {
            earlier.retain(|m| !page.removed.contains(&m.id));
        }
        self.messages = earlier;
        self.older = page.older;
    }

    /// FEN-322: folds a later read into this one. `later` may hold only the
    /// messages after `last_id` (a delta) or the whole channel (a board
    /// without the delta routes); either way each message goes in once, by
    /// id, in order. Working, Handled and Next are the later read's.
    pub fn merge(&mut self, later: MainChannel) {
        self.working = later.working;
        self.handled = later.handled;
        self.next = later.next;
        self.revision = later.revision;
        self.notify_rev = later.notify_rev;
        if !later.removed.is_empty() {
            self.messages.retain(|m| !later.removed.contains(&m.id));
        }
        self.removed.clear();
        let oldest = self.older.then(|| self.messages.first().map(|m| m.id)).flatten();
        for m in later.messages {
            match self.messages.binary_search_by_key(&m.id, |x| x.id) {
                Ok(i) => self.messages[i] = m,
                Err(i) => {
                    if oldest.is_some_and(|first| m.id < first) {
                        continue;
                    }
                    self.messages.insert(i, m);
                }
            }
        }
        // The board keeps 500 (`MainKeep`); so does the copy here.
        let extra = self.messages.len().saturating_sub(MAIN_KEEP);
        self.messages.drain(..extra);
        // FEN-358: what was dropped is still on the board.
        self.older |= extra > 0;
    }
}

/// How many messages a channel keeps (the board's `MainKeep`).
const MAIN_KEEP: usize = 500;

/// Reads a project's channel; with `since`, waits (up to 20 s) until it
/// differs from that stamp. With `after` (FEN-322), only the messages newer
/// than that id come back, for a copy already kept here; a board that
/// doesn't know the delta routes yet gets the plain read.
pub fn main_channel(project: &str, since: Option<&str>, after: u64) -> Result<MainChannel> {
    let wait = since.filter(|stamp| stamp.bytes().all(|b| b.is_ascii_digit() || b == b'-'));
    let rest = match wait {
        Some(stamp) => format!("/wait/{stamp}"),
        None => String::new(),
    };
    if after > 0 {
        match main_read(project, &format!("{rest}/after/{after}")) {
            Ok(c) => return Ok(c),
            Err(e) => tracing::debug!("main channel delta: {e:#}"),
        }
    }
    main_read(project, &rest)
}

/// FEN-376: when a cloud board last turned a bare read down as unknown (an
/// older cloud computer), in Unix seconds; 0 when none did. Reads use the
/// plain routes, with the thumbnails inline as before, for `BARE_RETRY`
/// after that, then try bare again (the cloud computer may have updated).
static BARE_REFUSED: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);
const BARE_RETRY: u64 = 600;

/// FEN-376: `~/.config/fennec/channel-inline-thumbnails` (opt-in, for
/// measuring) makes the channel read the plain routes, thumbnails inline,
/// as before.
fn inline_thumbnails_forced() -> bool {
    std::env::var_os("HOME")
        .is_some_and(|home| std::path::Path::new(&home).join(".config/fennec/channel-inline-thumbnails").exists())
}

fn unix_now() -> u64 {
    std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).map_or(0, |d| d.as_secs())
}

/// FEN-376: reads `/v1/projects/{project}/main{rest}`, bare: each image's
/// ID and size without its thumbnail (most of a page's bytes, and the
/// channel draws only a grid's tiles from them), which `main_thumbnails`
/// reads for the messages in view. An older cloud board doesn't know the
/// bare routes ("Not found" while the plain read works): the plain read's
/// thumbnails are used as before.
fn main_read(project: &str, rest: &str) -> Result<MainChannel> {
    use std::sync::atomic::Ordering::Relaxed;
    let read = |path: &str| -> Result<MainChannel> {
        let started = std::time::Instant::now();
        let value = call("GET", path, None)?;
        // The page a channel opens on: what it weighs, for FEN-376's numbers.
        if rest.starts_with("/last/") {
            let bytes = serde_json::to_vec(&value).map_or(0, |v| v.len());
            tracing::info!("main channel page {path}: {bytes} bytes in {} ms", started.elapsed().as_millis());
        }
        let channel: MainChannel = serde_json::from_value(value)?;
        for message in &channel.messages {
            crate::telemetry::reply("client_reply_received", &message.traces);
        }
        Ok(channel)
    };
    let plain = format!("/v1/projects/{project}/main{rest}");
    let refused = BARE_REFUSED.load(Relaxed);
    if refused != 0 && unix_now().saturating_sub(refused) < BARE_RETRY || inline_thumbnails_forced() {
        return read(&plain);
    }
    let bare = format!("/v1/projects/{project}/main/bare{rest}");
    let error = match read(&bare) {
        Ok(c) => return Ok(c),
        Err(e) => format!("{e:#}"),
    };
    let channel = read(&plain)?;
    if error.contains("Not found") {
        tracing::info!("main channel: the cloud board has no bare reads; thumbnails come inline");
        BARE_REFUSED.store(unix_now().max(1), Relaxed);
    }
    Ok(channel)
}

/// FEN-376: how many messages one thumbnail read names (the board's cap is
/// 50; the daemon's board paths are at most ~200 characters).
pub const MAIN_THUMBNAILS: usize = 16;

/// FEN-376: the thumbnails (`data:image/jpeg;base64,` URLs) of the images of
/// some of a channel's messages, by attachment ID.
pub fn main_thumbnails(project: &str, ids: &[u64]) -> Result<std::collections::HashMap<String, String>> {
    #[derive(Default, Deserialize)]
    #[serde(default)]
    struct Reply {
        thumbnails: std::collections::HashMap<String, String>,
    }
    let list: Vec<String> = ids.iter().map(u64::to_string).collect();
    let path = format!("/v1/projects/{project}/main/thumbnails/{}", list.join("."));
    let reply: Reply = serde_json::from_value(call("GET", &path, None)?)?;
    Ok(reply.thumbnails)
}

/// FEN-358: how many messages the channel shows on opening, and reads per
/// page as the person scrolls up. The whole channel was ~800 KB (base64
/// image thumbnails mostly) and took 5–6 s to reach the Mac.
pub const MAIN_PAGE: u64 = 30;

/// FEN-358: one page of a project's channel, the newest `limit` messages
/// before message `before` (0: the newest of all); `older` says whether
/// there is more before it. A board without the page routes (an older
/// cloud) gets the whole channel for the first page and nothing more.
pub fn main_page(project: &str, before: u64, limit: u64) -> Result<MainChannel> {
    let rest = match before {
        0 => format!("/last/{limit}"),
        _ => format!("/before/{before}/last/{limit}"),
    };
    match main_read(project, &rest) {
        Ok(c) => Ok(c),
        Err(e) if before == 0 => {
            tracing::debug!("main channel page: {e:#}");
            main_read(project, "")
        }
        Err(e) => Err(e),
    }
}

/// Posts the person's message to a project's channel, which wakes its owner
/// agent.
/// Images go as their attachment records; the daemon uploads their files to
/// the cloud computer before it forwards the post (FEN-294).
/// FEN-366: `quote` is the id of the message it replies to (0 for none).
pub fn post_main(project: &str, author: &str, body: &str, images: &[Attachment], quote: u64, client_message_id: &str) -> Result<MainMessage> {
    let mut payload = json!({"author": author, "body": body.trim(), "attachments": images, "client_message_id": client_message_id});
    if quote > 0 {
        payload["quote"] = json!(quote);
    }
    let message: MainMessage = serde_json::from_value(call("POST", &format!("/v1/projects/{project}/main/messages"), Some(payload))?)?;
    if let Some(trace) = &message.trace { crate::telemetry::sent(trace); }
    Ok(message)
}

/// FEN-441: approves or rejects a watcher proposal card (`decision`:
/// approve or reject); the board answers with the updated card.
pub fn decide_proposal(project: &str, id: u64, decision: &str, author: &str, reason: &str) -> Result<MainMessage> {
    let action = if decision == "reject" { "decline" } else { decision };
    let payload = json!({"action": action, "author": author, "reason": reason});
    Ok(serde_json::from_value(call("POST", &format!("/v1/projects/{project}/main/forms/{id}"), Some(payload))?)?)
}

/// Go's zero time ("0001-01-01T00:00:00Z") means "never".
pub fn is_set(at: &str) -> bool {
    !at.is_empty() && !at.starts_with("0001-")
}

/// FEN-926: owner-agent wake records for the Wakeups tab (7-day hourly
/// heatmap + lazy-loaded activity timeline).
#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
pub struct WakeThreadRef {
    #[serde(rename = "ref")]
    pub ref_key: String,
    pub number: u64,
    pub title: String,
}

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
pub struct WakeRecord {
    pub id: String,
    pub at: String,
    pub finished: String,
    pub causes: Vec<String>,
    pub summary: String,
    pub detail: String,
    pub kind: String,
    pub highlight: bool,
    pub threads: Vec<WakeThreadRef>,
    pub messages: Vec<u64>,
    pub tokens: u64,
    pub outcome: String,
}

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
pub struct WakeHeatmapHour {
    pub count: u32,
    pub causes: std::collections::BTreeMap<String, u32>,
}

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
pub struct WakeHeatmapDay {
    pub date: String,
    pub hours: Vec<WakeHeatmapHour>,
}

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
pub struct WakeupsFeed {
    pub days: u32,
    pub total: u32,
    #[serde(default)]
    pub total_24h: Option<u32>,
    pub max_hour: u32,
    pub tz_offset: i32,
    pub heatmap: Vec<WakeHeatmapDay>,
    pub events: Vec<WakeRecord>,
    pub next_before: String,
    pub has_more: bool,
}

pub fn wakeups(project: &str, tz_offset: i32, before: Option<&str>, limit: usize) -> Result<WakeupsFeed> {
    let mut path = format!("/v1/projects/{project}/wakeups?tz_offset={tz_offset}&limit={limit}");
    if let Some(cursor) = before.filter(|s| !s.is_empty()) {
        path.push_str(&format!("&before={cursor}&heatmap=0"));
    }
    Ok(serde_json::from_value(call("GET", &path, None)?)?)
}

/// FEN-1322: a project's monitors as the Monitors tab lists them: each
/// one's health and last check as the cloud's supervisor stored them, with
/// what the owner agent declared about it (`faces`) and when it last woke
/// Fennec (`ledger`), both by name.
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct MonitorFeed {
    #[serde(rename = "ingestions")]
    pub monitors: Vec<MonitorStatus>,
    pub ledger: std::collections::BTreeMap<String, MonitorLedger>,
    pub faces: std::collections::BTreeMap<String, MonitorFace>,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct MonitorStatus {
    pub name: String,
    pub title: String,
    /// starting, ok, degraded, down or suspicious.
    pub health: String,
    /// Why it is not ok, in a few words.
    pub reason: String,
    /// How often it checks (Go's duration: nanoseconds).
    pub cadence: u64,
    /// When the check under way began (RFC 3339; zero or empty: idle).
    pub running: String,
    pub last: Option<MonitorBeat>,
}

/// A monitor's latest check.
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct MonitorBeat {
    pub at: String,
    pub ok: bool,
    pub error: String,
}

/// What the owner agent declared: what it watches, and its state (only an
/// `active` one is running). Built-in routines have none.
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct MonitorFace {
    pub what: String,
    pub state: String,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct MonitorLedger {
    /// When it last woke Fennec (RFC 3339; empty: never).
    pub last_fired: String,
}

pub fn monitors(project: &str) -> Result<MonitorFeed> {
    Ok(serde_json::from_value(call("GET", &format!("/v1/projects/{project}/ingestions"), None)?)?)
}

/// Stops a monitor for good: the cloud retires it at once, so it leaves the
/// list and the owner agent does not start the same one again.
pub fn delete_monitor(project: &str, name: &str, author: &str) -> Result<()> {
    call("POST", &format!("/v1/projects/{project}/ingestions/{name}/stop"), Some(json!({"author": author})))?;
    Ok(())
}

/// The agents that can start on the cloud computer (`/v1/agents`, the
/// composer's list, FEN-145), in the board's order: what a project can
/// pick from (FEN-491).
pub fn ready_agents() -> Result<Vec<String>> {
    let value = call("GET", "/v1/agents", None)?;
    Ok(value["agents"]
        .as_array()
        .map(|a| a.iter().filter_map(|x| x["agent"].as_str().map(str::to_owned)).collect())
        .unwrap_or_default())
}

/// FEN-1363: extracts launchable agent IDs from Fenbase `agents.list`
/// (installed on the server or configured to run locally; falls back to all
/// listed CLI agents when none are ready yet).
fn parse_fenbase_agents(value: &Value) -> Vec<String> {
    let Some(rows) = value.as_array() else {
        return Vec::new();
    };
    let ready: Vec<String> = rows
        .iter()
        .filter(|row| row["installed"] == true || row["location"].as_str() == Some("local"))
        .filter_map(|row| row["id"].as_str().filter(|id| !id.is_empty()).map(str::to_owned))
        .collect();
    if !ready.is_empty() {
        return ready;
    }
    rows.iter()
        .filter_map(|row| row["id"].as_str().filter(|id| !id.is_empty()).map(str::to_owned))
        .collect()
}

/// FEN-1363: reads launchable agents from the active Fenbase context.
pub fn fenbase_agents() -> Result<Vec<String>> {
    let value = crate::control::call("fenbase.call", json!({"op": "agents.list", "params": {}}))?;
    Ok(parse_fenbase_agents(&value))
}

#[cfg(test)]
mod fenbase_board_tests {
    use serde_json::json;

    #[test]
    fn start_fenbase_session_params_bind_backend_and_runtime() {
        assert_eq!(
            super::start_fenbase_session_params("codex", "fenbase-dev", "launch-1"),
            json!({
                "backend": "fenbase",
                "expected_runtime_id": "fenbase:fenbase-dev",
                "agent": "codex",
                "project": "",
                "model": "",
                "message": "",
                "request_id": "launch-1"
            })
        );
    }

    #[test]
    fn every_launch_gets_its_own_request_id() {
        assert_ne!(super::launch_request_id(), super::launch_request_id());
    }

    #[test]
    fn parse_fenbase_agents_prefers_installed_or_local_and_falls_back() {
        let mixed = json!([
            {"id": "codex", "installed": true, "location": "cloud"},
            {"id": "claude", "installed": false, "location": "local"},
            {"id": "pi", "installed": false, "location": "cloud"}
        ]);
        assert_eq!(super::parse_fenbase_agents(&mixed), vec!["codex", "claude"]);

        let none_ready = json!([
            {"id": "codex", "installed": false, "location": "cloud"},
            {"id": "claude", "installed": false, "location": "cloud"}
        ]);
        assert_eq!(super::parse_fenbase_agents(&none_ready), vec!["codex", "claude"]);
    }
}
