//! FEN-291: a project's channel with its owner agent. It is not an agent
//! session: the person posts into an asynchronous channel kept on the cloud
//! computer, and each message (or burst of them) wakes a fresh owner agent
//! there, which answers in the channel and files or steers the project's
//! threads. Messages posted while it works interrupt it. The page
//! long-polls the channel while its project is shown.
//!
//! FEN-298: there is no separate Main page any more. Every project has its
//! own channel and owner agent, shown in the middle of the project page
//! whenever no thread is open there.
use super::request_attachments::{main_draft, MAIN_DRAFT};
use super::thread_refs;
use super::*;

pub(crate) struct MainState {
    forms: std::cell::RefCell<std::collections::HashMap<(String, u64), forms::FormDraft>>,
    /// FEN-585: optimistic proposal state while its POST is in flight, so a
    /// concurrent channel poll cannot flash Approve/Reject buttons back.
    pub(super) proposal_in_flight: std::collections::HashMap<(String, u64), String>,
    /// FEN-585: confirmed non-pending proposal states returned by the board,
    /// fenced against a stale poll that started before the POST finished.
    pub(super) proposal_decided: std::collections::HashMap<(String, u64), board::WatcherProposal>,
    /// FEN-585: short localized failure hint shown inline when deciding a
    /// proposal fails instead of silently rolling back.
    pub(super) proposal_errors: std::collections::HashMap<(String, u64), String>,
    /// The project whose channel this is (FEN-298).
    pub(super) project: Option<String>,
    pub(super) channel: board::MainChannel,
    pub(super) loaded: bool,
    pub(crate) input: Entity<TextareaState>,
    /// Messages on their way to the board, shown faded until it has them.
    pending: Vec<PendingMain>,
    /// The project a poll loop is reading (it ends when the project is
    /// left), and that loop's generation: a loop whose generation is no
    /// longer current stops.
    pub(super) polling: Option<String>,
    pub(super) poll_gen: u64,
    pub(super) scroll: ScrollHandle,
    /// The newest message id the list was scrolled to.
    seen: u64,
    /// The channel shown, as the key of its draft (FEN-294): its unsent text
    /// here and in the saved state, its images in `Drafts` under the same key.
    /// One per project since FEN-298 (`main_draft`); switching calls
    /// `switch_channel` so each keeps its draft.
    pub(super) key: String,
    /// FEN-312: each project's newest owner-agent message as last polled,
    /// and the newest one the person has seen (saved). A project whose head
    /// is past what was seen shows the unread dot in the sidebar; it
    /// replaced the "thread finished" toast.
    heads: std::collections::HashMap<String, u64>,
    /// FEN-550 / FEN-688: each project's newest notifying owner-agent message
    /// id and notify_rev seen by this desktop session. First observation records
    /// without chiming.
    notified: std::collections::HashMap<String, (u64, u64)>,
    /// FEN-318: each project's newest message as last polled (`MainHead`'s
    /// preview), the sidebar row's second line.
    previews: std::collections::HashMap<String, (u64, String, String)>,
    pub(super) read: std::collections::BTreeMap<String, u64>,
    /// Unsent text of the channels not shown, by key.
    drafts: std::collections::BTreeMap<String, String>,
    /// FEN-322: the channels read this session that aren't shown, by
    /// project, with where each was scrolled. Coming back shows one at
    /// once; only what is newer is read then.
    pub(super) kept: std::collections::HashMap<String, KeptChannel>,
    /// FEN-582: the channel shown was hydrated from the local disk cache and
    /// has not yet completed its first server refresh this session.
    pub(super) from_disk: bool,
    /// FEN-582: last channel stamp written to the disk cache per project for
    /// the current board scope, to avoid redundant disk writes.
    disk_saved_stamp: std::collections::HashMap<String, String>,
    /// FEN-582: board scope for which the one-shot uncached-project prewarm
    /// has already been scheduled.
    prewarmed_scope: Option<board::Scope>,
    /// A channel came back scrolled up (FEN-322): the read that catches it
    /// up doesn't move the list.
    hold_scroll: bool,
    /// FEN-997: set when `switch_project` restores a scrolled-up offset and
    /// cleared in `main_jump_watch` after the first layout updates `max_offset`.
    /// Prevents stale `max_offset` checks in render from jumping to the bottom
    /// even if `show_main` clears `hold_scroll` before the first frame paints.
    scroll_layout_pending: std::rc::Rc<std::cell::Cell<bool>>,
    /// FEN-336: whether the last frame drew the typing bubble (or FEN-609's
    /// agent readiness notice). When it appears with the list at the bottom,
    /// the list scrolls to show it whole (it comes without a new message, which
    /// is what scrolls).
    typing_shown: std::cell::Cell<bool>,
    /// FEN-609: whether any cloud agent/model is configured, from `state.get`.
    pub(super) agent_readiness: readiness::AgentReadiness,
    agent_readiness_polling: bool,
    /// FEN-344: the messages rising into place now (`enter`).
    entering: std::cell::RefCell<enter::Entering>,
    #[cfg(test)]
    motion_time: Option<std::time::Instant>,
    /// FEN-382: the list gliding down to a new message (`follow`).
    follow: std::cell::Cell<Option<follow::Follow>>,
    /// FEN-404: the scroll-to-bottom button, shared with the canvas that
    /// decides after layout whether it shows (`jump`).
    jump: std::rc::Rc<std::cell::Cell<jump::Jump>>,
    /// FEN-428: the composer's height easing to what its content needs,
    /// shared with the canvas that measures it after layout (`grow`).
    pub(super) grow: std::rc::Rc<std::cell::Cell<grow::Grow>>,
    /// FEN-428: the composer's height as drawn this frame (`None`: its
    /// natural height), and as it was when the list last laid out. When
    /// they differ the list's bottom edge moved.
    pub(super) composer_drawn: std::cell::Cell<Option<f32>>,
    list_saw_composer: std::cell::Cell<Option<f32>>,
    /// FEN-416: where in the scrollbar's thumb a drag holds it, while one
    /// runs (`scrollbar`).
    scrollbar_grab: std::rc::Rc<std::cell::Cell<Option<f32>>>,
    /// FEN-344: this channel has had its first read since it was shown, so
    /// what a read adds is new (it rises) rather than history.
    live: bool,
    /// FEN-358: an earlier page is being read (the spinner at the top).
    loading_older: bool,
    /// FEN-364: the first read of the channel shown failed (the cloud
    /// computer isn't ready yet, as for ~40 s after a restart onto a new
    /// build); the page says so instead of staying blank while it retries.
    load_failed: bool,
    /// FEN-358: what was at the top of the view when an earlier page came
    /// in, as (child index, its top's distance from the view's top); the
    /// next frame puts it back there.
    older_anchor: std::cell::Cell<Option<(usize, Pixels)>>,
    /// FEN-358: the rows the last frame drew, so a frame knows whether the
    /// scroll handle's layout is the list it is drawing.
    rows_drawn: std::cell::Cell<usize>,
    /// FEN-368: each message's links and review items as last worked out.
    derived: std::cell::RefCell<derived::DerivedCache>,
    /// FEN-452: which messages are far from the view (built as spacers).
    cull: std::cell::RefCell<cull::Cull>,
    /// FEN-366: the message the next one replies to (a quote reply, like
    /// Grok Bot's): shown above the box until it is sent or cancelled.
    pub(super) replying: Option<board::MainQuote>,
    /// FEN-432: a message jumped to (a quote, FEN-312's session page
    /// title): the list glides to it, then its row lights up and fades.
    seek: std::cell::Cell<Option<seek::Seek>>,
    /// FEN-366: a quoted message not loaded yet, looked for in earlier pages.
    seeking: Option<u64>,
    /// FEN-384: this wait for a first read; a new one replays the waiting
    /// state's fade in (`waiting.rs`).
    pub(super) wait_episode: u64,
    /// FEN-785: a channel being opened or switched to, timed until its
    /// messages show (telemetry's channel_open and project_switch).
    opening: Option<crate::telemetry::OpSpan>,
    /// FEN-1041: timed from opening/switching until fresh server data shows
    /// (or the first server read fails/times out), carrying `cache_hit` or
    /// `cache_miss`.
    refreshing: Option<crate::telemetry::OpSpan>,
    /// FEN-384: the waiting state was drawn during this wait.
    wait_shown: std::cell::Cell<bool>,
    /// FEN-384: the first read came in after a wait: when, how visible the
    /// waiting state was then, and whether it said "connecting". It fades
    /// out over the messages fading in.
    reveal: Option<(std::time::Instant, f32, bool)>,
    /// FEN-384 (preview only, `main-wait:` shots): reads are held back so
    /// the waiting state stays, and the last one is kept for `reveal`.
    pub(super) preview_hold: bool,
    pub(super) preview_held: Option<board::MainChannel>,
    /// FEN-698: daily-summary messages whose collapsed reopen list is expanded.
    pub(super) reopen_expanded: std::collections::HashSet<(String, u64)>,
}

/// FEN-358: an earlier page is read when the view's top is this close to
/// the list's.
const OLDER_NEAR: f32 = 600.0;
/// FEN-406: how tall the fade over the bottom of the message list is.
pub(super) const LIST_FADE: f32 = 20.0;

/// A channel left for another project (FEN-322), as it was shown.
pub(crate) struct KeptChannel {
    pub(super) channel: board::MainChannel,
    pending: Vec<PendingMain>,
    seen: u64,
    /// The list's offset, or None when it was at the bottom (it is again,
    /// whatever came in meanwhile).
    offset: Option<Pixels>,
    /// FEN-366: the reply being written there, if any.
    replying: Option<board::MainQuote>,
    /// FEN-582: hydrated from disk cache, awaiting first server refresh.
    pub(super) from_disk: bool,
    /// FEN-676: measured item heights and parsed Markdown kept across project
    /// switches so returning to this channel culls off-screen messages on the
    /// first frame.
    cull: cull::Cull,
    derived: derived::DerivedCache,
}

/// A message on its way, with the images pasted into it (FEN-294).
///
/// FEN-324: it shows from the moment Send is pressed. The POST's answer
/// is the board's own copy (`sent`), so the bubble turns solid right then
/// instead of waiting for the long-poll to bring the channel back (which
/// took seconds from a Mac). It stays here until the channel itself holds
/// that id: putting it into `channel` early would leave a gap before it,
/// and FEN-322's delta read (`after` = the newest id) would skip that gap.
/// A failed send stays as a "Not sent" bubble with Retry and Edit, so the
/// text and images are never lost.
#[derive(serde::Serialize, serde::Deserialize)]
pub(super) struct PendingMain {
    #[serde(default)]
    client_message_id: String,
    token: u64,
    body: String,
    images: Vec<board::Attachment>,
    /// The channel's `next` when it was sent: an unconfirmed message can
    /// only be one with this id or later (an older one with the same text
    /// isn't it).
    floor: u64,
    sent: Option<board::MainMessage>,
    failed: Option<String>,
    /// When the board's answer came: the faded bubble eases to solid from
    /// then (glide's fade curve and length).
    #[serde(skip)]
    confirmed: Option<std::time::Instant>,
    /// FEN-366: the message it replies to.
    quote: Option<board::MainQuote>,
}

impl PendingMain {
    /// Its row's key: the board's id once sent (FEN-324), so the stored
    /// copy replaces it without a jump.
    fn row_key(&self) -> String {
        match &self.sent {
            Some(m) => m.id.to_string(),
            None => format!("pending-{}", self.token),
        }
    }

    fn is(&self, m: &board::MainMessage) -> bool {
        if let Some(sent) = &self.sent {
            return sent.id == m.id;
        }
        if !self.client_message_id.is_empty() && !m.client_message_id.is_empty() {
            return self.client_message_id == m.client_message_id;
        }
        self.failed.is_none()
            && m.id >= self.floor
            && self.body.trim() == m.body.trim()
            && self.images.len() == m.attachments.len()
            && self.images.iter().zip(&m.attachments).all(|(a, b)| a.id == b.id)
    }
}

/// How opaque a message on its way is drawn until the board has it (FEN-324).
const PENDING_OPACITY: f32 = 0.55;

static PENDING_TOKEN: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(1);

impl MainState {
    fn motion_now(&self) -> std::time::Instant {
        #[cfg(test)]
        if let Some(now) = self.motion_time {
            return now;
        }
        std::time::Instant::now()
    }

    pub(super) fn new(window: &mut Window, cx: &mut Context<FennecWindow>) -> Self {
        let input = cx.new(|cx| {
            TextareaState::new(window, cx)
                .auto_grow(1, 10)
                .submit_on_enter(true)
                .placeholder(t("main_placeholder"))
        });
        Self {
            forms: Default::default(),
            proposal_in_flight: Default::default(),
            proposal_decided: Default::default(),
            proposal_errors: Default::default(),
            channel: board::MainChannel::default(),
            loaded: false,
            input,
            pending: Vec::new(),
            project: None,
            polling: None,
            poll_gen: 0,
            scroll: ScrollHandle::new(),
            seen: 0,
            key: super::request_attachments::MAIN_DRAFT.to_owned(),
            drafts: Default::default(),
            heads: Default::default(),
            notified: Default::default(),
            previews: Default::default(),
            read: Default::default(),
            kept: Default::default(),
            from_disk: false,
            disk_saved_stamp: Default::default(),
            prewarmed_scope: None,
            hold_scroll: false,
            scroll_layout_pending: std::rc::Rc::new(std::cell::Cell::new(false)),
            typing_shown: std::cell::Cell::new(false),
            agent_readiness: readiness::AgentReadiness::ReadyOrUnknown,
            agent_readiness_polling: false,
            entering: Default::default(),
            #[cfg(test)]
            motion_time: None,
            follow: std::cell::Cell::new(None),
            jump: Default::default(),
            grow: Default::default(),
            composer_drawn: std::cell::Cell::new(None),
            list_saw_composer: std::cell::Cell::new(None),
            scrollbar_grab: Default::default(),
            live: false,
            loading_older: false,
            load_failed: false,
            older_anchor: std::cell::Cell::new(None),
            rows_drawn: std::cell::Cell::new(0),
            derived: Default::default(),
            cull: Default::default(),
            replying: None,
            seek: std::cell::Cell::new(None),
            seeking: None,
            wait_episode: 0,
            opening: None,
            refreshing: None,
            wait_shown: std::cell::Cell::new(false),
            reveal: None,
            preview_hold: false,
            preview_held: None,
            reopen_expanded: Default::default(),
        }
    }

    pub(super) fn capture_cull(&self) {
        self.cull.borrow_mut().capture(&self.scroll);
    }

    /// FEN-322: shows another project's channel. The one shown is kept with
    /// its scroll position; the other comes back as it was left, else from the
    /// per-scope disk cache (FEN-582), else starts empty until its first read.
    /// Its draft too (`switch_channel`).
    pub(super) fn switch_project(
        &mut self,
        project: &str,
        scope: Option<&board::Scope>,
        window: &mut Window,
        cx: &mut App,
    ) {
        // FEN-436: from one project to another, the new one fades in.
        if self.project.is_some() {
            super::screen_motion::project_switched();
        }
        let (op, fresh_op) = if self.project.is_some() {
            ("project_switch", "project_switch_fresh")
        } else {
            ("channel_open", "channel_open_fresh")
        };
        self.opening = crate::telemetry::begin_op(op);
        self.switch_channel(main_draft(project), window, cx);
        if let Some(old) = self.project.take().filter(|_| self.loaded) {
            self.cull.borrow_mut().capture(&self.scroll);
            let offset = self.scroll.offset().y;
            let bottom = offset <= -self.scroll.max_offset().y + px(2.0);
            self.kept.insert(
                old,
                KeptChannel {
                    channel: std::mem::take(&mut self.channel),
                    pending: std::mem::take(&mut self.pending),
                    seen: self.seen,
                    offset: (!bottom).then_some(offset),
                    replying: self.replying.take(),
                    from_disk: self.from_disk,
                    cull: self.cull.take(),
                    derived: self.derived.take(),
                },
            );
        }
        self.seek.set(None);
        // FEN-344: what came in meanwhile shows in place, it doesn't rise.
        self.live = false;
        self.entering.get_mut().clear();
        self.follow.set(None);
        // FEN-404: the next layout decides whether the button shows here.
        self.jump.set(jump::Jump::default());
        // FEN-428: another draft: the composer takes its height at once.
        self.grow.set(grow::Grow::default());
        // FEN-358: a page on its way for the old channel is dropped.
        self.loading_older = false;
        self.older_anchor.set(None);
        self.load_failed = false;
        self.reveal = None;
        // FEN-366: a reply being written stays with its channel.
        self.replying = None;
        self.seeking = None;
        match self.kept.remove(project) {
            Some(kept) => {
                self.replying = kept.replying;
                self.channel = kept.channel;
                self.pending = kept.pending;
                self.seen = kept.seen;
                self.loaded = true;
                self.from_disk = kept.from_disk;
                self.hold_scroll = kept.offset.is_some();
                self.scroll_layout_pending.set(kept.offset.is_some());
                *self.cull.get_mut() = kept.cull;
                *self.derived.get_mut() = kept.derived;
                match kept.offset {
                    Some(y) => {
                        self.cull.get_mut().restore(cull::Restore::Offset(f32::from(y)));
                        self.scroll.set_offset(point(px(0.0), y));
                    }
                    None => {
                        self.cull.get_mut().restore(cull::Restore::Bottom);
                        self.scroll.scroll_to_bottom();
                    }
                }
            }
            None => {
                *self.cull.get_mut() = cull::Cull::default();
                *self.derived.get_mut() = derived::DerivedCache::default();
                if let Some(cached) = scope.and_then(|s| disk_cache::load_project(&s.0, project)) {
                    let seen = cached.last_id();
                    self.channel = cached;
                    self.pending.clear();
                    self.seen = seen;
                    self.loaded = true;
                    self.from_disk = true;
                    self.hold_scroll = false;
                    self.scroll_layout_pending.set(false);
                    self.scroll.scroll_to_bottom();
                } else {
                    self.channel = board::MainChannel::default();
                    self.pending.clear();
                    self.seen = 0;
                    self.loaded = false;
                    self.from_disk = false;
                    self.hold_scroll = false;
                    self.scroll_layout_pending.set(false);
                    self.scroll.scroll_to_bottom();
                    self.begin_wait();
                }
            }
        }
        if self.pending.is_empty() {
            if let Some(scope) = scope {
                self.pending = disk_cache::load_pending(&scope.0, project);
                let restored = !self.pending.is_empty();
                for pending in &mut self.pending {
                    pending.token = PENDING_TOKEN.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
                    if pending.sent.is_none() {
                        pending.failed = Some(t("main_not_sent").to_string());
                    }
                }
                self.pending.retain(|pending| !self.channel.messages.iter().any(|message| pending.is(message)));
                if restored {
                    if let Err(error) = disk_cache::save_pending(&scope.0, project, &self.pending) {
                        tracing::warn!("save restored pending messages: {error:#}");
                    }
                }
            }
        }
        self.project = Some(project.to_owned());
        let cache_step = if self.loaded { "cache_hit" } else { "cache_miss" };
        self.refreshing = crate::telemetry::begin_op_with_step(fresh_op, Some(cache_step));
        if self.loaded {
            self.opened(Ok(()));
        }
    }

    /// FEN-785: the channel being opened shows (or failed to load).
    pub(super) fn opened(&mut self, result: Result<(), &anyhow::Error>) {
        if let Some(span) = self.opening.take() {
            crate::telemetry::finish_op(span, result);
        }
    }

    /// FEN-1041: the first server refresh after opening or switching finished
    /// (shown on screen, or failed/timed out).
    pub(super) fn refreshed(&mut self, result: Result<(), &anyhow::Error>) {
        if let Some(span) = self.refreshing.take() {
            crate::telemetry::finish_op(span, result);
        }
    }

    /// FEN-384: a new wait for a first read starts.
    pub(super) fn begin_wait(&mut self) {
        self.wait_episode += 1;
        self.wait_shown.set(false);
        self.reveal = None;
    }

    /// FEN-358: an earlier page in front of the channel, with what is at
    /// the top of the view kept there (the next frame scrolls by what was
    /// added). Child 0 is the spinner row, so the anchor is a message's.
    pub(super) fn put_older(&mut self, page: board::MainChannel) {
        // FEN-620: child 1 is usually the first message's time divider (the
        // first row has one). A page close in time takes it away, and an
        // anchor on it lands one item too far up: the view dropped by about
        // a message. Child 2 (the first message, or what follows it) stays.
        let mut ix = self.scroll.top_item().max(1);
        if ix == 1 && self.scroll.bounds_for_item(2).is_some() {
            ix = 2;
        }
        if let Some(b) = self.scroll.bounds_for_item(ix) {
            let from_top = b.top() + self.scroll.offset().y - self.scroll.bounds().top();
            self.older_anchor.set(Some((ix, from_top)));
        }
        self.channel.prepend(page);
    }

    /// A board switch: the other board's heads and what was read there.
    pub(super) fn reset_unread(&mut self, read: std::collections::BTreeMap<String, u64>) {
        self.forms.borrow_mut().clear();
        // FEN-322: the channels kept are that board's too.
        self.kept.clear();
        self.from_disk = false;
        self.disk_saved_stamp.clear();
        self.prewarmed_scope = None;
        self.heads.clear();
        self.notified.clear();
        self.previews.clear();
        self.read = read;
        self.opening = None;
        self.refreshing = None;
    }

    /// FEN-550: records `notify` (the newest notifying owner-agent message id)
    /// for `project` and returns true only when it advances past a previously
    /// observed baseline (never on first load).
    pub(super) fn note_notify(&mut self, project: &str, notify: u64) -> bool {
        self.note_notify_rev(project, notify, 0)
    }

    /// FEN-688: records `(notify_id, notify_rev)` for `project` and returns
    /// true only when either advances past the previously observed baseline.
    pub(super) fn note_notify_rev(&mut self, project: &str, notify: u64, notify_rev: u64) -> bool {
        if let Some(prev) = self.notified.get_mut(project) {
            let advanced = notify > prev.0 || notify_rev > prev.1;
            if advanced {
                prev.0 = prev.0.max(notify);
                prev.1 = prev.1.max(notify_rev);
                return true;
            }
            return false;
        }
        self.notified.insert(project.to_owned(), (notify, notify_rev));
        false
    }

    /// Every channel's unsent text, the shown one's from its box.
    pub(super) fn drafts_with_current(&self, cx: &App) -> std::collections::BTreeMap<String, String> {
        let mut all = self.drafts.clone();
        all.insert(self.key.clone(), self.input.read(cx).value().to_string());
        all.retain(|_, v| !v.trim().is_empty());
        all
    }

    /// Puts saved drafts back (a restart, or another cloud computer's).
    pub(super) fn restore_drafts(
        &mut self,
        mut saved: std::collections::BTreeMap<String, String>,
        window: &mut Window,
        cx: &mut App,
    ) {
        let text = saved.remove(&self.key).unwrap_or_default();
        self.input.update(cx, |s, cx| set_draft(s, text, window, cx));
        self.drafts = saved;
    }

    /// Shows another channel's box: the text typed here is kept for when
    /// this channel comes back. The board-wide channel's draft of before
    /// FEN-298 goes to the first project shown.
    pub(super) fn switch_channel(&mut self, key: String, window: &mut Window, cx: &mut App) {
        if key == self.key {
            return;
        }
        self.forms.borrow_mut().retain(|_, draft| !draft.sensitive);
        let text = self.input.read(cx).value().to_string();
        let old = std::mem::replace(&mut self.key, key);
        let legacy = self.drafts.remove(MAIN_DRAFT);
        let next = self.drafts.remove(&self.key).filter(|t| !t.trim().is_empty());
        let next = if old == MAIN_DRAFT {
            next.or(Some(text).filter(|t| !t.trim().is_empty()))
        } else {
            self.drafts.insert(old, text);
            next.or(legacy)
        };
        self.input.update(cx, |s, cx| set_draft(s, next.unwrap_or_default(), window, cx));
    }
}

/// FEN-989: a draft put back in the message box keeps the cursor after it,
/// so typing goes on from where the person stopped. `set_value` puts a
/// multi-line box's cursor at the start.
pub(super) fn set_draft(input: &mut TextareaState, text: String, window: &mut Window, cx: &mut Context<TextareaState>) {
    let end = text.len();
    input.set_value(text, window, cx);
    input.set_selected_range(end..end, cx);
}

impl FennecWindow {
    pub(super) fn main_subscription(input: &Entity<TextareaState>, window: &mut Window, cx: &mut Context<Self>) -> Subscription {
        cx.subscribe_in(input, window, |this, _, ev: &InputEvent, window, cx| match ev {
            InputEvent::PressEnter { shift: false, .. } => this.send_main(window, cx),
            InputEvent::Change => cx.notify(),
            _ => {}
        })
    }

    /// FEN-312: scroll the channel to the newest message about a thread
    /// (the owner agent's, else the event line) and highlight it; false when
    /// the channel says nothing about it. FEN-316: a Sessions card opens the
    /// thread's modal instead; this is where a session page's title leads.
    pub(super) fn focus_channel_thread(&mut self, number: u64, cx: &mut Context<Self>) -> bool {
        let Some(project) = self.channel_project().map(str::to_owned) else { return false };
        let key = self.projects.iter().find(|p| p.id == project).map(|p| p.key.clone()).unwrap_or_default();
        let id = channel_message_about(&self.main.channel.messages, &key, number);
        let Some(id) = id else { return false };
        self.seek_message(id, cx);
        true
    }

    /// FEN-312: whether a project's owner agent wrote since the person last
    /// looked at its channel.
    pub(super) fn main_unread(&self, project: &str) -> bool {
        if self.channel_project() == Some(project) {
            return false;
        }
        match (self.main.heads.get(project), self.main.read.get(project)) {
            (Some(head), Some(read)) => head > read,
            _ => false,
        }
    }

    pub(super) fn main_preview(&self, project: &str) -> Option<String> {
        self.main.previews.get(project)
            .filter(|(_, body, notice)| !body.is_empty() && !matches!(notice.as_str(), "reply_failed" | "reply_retrying"))
            .map(|(_, body, notice)| match notice.as_str() {
                // FEN-983: the board keeps this notice's English fallback body;
                // the sidebar shows it in the app's language like the channel.
                "agent_sign_in" => crate::i18n::t("channel_sign_in_agent_hint"),
                _ => body.clone(),
            })
    }

    #[cfg(test)]
    pub(super) fn update_main_preview(&mut self, project: &str, next: u64, body: &str) -> bool {
        self.update_main_preview_notice(project, next, body, "")
    }

    pub(super) fn update_main_preview_notice(&mut self, project: &str, next: u64, body: &str, notice: &str) -> bool {
        if self.main.previews.get(project).is_some_and(|(current, _, _)| *current > next) {
            return false;
        }
        let preview = (next, body.trim().chars().take(200).collect::<String>(), notice.to_owned());
        if self.main.previews.get(project) == Some(&preview) {
            return false;
        }
        self.main.previews.insert(project.to_owned(), preview);
        true
    }

    /// FEN-312: follows every project's channel head, for the unread dots.
    /// FEN-468: one held call (`board::main_heads`) answered when a head
    /// changes, instead of each project's head every 10 s; a cloud computer
    /// without it is read the old way.
    pub(super) fn follow_main_heads(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        const HEADS_WAIT: Duration = Duration::from_secs(20);
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let mut since: Option<(board::Scope, String)> = None;
            loop {
                let Ok(Some((scope, projects))) = this.update(cx, |this, _| {
                    this.board_scope.clone().map(|s| (s, this.projects.iter().map(|p| p.id.clone()).collect::<Vec<_>>()))
                }) else {
                    if this.update(cx, |_, _| ()).is_err() {
                        return;
                    }
                    cx.background_executor().timer(Duration::from_secs(10)).await;
                    continue;
                };
                let read_scope = scope.clone();
                let stamp = since.as_ref().filter(|(s, _)| *s == scope).map(|(_, stamp)| stamp.clone()).unwrap_or_default();
                let (heads, next) = cx
                    .background_spawn(async move {
                        scope.run(|| {
                            if let Ok(all) = board::main_heads(&stamp, HEADS_WAIT) {
                                let heads = all.heads.into_iter().filter(|(p, _)| projects.contains(p)).collect::<Vec<_>>();
                                return (heads, Some(all.stamp));
                            }
                            let heads = projects
                                .into_iter()
                                .filter_map(|p| board::main_head(&p).ok().map(|h| (p, h)))
                                .collect::<Vec<_>>();
                            (heads, None)
                        })
                    })
                    .await;
                let alive = this.update(cx, |this, cx| {
                    if this.board_scope.as_ref() != Some(&read_scope) {
                        return;
                    }
                    let mut changed = false;
                    let mut play_notify: Option<(String, u64)> = None;
                    let shown = this.channel_project().map(str::to_owned);
                    for (p, head) in heads {
                        changed |= this.update_main_preview_notice(&p, head.next, &head.preview, &head.notice);
                        let agent = head.agent;
                        // A project seen for the first time starts read.
                        let read = this.main.read.entry(p.clone()).or_insert(agent);
                        if shown.as_deref() == Some(p.as_str()) && *read < agent {
                            *read = agent;
                        }
                        if this.main.note_notify_rev(&p, head.notify, head.notify_rev) {
                            play_notify = Some((p.clone(), head.notify.max(head.notify_rev)));
                        }
                        if this.main.heads.insert(p, agent) != Some(agent) {
                            changed = true;
                        }
                    }
                    if let Some((project, message_id)) = play_notify {
                        this.play_notify_sound(&project, message_id, std::time::Instant::now());
                    }
                    if changed {
                        cx.notify();
                    }
                });
                if alive.is_err() {
                    return;
                }
                match next {
                    // The held call returns when something changed or its
                    // wait ran out: ask again at once.
                    Some(stamp) => since = Some((read_scope, stamp)),
                    None => {
                        since = None;
                        cx.background_executor().timer(Duration::from_secs(10)).await;
                    }
                }
            }
        }));
    }

    /// The project whose channel the window shows: the project page's
    /// (FEN-316: always its channel; threads open in the session modal).
    pub(super) fn channel_project(&self) -> Option<&str> {
        match &self.route {
            Some(Route::Project(id)) => Some(id),
            _ => None,
        }
    }

    /// FEN-298: the project's channel, with the cursor in its box.
    pub(super) fn show_channel(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if let Some(Route::Project(id)) = self.route.clone() {
            self.open_main(id, window, cx);
        }
        cx.notify();
    }

    /// Shows a project's channel with the cursor in its box.
    /// The project shown again goes to the newest message; another one
    /// comes back where it was left (FEN-322, `switch_project`).
    pub(super) fn open_main(&mut self, project: String, window: &mut Window, cx: &mut Context<Self>) {
        let again = self.main.project.as_deref() == Some(project.as_str());
        self.sync_main(project, window, cx);
        self.refresh_agent_readiness(cx);
        self.main.input.read(cx).focus_handle(cx).focus(window, cx);
        if again {
            self.main.follow.set(None);
            self.main.scroll.scroll_to_bottom();
            if self.main.loaded {
                self.main.cull.borrow_mut().restore(cull::Restore::Bottom);
            }
        }
    }

    /// FEN-582: preloads persisted per-scope channel snapshots into memory so
    /// switching projects after a restart shows cached history immediately
    /// without waiting for the cloud board or displaying "Loading messages...".
    pub(super) fn preload_main_disk_cache(
        &mut self,
        scope: board::Scope,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if crate::preview::active() {
            return;
        }
        let scope_id = scope.0.clone();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let loaded = cx
                .background_spawn(async move { disk_cache::load_scope(&scope_id) })
                .await;
            if loaded.is_empty() {
                return;
            }
            let _ = this.update(cx, |this, cx| {
                if this.board_scope.as_ref() != Some(&scope) {
                    return;
                }
                let mut changed = false;
                for (project, mut channel) in loaded {
                    channel.messages.retain(|message| !agenda_event(message));
                    if let Some(message) = channel
                        .messages
                        .iter()
                        .filter(|m| !m.system && !m.body.trim().is_empty())
                        .max_by_key(|m| m.id)
                    {
                        let notice = if message.agent && message.author == "owner" { &message.notice } else { "" };
                        changed |= this.update_main_preview_notice(&project, channel.next, &message.body, notice);
                    }
                    let stamp = channel.stamp();
                    this.main.disk_saved_stamp.entry(project.clone()).or_insert(stamp);
                    if this.main.project.as_deref() == Some(project.as_str()) {
                        if !this.main.loaded {
                            let seen = channel.last_id();
                            this.main.channel = channel;
                            this.main.seen = seen;
                            this.main.loaded = true;
                            this.main.from_disk = true;
                            this.main.load_failed = false;
                            if let Some(span) = &mut this.main.refreshing {
                                span.set_step("cache_hit");
                            }
                            this.main.opened(Ok(()));
                            this.main.hold_scroll = false;
                            this.main.scroll.scroll_to_bottom();
                            changed = true;
                        }
                    } else if !this.main.kept.contains_key(&project) {
                        let seen = channel.last_id();
                        this.main.kept.insert(
                            project,
                            KeptChannel {
                                channel,
                                pending: Vec::new(),
                                seen,
                                offset: None,
                                replying: None,
                                from_disk: true,
                                cull: Default::default(),
                                derived: Default::default(),
                            },
                        );
                    }
                }
                if changed {
                    cx.notify();
                }
            });
        }));
    }

    /// FEN-582: one-shot background prewarm for projects in this scope that do
    /// not yet have a cached page in memory or on disk. Runs at most once per
    /// scope (zero periodic polling or idle CPU) so even a newly added project
    /// or first launch after upgrade switches without "Loading messages...".
    pub(super) fn warm_uncached_main_channels(&mut self, cx: &mut Context<Self>) {
        if cfg!(test) || crate::shot::background() || crate::preview::active() {
            return;
        }
        let Some(scope) = self.board_scope.clone() else {
            return;
        };
        if self.projects.is_empty() || self.main.prewarmed_scope.as_ref() == Some(&scope) {
            return;
        }
        self.main.prewarmed_scope = Some(scope.clone());
        self._tasks.push(cx.spawn(async move |this, cx| {
            // Let the active project's initial fetch and disk preload go first.
            cx.background_executor().timer(Duration::from_millis(500)).await;
            let Ok(missing) = this.update(cx, |this, _| {
                if this.board_scope.as_ref() != Some(&scope) {
                    return Vec::new();
                }
                this.projects
                    .iter()
                    .map(|p| p.id.clone())
                    .filter(|id| {
                        this.main.project.as_deref() != Some(id.as_str())
                            && !this.main.kept.contains_key(id)
                    })
                    .collect::<Vec<_>>()
            }) else {
                return;
            };
            for project in missing {
                let worker_scope = scope.clone();
                let reading = project.clone();
                let read = cx
                    .background_spawn(async move {
                        let result = worker_scope.run(|| board::main_page(&reading, 0, board::MAIN_PAGE));
                        if let Ok(ref channel) = result {
                            disk_cache::save_project(&worker_scope.0, &reading, channel);
                        }
                        result
                    })
                    .await;
                let Ok(channel) = read else {
                    continue;
                };
                let alive = this.update(cx, |this, cx| {
                    if this.board_scope.as_ref() != Some(&scope) {
                        return false;
                    }
                    let mut channel = channel;
                    channel.messages.retain(|message| !agenda_event(message));
                    let mut changed = false;
                    if let Some(message) = channel
                        .messages
                        .iter()
                        .filter(|m| !m.system && !m.body.trim().is_empty())
                        .max_by_key(|m| m.id)
                    {
                        let notice = if message.agent && message.author == "owner" { &message.notice } else { "" };
                        changed |= this.update_main_preview_notice(&project, channel.next, &message.body, notice);
                    }
                    this.main.disk_saved_stamp.insert(project.clone(), channel.stamp());
                    if this.main.project.as_deref() != Some(project.as_str())
                        && !this.main.kept.contains_key(&project)
                    {
                        let seen = channel.last_id();
                        this.main.kept.insert(
                            project,
                            KeptChannel {
                                channel,
                                pending: Vec::new(),
                                seen,
                                offset: None,
                                replying: None,
                                from_disk: false,
                                cull: Default::default(),
                                derived: Default::default(),
                            },
                        );
                    }
                    if changed {
                        cx.notify();
                    }
                    true
                });
                if !matches!(alive, Ok(true)) {
                    return;
                }
            }
        }));
    }

    /// Starts reading a project's channel while the project is shown: once
    /// at once, then a wait for each change. Render calls it too, for a
    /// project shown without `go` (the one restored at launch).
    pub(super) fn sync_main(&mut self, project: String, window: &mut Window, cx: &mut Context<Self>) {
        if self.main.project.as_deref() != Some(project.as_str()) {
            // Another project's channel: its own history, pending messages
            // and draft. FEN-322: kept from the last time it was shown, so
            // it shows at once; the poll below reads only what is newer.
            let scope = self.board_scope.clone();
            self.main.switch_project(&project, scope.as_ref(), window, cx);
            cx.notify();
        }
        if self.main.polling.as_deref() == Some(project.as_str()) {
            return;
        }
        let Some(scope) = self.board_scope.clone() else { return };
        self.main.poll_gen += 1;
        let generation = self.main.poll_gen;
        self.main.polling = Some(project.clone());
        let preview = crate::preview::active();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let mut since: Option<String> = None;
            loop {
                let worker_scope = scope.clone();
                let wait = since.clone();
                let reading = project.clone();
                // FEN-322: what the channel kept here already has.
                let Ok((after, from_disk)) = this.update(cx, |this, _| {
                    if this.main.loaded && this.main.project.as_deref() == Some(project.as_str()) {
                        (this.main.channel.last_id(), this.main.from_disk)
                    } else {
                        (0, false)
                    }
                }) else {
                    return;
                };
                let read = cx
                    .background_spawn(async move {
                        // FEN-358: a channel not read yet opens on its last
                        // page; earlier pages come as the person scrolls up.
                        // FEN-582: a channel hydrated from disk refreshes its
                        // newest page once in the background to pick up any
                        // message/card updates from while desktop was closed.
                        worker_scope.run(|| match (after, from_disk, wait.as_deref()) {
                            (0, _, None) | (_, true, None) => board::main_page(&reading, 0, board::MAIN_PAGE),
                            _ => board::main_channel(&reading, wait.as_deref(), after),
                        })
                    })
                    .await;
                let keep = this
                    .update(cx, |this, cx| {
                        if this.main.poll_gen != generation {
                            return None;
                        }
                        if this.board_scope.as_ref() != Some(&scope)
                            || this.route != Some(Route::Project(project.clone()))
                            || this.main.project.as_deref() != Some(project.as_str())
                        {
                            this.main.polling = None;
                            if this.main.project.as_deref() == Some(project.as_str()) {
                                this.main.opening = None;
                                this.main.refreshing = None;
                            }
                            return None;
                        }
                        match &read {
                            Ok(channel) => {
                                since = Some(channel.stamp());
                                if this.main.preview_hold {
                                    this.main.preview_held = Some(channel.clone());
                                } else {
                                    let delta = after > 0
                                        && (!from_disk || this.main.channel.messages.len() > board::MAIN_PAGE as usize);
                                    this.show_main(channel.clone(), delta, cx);
                                }
                            }
                            Err(e) => {
                                tracing::warn!("main channel: {e:#}");
                                this.main.refreshed(Err(e));
                                if !this.main.loaded && !this.main.load_failed {
                                    this.main.load_failed = true;
                                    this.main.opened(Err(e));
                                    cx.notify();
                                }
                            }
                        }
                        Some(this.main.loaded)
                    })
                    .ok()
                    .flatten();
                let Some(loaded) = keep else {
                    return;
                };
                if read.is_err() || preview {
                    // FEN-364: nothing shown yet, so retry sooner: the page
                    // fills within a second of the cloud computer coming up.
                    let retry = match (preview, loaded) {
                        (true, _) => Duration::from_secs(3600),
                        (false, false) => Duration::from_secs(1),
                        (false, true) => Duration::from_secs(2),
                    };
                    cx.background_executor().timer(retry).await;
                }
            }
        }));
    }

    /// Shows a read of the channel; `delta` when it holds only what came
    /// after the copy shown (FEN-322), which it is merged into.
    pub(super) fn show_main(&mut self, read: board::MainChannel, delta: bool, cx: &mut Context<Self>) {
        let mut channel = if delta && self.main.loaded {
            // A copy (not taken out): FEN-392 compares it with what's shown.
            let mut channel = self.main.channel.clone();
            channel.merge(read);
            channel
        } else {
            read
        };
        channel.removed.clear();
        channel.messages.retain(|message| !agenda_event(message) && !reply_failure_notice(message));
        if let Some(project) = self.main.project.clone() {
            self.reconcile_proposals(&project, &mut channel);
        }
        if let (Some(project), Some(message)) = (
            self.main.project.clone(),
            channel.messages.iter().filter(|message| !message.system && !message.body.trim().is_empty()).max_by_key(|message| message.id),
        ) {
            let notice = if message.agent && message.author == "owner" { &message.notice } else { "" };
            self.update_main_preview_notice(&project, channel.next, &message.body, notice);
        }
        // FEN-344: what this read adds rises into place, as in Grok Bot,
        // when the list goes to it: not a first read (history), and not
        // while a channel shown again keeps where it was scrolled.
        // FEN-382: only when the list follows the bottom: scrolled up, the
        // person reads where they are and the list doesn't move.
        let following = !self.main.hold_scroll
            && !self.main.seek_moving()
            && (!self.main.live || self.main.follow.get().is_some() || follow::near_bottom(&self.main.scroll));
        let rise = self.main.live && following && !ui::reduce_motion();
        let before = self.main.seen;
        // FEN-392: a long-poll that comes back with the same channel (it
        // timed out) changes nothing shown.
        let pending = self.main.pending.len();
        let same = self.main.loaded
            && self.main.live
            && !self.main.load_failed
            && channel == self.main.channel;
        let now = self.main.motion_now();
        let entering = self.main.entering.get_mut();
        // A message on its way shows until the channel has it.
        for m in channel.messages.iter().filter(|m| !m.agent) {
            if let Some(i) = self.main.pending.iter().position(|p| p.is(m)) {
                let p = self.main.pending.remove(i);
                // Same bubble, now the board's: its rise goes on, not again.
                crate::interaction::rekey(&p.row_key(), &m.id.to_string());
                entering.rekey(&p.row_key(), m.id.to_string());
            } else if rise && m.id > before {
                entering.start(m.id.to_string(), now);
            }
        }
        if rise {
            for m in channel.messages.iter().filter(|m| m.agent && m.id > before) {
                entering.start(m.id.to_string(), now);
            }
        }
        if let (Some(p), Some(agent)) = (&self.main.project, channel.messages.iter().rev().find(|m| m.agent)) {
            let read = self.main.read.entry(p.clone()).or_default();
            *read = (*read).max(agent.id);
        }
        let newest = channel.messages.last().map_or(0, |m| m.id);
        if newest != self.main.seen {
            self.main.seen = newest;
            if following {
                if self.main.live && !ui::reduce_motion() {
                    // FEN-382: glide down to it from where the list is.
                    let from = self.main.scroll.offset().y;
                    self.main.follow.set(Some(follow::Follow::new(from, now)));
                } else {
                    // A first read (history), or Reduce motion: at once.
                    self.main.follow.set(None);
                    self.main.scroll.scroll_to_bottom();
                }
            } else if self.main.live {
                // FEN-404: scrolled up, the button gets a dot for it.
                let mut j = self.main.jump.get();
                j.unread = true;
                self.main.jump.set(j);
            }
        }
        self.main.hold_scroll = false;
        if pending != self.main.pending.len() {
            if let Some(project) = &self.main.project {
                if let Err(error) = self.persist_main_pending(project) {
                    tracing::warn!("save pending messages: {error:#}");
                }
            }
        }
        if !self.main.loaded {
            // FEN-376: when the text first shows, to time a launch against.
            tracing::info!("main channel: first read shown, {} messages", channel.messages.len());
            // FEN-384: after a wait the messages fade in as it fades out.
            if self.main.wait_shown.get() {
                self.main.reveal = Some((std::time::Instant::now(), waiting::alpha(), self.main.load_failed));
            }
        }
        // FEN-1322: the Monitors tab follows its channel: read again when
        // another channel shows or a message comes (the owner agent says
        // so there when it starts or stops a monitor).
        let moved = !self.main.loaded || channel.messages.last().map(|m| m.id) != self.main.channel.messages.last().map(|m| m.id);
        if self.side_tab == SideTab::Monitors && !self.side_hidden {
            self.monitors_tab_opened(cx);
        }
        // FEN-472: so does Usages (the board answers from its 2-minute
        // copy of Magpie's reading).
        if moved && self.side_tab == SideTab::Usage {
            self.usage_tab_opened(cx);
        }
        // FEN-550 / FEN-688: chime in the same update that inserts a newly
        // arrived notifying owner-agent message or an in-place edit that added
        // a new actionable item, rather than waiting for follow_main_heads.
        let play_notify = self.main.project.clone().and_then(|project| {
            let newest_notify = channel
                .messages
                .iter()
                .rev()
                .find(|m| m.agent && m.notify)
                .map_or(0, |m| m.id);
            let notify_rev = channel.notify_rev.max(
                channel.messages.iter().map(|m| m.notify_rev).max().unwrap_or(0),
            );
            if !self.main.loaded || self.main.from_disk {
                // First load (or first server refresh after disk hydration)
                // establishes the baseline without chiming (and floors at
                // last_id so an older notifying message outside the initial
                // page cannot trigger a late chime from main_heads).
                self.main.note_notify_rev(&project, newest_notify.max(channel.last_id()), notify_rev);
                None
            } else if (newest_notify > 0 || notify_rev > 0)
                && self.main.note_notify_rev(&project, newest_notify, notify_rev)
            {
                Some((project, newest_notify.max(notify_rev)))
            } else {
                None
            }
        });
        for message in &channel.messages {
            if !self.main.channel.messages.iter().any(|old| old.id == message.id && old.body == message.body) {
                self.prefetch_previews(&message.body, &message.attachments, cx);
            }
        }
        self.main.channel = channel;
        self.main.loaded = true;
        self.main.opened(Ok(()));
        self.main.refreshed(Ok(()));
        self.main.from_disk = false;
        self.main.load_failed = false;
        self.main.live = true;
        if let (Some(scope), Some(project)) = (self.board_scope.clone(), self.main.project.clone()) {
            if !crate::shot::background() && !crate::preview::active() {
                let stamp = self.main.channel.stamp();
                if self.main.disk_saved_stamp.get(&project).map(String::as_str) != Some(stamp.as_str()) {
                    self.main.disk_saved_stamp.insert(project.clone(), stamp);
                    let snapshot = self.main.channel.clone();
                    cx.background_spawn(async move {
                        disk_cache::save_project(&scope.0, &project, &snapshot);
                    })
                    .detach();
                }
            }
        }
        if !same || self.main.pending.len() != pending {
            crate::bench::cause("channel_read");
            cx.notify();
        }
        if let Some((project, message_id)) = play_notify {
            self.play_notify_sound(&project, message_id, now);
        }
        if !self.main.channel.working && self.main.channel.awaiting_agent() {
            self.refresh_agent_readiness(cx);
        }
    }

    /// FEN-609: reads `state.get` from the local daemon to check whether any
    /// cloud agent/model is configured. While the channel is waiting on an
    /// unconfigured agent, rechecks every 2 s until an agent is ready so the
    /// notice disappears as soon as the person signs in or picks a model.
    /// FEN-986: it also rechecks while readiness is unknown. Right after a
    /// network drop the runtime is still `connecting`, which reads as
    /// unknown (typing dots); stopping there left the dots up ~45 s, until
    /// the next channel read, though no agent was signed in.
    pub(super) fn refresh_agent_readiness(&mut self, cx: &mut Context<Self>) {
        // FEN-1078: a preview fixture's `agent_state` stands in for
        // `state.get`, for shots of the no-agent hints.
        if let Some(state) = crate::preview::agent_state() {
            let next = readiness::parse_agent_readiness(&state);
            if self.main.agent_readiness != next {
                self.main.agent_readiness = next;
                cx.notify();
            }
            return;
        }
        if self.board_scope.is_none() || crate::preview::active() {
            return;
        }
        self._tasks.push(cx.spawn(async move |this, cx| {
            let state = cx
                .background_spawn(async { crate::control::call("state.get", serde_json::json!({})).ok() })
                .await;
            let Some(state) = state else {
                return;
            };
            let next = readiness::parse_agent_readiness(&state);
            let unreachable = readiness::runtime_unreachable(&state);
            let schedule_recheck = this
                .update(cx, |this, cx| {
                    // FEN-1065: offline says nothing about agents; keep a known
                    // sign-in / model hint rather than showing typing dots.
                    let keep = unreachable && this.main.agent_readiness.is_blocked();
                    if !keep && this.main.agent_readiness != next {
                        this.main.agent_readiness = next.clone();
                        cx.notify();
                    }
                    let waiting = !this.main.channel.working
                        && (this.main.channel.awaiting_agent()
                            || this.main.pending.iter().any(|p| p.failed.is_none()));
                    if waiting && !this.main.agent_readiness_polling {
                        this.main.agent_readiness_polling = true;
                        true
                    } else {
                        false
                    }
                })
                .unwrap_or(false);
            if schedule_recheck {
                cx.background_executor().timer(Duration::from_secs(2)).await;
                let _ = this.update(cx, |this, cx| {
                    this.main.agent_readiness_polling = false;
                    let waiting = !this.main.channel.working
                        && (this.main.channel.awaiting_agent()
                            || this.main.pending.iter().any(|p| p.failed.is_none()));
                    if waiting {
                        this.refresh_agent_readiness(cx);
                    }
                });
            }
        }));
    }

    /// FEN-550: plays the prewarmed in-process notification chime when enabled.
    fn play_notify_sound(&self, project: &str, message_id: u64, triggered_at: std::time::Instant) {
        if !crate::preview::active() && self.app_preferences.value.notification_sounds {
            crate::sound::play(project, message_id, triggered_at);
        }
    }

    /// FEN-384 (preview only): the `main-wait:<loading|connecting|reveal>`
    /// shot. `loading` / `connecting` put the channel back before its first
    /// read and hold reads back, so the waiting state stays (a read that
    /// failed says "connecting"); `reveal` lets the held read in, as the
    /// first read after a wait.
    pub(super) fn preview_wait(&mut self, which: &str, cx: &mut Context<Self>) {
        if which == "reveal" {
            self.main.preview_hold = false;
            if let Some(read) = self.main.preview_held.take() {
                self.show_main(read, false, cx);
            }
            return;
        }
        self.main.preview_hold = true;
        if self.main.loaded {
            self.main.preview_held = Some(std::mem::take(&mut self.main.channel));
            self.main.loaded = false;
            // As a channel not read yet: its first read goes to the bottom.
            self.main.seen = 0;
            self.main.begin_wait();
        }
        self.main.load_failed = which == "connecting";
        cx.notify();
    }

    /// FEN-358: whether the view is near the top of a channel that has
    /// more history on the board, and no earlier page is on its way.
    fn wants_older_main(&self) -> bool {
        self.main.loaded
            && self.main.channel.older
            && !self.main.loading_older
            && !self.main.channel.messages.is_empty()
            && self.main.scroll.offset().y > px(-OLDER_NEAR)
    }

    /// FEN-358: reads the page before the first message shown and puts it
    /// in front, keeping what is in view where it is.
    pub(super) fn load_older_main(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if !self.wants_older_main() {
            return;
        }
        let (Some(project), Some(scope)) = (self.main.project.clone(), self.board_scope.clone()) else { return };
        let before = self.main.channel.messages[0].id;
        self.main.loading_older = true;
        // FEN-606: only the list shows it (the spinner row).
        self.notify_channel_pane(cx);
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let reading = project.clone();
            let page = cx
                .background_spawn(async move { scope.run(|| board::main_page(&reading, before, board::MAIN_PAGE)) })
                .await;
            let _ = this.update(cx, |this, cx| {
                let main = &mut this.main;
                if !main.loading_older
                    || main.project.as_deref() != Some(project.as_str())
                    || main.channel.messages.first().map(|m| m.id) != Some(before)
                {
                    return;
                }
                main.loading_older = false;
                match page {
                    Ok(page) => main.put_older(page),
                    Err(e) => {
                        // Don't retry in a loop; scrolling again does.
                        tracing::warn!("main channel page: {e:#}");
                    }
                }
                // FEN-606: earlier messages change only the list, and none
                // of its messages but the one they go above (cull.rs). A
                // notify of the window would have the list measure every
                // message again in this frame.
                this.notify_channel_pane(cx);
            });
        }));
    }

    pub(super) fn send_main(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if self.main.project.as_deref().is_some_and(|id| self.is_project_archived(id)) {
            return;
        }
        let Some(project) = self.main.project.clone() else { return };
        let text = self.main.input.read(cx).value().trim().to_owned();
        let key = self.main.key.clone();
        // FEN-294: images still importing; it goes out once they're in.
        if self.request_images.is_pending(&key) {
            self.request_images.send_when_ready.insert(key);
            cx.notify();
            return;
        }
        let images = self.request_images.by_project.get(&key).cloned().unwrap_or_default();
        if text.is_empty() && images.is_empty() {
            return;
        }
        if self.board_scope.is_none() {
            return;
        }
        crate::interaction::action("send", &project, self.main.loaded);
        let client_message_id = match disk_cache::new_message_id() {
            Ok(key) => key,
            Err(error) => {
                self.say(error.to_string(), cx);
                return;
            }
        };
        let token = PENDING_TOKEN.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
        let floor = self.main.channel.next.max(1);
        // FEN-366: a quote reply carries the message it answers.
        let quote = self.main.replying.take();
        let p = PendingMain { client_message_id, token, body: text, images, floor, sent: None, failed: None, confirmed: None, quote };
        crate::interaction::sent(p.row_key());
        // FEN-344: the bubble rises into place while the list jumps to it.
        if !ui::reduce_motion() {
            let now = self.main.motion_now();
            self.main.entering.get_mut().start(p.row_key(), now);
        }
        self.main.pending.push(p);
        self.request_images.by_project.remove(&key);
        self.request_images.errors.remove(&key);
        self.main.input.update(cx, |s, cx| s.set_value("", window, cx));
        // FEN-667: at the bottom, the bubble only goes after the last
        // message: none already shown changes shape, so the frame builds
        // what's near the view and the bubble, not every message. Scrolled
        // up, the list jumps, and that frame builds them all (cull.rs).
        let at_bottom = self.main.scroll.offset().y <= -self.main.scroll.max_offset().y + px(1.0);
        // Grok jumps to the bottom on send (`origin: "submit"`).
        self.main.follow.set(None);
        self.main.scroll.scroll_to_bottom();
        if at_bottom {
            cull::keep_shapes();
        }
        cx.notify();
        self.refresh_agent_readiness(cx);
        self.post_pending(project, token, window, cx);
    }

    /// The pending message `token` of `project`'s channel, shown or kept
    /// (the person may have switched projects while it went out).
    fn pending_mut(&mut self, project: &str, token: u64) -> Option<&mut PendingMain> {
        let list = if self.main.project.as_deref() == Some(project) {
            &mut self.main.pending
        } else {
            &mut self.main.kept.get_mut(project)?.pending
        };
        list.iter_mut().find(|p| p.token == token)
    }

    fn persist_main_pending(&self, project: &str) -> anyhow::Result<()> {
        let Some(scope) = &self.board_scope else { return Ok(()) };
        let pending = if self.main.project.as_deref() == Some(project) {
            &self.main.pending
        } else if let Some(kept) = self.main.kept.get(project) {
            &kept.pending
        } else {
            return Ok(());
        };
        disk_cache::save_pending(&scope.0, project, pending)
    }

    /// Sends (or resends) a pending message (FEN-324). Success makes its
    /// bubble solid at once with the board's copy; failure keeps it as
    /// "Not sent" with Retry and Edit.
    fn post_pending(&mut self, project: String, token: u64, window: &mut Window, cx: &mut Context<Self>) {
        let Some(scope) = self.board_scope.clone() else { return };
        if let Err(error) = self.persist_main_pending(&project) {
            if let Some(pending) = self.pending_mut(&project, token) {
                pending.failed = Some(error.to_string());
            }
            cx.notify();
            return;
        }
        let Some(p) = self.pending_mut(&project, token) else { return };
        p.failed = None;
        let client_message_id = p.client_message_id.clone();
        let text = p.body.clone();
        let quote = p.quote.as_ref().map_or(0, |q| q.id);
        // The board needs only the IDs; the thumbnails stay here.
        let ids: Vec<board::Attachment> =
            p.images.iter().map(|a| board::Attachment { id: a.id.clone(), ..Default::default() }).collect();
        let me = self.author();
        cx.notify();
        let started = std::time::Instant::now();
        let posted_scope = scope.clone();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let posting = project.clone();
            let sent = cx
                .background_spawn(async move { scope.run(|| board::post_main(&posting, &me, &text, &ids, quote, &client_message_id)) })
                .await;
            tracing::info!(
                "main channel send: board answered in {} ms ({})",
                started.elapsed().as_millis(),
                if sent.is_ok() { "ok" } else { "failed" }
            );
            let _ = this.update_in(cx, |this, _, cx| {
                if this.board_scope.as_ref() != Some(&posted_scope) {
                    return;
                }
                let shown = this.main.project.as_deref() == Some(project.as_str());
                let have = |id: u64, this: &Self| {
                    let channel = if shown {
                        Some(&this.main.channel)
                    } else {
                        this.main.kept.get(&project).map(|kept| &kept.channel)
                    };
                    channel.is_some_and(|channel| channel.messages.iter().any(|message| message.id == id))
                };
                match sent {
                    // The long-poll beat the answer: the channel shows it already.
                    Ok(m) if have(m.id, this) => {
                        if shown {
                            this.main.pending.retain(|pending| pending.token != token);
                        } else if let Some(kept) = this.main.kept.get_mut(&project) {
                            kept.pending.retain(|pending| pending.token != token);
                        }
                    }
                    Ok(m) => {
                        if let Some(p) = this.pending_mut(&project, token) {
                            let from = p.row_key();
                            p.sent = Some(m);
                            p.confirmed = Some(std::time::Instant::now());
                            let to = p.row_key();
                            crate::interaction::rekey(&from, &to);
                            if shown {
                                this.main.entering.get_mut().rekey(&from, to);
                            }
                        }
                    }
                    Err(e) => {
                        tracing::warn!("main channel send failed: {e:#}");
                        if let Some(p) = this.pending_mut(&project, token) {
                            p.failed = Some(format!("{e:#}"));
                        }
                    }
                }
                if let Err(error) = this.persist_main_pending(&project) {
                    tracing::warn!("save pending messages: {error:#}");
                }
                cx.notify();
            });
        }));
    }

    /// "Edit" on a message that wasn't sent: it goes back into the box
    /// (text and images), unless the box has something else in it.
    fn edit_unsent(&mut self, token: u64, window: &mut Window, cx: &mut Context<Self>) {
        if !self.main.input.read(cx).value().trim().is_empty() || self.request_images.has_images(&self.main.key) {
            self.say(t("main_edit_box_busy").to_string(), cx);
            return;
        }
        let Some(i) = self.main.pending.iter().position(|p| p.token == token && p.failed.is_some()) else { return };
        let p = self.main.pending.remove(i);
        if let Some(project) = &self.main.project {
            if let Err(error) = self.persist_main_pending(project) {
                self.main.pending.insert(i, p);
                self.say(error.to_string(), cx);
                return;
            }
        }
        if self.main.replying.is_none() {
            self.main.replying = p.quote;
        }
        self.main.input.update(cx, |s, cx| set_draft(s, p.body, window, cx));
        if !p.images.is_empty() {
            self.request_images.by_project.insert(self.main.key.clone(), p.images);
        }
        self.main.input.read(cx).focus_handle(cx).focus(window, cx);
        cx.notify();
    }

    fn unsent_actions(&self, token: u64, window: &mut Window, cx: &Context<Self>) -> Vec<AnyElement> {
        // FEN-477: Mark done's button, like every button in a message.
        // #723: Edit is the secondary one, quiet like a card's Reject.
        let mut button = |id: String, label: SharedString, quiet: bool| {
            let selector = id.clone();
            let id = SharedString::from(id);
            let button = if quiet {
                super::mark_done::quiet_message_button(id, label, window)
            } else {
                super::mark_done::message_button(id, None, label, window)
            };
            button.debug_selector(move || selector.clone())
        };
        let project = self.main.project.clone().unwrap_or_default();
        vec![
            div()
                .id(SharedString::from(format!("main-unsent-{token}")))
                .text_size(px(12.0))
                .text_color(c("orange"))
                .child(t("main_not_sent"))
                .into_any_element(),
            button(format!("main-retry-{token}"), t("retry_request").into(), false)
                .on_click(cx.listener(move |this, _, window, cx| this.post_pending(project.clone(), token, window, cx)))
                .into_any_element(),
            button(format!("main-edit-{token}"), t("channel_edit").into(), true)
                .on_click(cx.listener(move |this, _, window, cx| this.edit_unsent(token, window, cx)))
                .into_any_element(),
        ]
    }

    /// The channel: its message list (a cached pane, FEN-368) over the
    /// composer.
    pub(super) fn main_page(&mut self, window: &mut Window, cx: &mut Context<Self>) -> AnyElement {
        crate::interaction::view(self.main.project.as_deref().unwrap_or_default(),
            self.main.loaded, self.main.reveal.map(|(at, ..)| at + Duration::from_millis(50)));
        let has_text = !self.main.input.read(cx).value().trim().is_empty()
            || self.request_images.has_images(&self.main.key);
        let key = self.main.key.clone();
        let focused = self.main.input.read(cx).focus_handle(cx).is_focused(window);
        let list = self.pane(
            super::motion_layer::PaneId::Channel,
            StyleRefinement::default().flex_1().min_h_0().w_full(),
            cx,
        );
        let archived_project = self
            .main
            .project
            .as_deref()
            .filter(|id| self.is_project_archived(id))
            .map(str::to_owned);
        let is_archived = archived_project.is_some();
        v_flex()
            .id("main-drop-zone")
            .debug_selector(|| "main-drop-zone".into())
            .flex_1()
            .min_w_0()
            .h_full()
            .bg(c("background"))
            .border_1()
            .border_color(gpui::transparent_black())
            .children(self.credit_notice(cx))
            .when(!is_archived, |d| {
                d.drag_over::<ExternalPaths>(|style, _, _, _| {
                    style.border_color(c("f_text").opacity(0.4)).bg(c("f_card"))
                })
                .on_drop(cx.listener(|this, paths: &ExternalPaths, window, cx| {
                    this.drop_draft_images(this.main.key.clone(), paths, window, cx)
                }))
            })
            // FEN-298: no header bar. FEN-318: no title bar over it either,
            // and nothing floating over the messages. FEN-436: another
            // project's messages fade in (frames from the window's render).
            .child(
                v_flex()
                    .flex_1()
                    .min_h_0()
                    .w_full()
                    .opacity(super::screen_motion::project_opacity(std::time::Instant::now()))
                    .child(list),
            )
            .child(if let Some(project_id) = archived_project {
                self.archived_project_bar(project_id, cx)
            } else {
                self.main_composer(has_text, focused, &key, window, cx).into_any_element()
            })
            .into_any_element()
    }

    pub(crate) fn show_plan_picker() { readiness::open_menubar_panel(Some("billing-plans")); }

    fn billing_dashboard_url(dashboard: Option<&str>, path: &str) -> String {
        let base = dashboard
            .map(str::trim)
            .filter(|u| u.starts_with("https://") && u.len() > "https://".len())
            .unwrap_or("https://dashboard.runta.com")
            .trim_end_matches('/');
        format!("{base}{path}")
    }

    pub(super) fn credit_notice(&self, cx: &mut Context<Self>) -> Option<AnyElement> {
        let billing = self.app_preferences.billing.as_ref()?;
        let stage = billing["billing_notice"].as_str()?.to_owned();
        if stage.is_empty() || billing["billing_notice_dismissed"] == true { return None; }
        let amount = format!("${:.2}", billing["balance"].as_f64().unwrap_or(0.0) / 100.0);
        let hours = billing["balance_hours"].as_i64();
        let key = match stage.as_str() {
            "manual" => "credit_manual", "payment_failed" => "credit_payment_failed",
            "exhausted" => "credit_exhausted", "plan_exhausted" => "credit_plan_exhausted",
            "plan_ending" => "credit_plan_ending",
            _ if hours.is_some_and(|hours| hours <= 24) => "credit_hours",
            _ if hours.is_some() => "credit_days", _ => "credit_low",
        };
        let title = t(key).replace("{amount}", &amount)
            .replace("{hours}", &hours.unwrap_or(0).to_string())
            .replace("{days}", &((hours.unwrap_or(0) + 23) / 24).to_string())
            .replace("{plan}", billing["plan"].as_str().unwrap_or(""))
            .replace("{date}", billing["plan_period_end"].as_str().unwrap_or("").get(..10).unwrap_or(""));
        let dismissible = matches!(stage.as_str(), "low" | "critical" | "plan_ending");
        let topup = matches!(stage.as_str(), "exhausted" | "plan_exhausted");
        let billing_url = Self::billing_dashboard_url(self.app_preferences.dashboard_url.as_deref(), "/billing");
        let plans_url = Self::billing_dashboard_url(self.app_preferences.dashboard_url.as_deref(), "/usage?view=plans");
        Some(v_flex().w_full().flex_none().px(px(18.0)).py(px(12.0)).gap(px(8.0))
            .bg(c("orange").opacity(0.08)).border_b_1().border_color(c("orange").opacity(0.25))
            .child(div().text_size(px(13.0)).child(title))
            .when(matches!(stage.as_str(), "low" | "critical"), |notice| notice.child(div().text_size(px(12.0)).text_color(c("f_muted")).child(t("credit_low_detail"))))
            .when(stage == "exhausted", |notice| notice.child(div().text_size(px(12.0)).text_color(c("f_muted")).child(t("credit_out_detail"))))
            .when(stage == "plan_exhausted" && billing["plan_period_end"].is_string(), |notice| notice.child(div().text_size(px(12.0)).text_color(c("f_muted")).child(t("credit_reset_detail").replace("{date}", billing["plan_period_end"].as_str().unwrap_or("").get(..10).unwrap_or("")))))
            .child(h_flex().gap(px(14.0)).justify_end()
                .when(dismissible, |actions| actions.child(div().id("dismiss-credit-notice").cursor_pointer().text_size(px(12.0)).child(t("close"))
                    .on_click(cx.listener(move |this, _, window, cx| {
                        let stage = stage.clone();
                        this._tasks.push(cx.spawn_in(window, async move |this, cx| {
                            let result = cx.background_spawn(async move { crate::control::call("account.billing.dismiss", serde_json::json!({"stage": stage})) }).await;
                            if result.is_ok() { let _ = this.update(cx, |this, cx| { if let Some(billing) = this.app_preferences.billing.as_mut() { billing["billing_notice_dismissed"] = true.into(); } cx.notify(); }); }
                        }));
                    }))))
                .when(topup, |actions| actions.child(div().id("credit-topup").cursor_pointer().text_size(px(12.0)).child(t("add_credits"))
                    .on_click(move |_, _, cx| cx.open_url(&billing_url))))
                .when(key != "credit_manual" && key != "credit_plan_exhausted", |actions| actions.child(div().id("credit-choose-plan").cursor_pointer().text_size(px(12.0)).text_color(c("orange")).child(t("choose_a_plan"))
                    .on_click(move |_, _, cx| cx.open_url(&plans_url)))))
            .into_any_element())
    }

    /// FEN-619: read-only footer shown in place of the composer when viewing an
    /// archived project, with a single button to restore it.
    fn archived_project_bar(&self, project_id: String, cx: &mut Context<Self>) -> AnyElement {
        h_flex()
            .id("archived-project-bar")
            .debug_selector(|| "archived-project-bar".into())
            .w_full()
            .flex_none()
            .sep_t()
            .px(px(20.0))
            .py(px(14.0))
            .items_center()
            .justify_between()
            .gap(px(12.0))
            .child(
                div()
                    .text_size(px(13.0))
                    .text_color(c("f_muted"))
                    .child(t("archived_project_notice")),
            )
            .child(
                div()
                    .id("archived-unarchive-btn")
                    .debug_selector(|| "archived-unarchive-btn".into())
                    .flex_none()
                    .px(px(12.0))
                    .py(px(6.0))
                    .rounded(px(8.0))
                    .border_1()
                    .border_color(c("f_line"))
                    .text_size(px(12.5))
                    .font_weight(FontWeight::MEDIUM)
                    .text_color(c("f_text"))
                    .cursor_pointer()
                    .hover(|s| s.bg(c("f_line")))
                    .active(|s| s.bg(ui::press_bg()))
                    .child(t("unarchive_project"))
                    .on_click(cx.listener(move |this, _, window, cx| {
                        this.set_project_archived(project_id.clone(), false, window, cx);
                    })),
            )
            .into_any_element()
    }

    /// The channel's messages, drawn by its cached pane (FEN-368).
    pub(super) fn main_list(&self, window: &mut Window, cx: &mut Context<Self>) -> AnyElement {
        let _timed = crate::bench::timed(&crate::bench::CHANNEL_US);
        // FEN-600: the benchmark's scroll through a long channel, a step a
        // frame towards older messages (pages load as they do for a person).
        // FEN-606: stepped here, in the list's pane, so each frame notifies
        // only the pane, as a wheel event does. Stepped in the window's
        // render, every frame notified the window and built every message,
        // which no person's scroll does.
        if let Some(step) = crate::interaction::scroll_step() {
            let offset = self.main.scroll.offset();
            self.main.scroll.set_offset(point(offset.x, (offset.y + px(step)).min(px(0.0))));
            window.request_animation_frame();
        }
        // FEN-452: messages far from the view are spacers this frame, but
        // not those on the way of a glide (it moves the list after this).
        // FEN-606: an earlier page put back in place builds only itself and
        // what is near the view; the anchor keeps the view where it was.
        let toward = match (self.main.seek.get(), self.main.follow.get()) {
            (Some(s), _) => cull::Toward::Item(s.id.to_string()),
            (None, Some(_)) => cull::Toward::Bottom,
            (None, None) => cull::Toward::Here,
        };
        let change = if self.main.older_anchor.get().is_some() { cull::Change::Front } else { cull::Change::None };
        // FEN-300: chat bubbles, with a time between messages far apart.
        let mut rows: Vec<bubbles::Row> = Vec::new();
        let project = self.main.project.clone().unwrap_or_default();
        let key = self.projects.iter().find(|p| p.id == project).map(|p| p.key.clone()).unwrap_or_default();
        // KEY-n in the owner agent's replies links the threads the board has
        // (built only when a message's links have to be worked out, FEN-368).
        let known_numbers: Vec<u64> =
            self.requests.get(&project).map(|list| list.iter().map(|r| r.number).collect()).unwrap_or_default();
        let known_stamp = derived::known_stamp(&known_numbers);
        let mut known_set: Option<std::rc::Rc<std::collections::HashSet<u64>>> = None;
        let mut known = || known_set.get_or_insert_with(|| std::rc::Rc::new(known_numbers.iter().copied().collect())).clone();
        let on_link: bubbles::LinkClick = {
            let this = cx.weak_entity();
            let project = project.clone();
            Arc::new(move |url, window, cx| match thread_refs::request_link(url) {
                Some(n) => {
                    let project = project.clone();
                    let _ = this.update(cx, |this, cx| this.open_thread(project, n, window, cx));
                }
                None => {
                    let handled = this.update(cx, |this, cx| this.open_file_preview(url, window, cx)).unwrap_or(false);
                    if !handled { cx.open_url(url); }
                },
            })
        };
        // FEN-316: the owner agent's reply on a thread just in review carries
        // its Mark done, one per thread it covers (FEN-338: as stored).
        let mut cache = self.main.derived.borrow_mut();
        cache.prune(&self.main.channel.messages);
        let accepts = cache.accepts(&self.main.channel.messages);
        let mut visible = visible_channel_messages(
            &self.main.channel.messages,
            self.requests.get(&project).map(Vec::as_slice),
        );
        // FEN-922: the hint under the list (FEN-609) already says to sign in,
        // with its button; the owner's notice for the same unanswered
        // messages (FEN-902) would repeat that sentence.
        let local_agent_hint = !self.main.channel.working
            && (self.main.channel.awaiting_agent() || self.main.pending.iter().any(|p| p.failed.is_none()))
            && self.main.agent_readiness.is_blocked();
        if local_agent_hint {
            hide_sign_in_notices_under_hint(&mut visible, self.main.channel.handled);
        }
        // FEN-676: fingerprint of everything that can shape messages, so
        // reopening the channel or switching back to a kept project can reuse
        // previously measured heights when nothing changed.
        let shape_stamp = {
            use std::hash::{Hash, Hasher};
            let mut h = std::collections::hash_map::DefaultHasher::new();
            let vp = window.viewport_size();
            ((f32::from(vp.width) * 2.0) as i32, (f32::from(vp.height) * 2.0) as i32).hash(&mut h);
            ((self.rail_width(window) * 2.0) as i32, self.side_hidden, (self.list_width(window) * 2.0) as i32).hash(&mut h);
            ((crate::settings::ui_font_size() * 2.0) as i32, crate::i18n::language()).hash(&mut h);
            (&project, &key, known_stamp, self.main.loading_older, self.main.channel.working, self.main.agent_readiness.is_blocked()).hash(&mut h);
            if let Some(reqs) = self.requests.get(&project) {
                for r in reqs {
                    (r.number, &r.status, self.is_just_done(&project, r.number)).hash(&mut h);
                }
            }
            visible.len().hash(&mut h);
            for m in &visible {
                (
                    m.id,
                    m.agent,
                    m.system,
                    &m.at,
                    m.body.len(),
                    &m.notice,
                    m.attachments.len(),
                    m.reviews.len(),
                    m.review_items.len(),
                    m.quote.is_some(),
                    self.main.reopen_expanded.contains(&(project.clone(), m.id)),
                )
                    .hash(&mut h);
                if let Some(f) = &m.form {
                    (&f.kind, &f.state, f.fields.len()).hash(&mut h);
                }
                if let Some(c) = &m.computer {
                    (&c.id, &c.state).hash(&mut h);
                }
                if let Some(p) = &m.proposal {
                    (
                        &p.state,
                        self.main.proposal_in_flight.get(&(project.clone(), m.id)),
                        self.main.proposal_decided.get(&(project.clone(), m.id)).map(|d| &d.state),
                        self.main.proposal_errors.get(&(project.clone(), m.id)),
                    )
                        .hash(&mut h);
                }
            }
            self.main.pending.len().hash(&mut h);
            for p in &self.main.pending {
                (p.token, p.sent.as_ref().map(|m| m.id), p.failed.is_some()).hash(&mut h);
            }
            h.finish()
        };
        let plan = self.main.cull.borrow_mut().plan(&self.main.scroll, true, toward, change, shape_stamp);
        let live_computer_msg = super::computer::live_message_id(&visible);
        let active_computers = super::computer::active_ids(&visible);
        let live_computers = super::computer::all_active_ids(&visible);
        super::computer::retain_live(&active_computers, &live_computers);
        for (row_index, m) in visible.into_iter().enumerate() {
            let tab_order = Some(-(row_index as isize));
            let row_key = m.id.to_string();
            if let Some(h) = plan.spacer(&row_key) {
                // Only what the list's items depend on: the time and the
                // side (an event line has none), for the dividers.
                rows.push(bubbles::Row {
                    agent: m.agent,
                    at: m.at.clone(),
                    note: m.system.then(|| div().into_any_element()),
                    spacer: Some(h),
                    divider_spacer: plan.spacer(&cull::divider_key(&row_key)),
                    key: row_key,
                    ..Default::default()
                });
                continue;
            }
            crate::bench::count(&crate::bench::CHANNEL_ROWS);
            let divider_spacer = plan.spacer(&cull::divider_key(&row_key));
            if m.system {
                rows.push(bubbles::Row {
                    key: m.id.to_string(),
                    agent: false,
                    at: m.at.clone(),
                    body: SharedString::default(),
                    images: None,
                    note: Some(self.event_line(&project, &key, m, cx)),
                    on_menu: Some(self.message_menu_handler(m.id, &m.body, cx)),
                    divider_spacer,
                    tab_order,
                    ..Default::default()
                });
                continue;
            }
            let images = (!m.attachments.is_empty()).then(|| self.chat_images(&m.attachments, m.id, m.agent, window, cx));
            if let Some(form) = m.form.as_ref() {
                // FEN-734: a submitted form stays a card showing its answers.
                // FEN-769: a sign-in screen that ended says so on the form:
                // after its settled badge, or below a form still open.
                let is_live_computer = live_computer_msg == Some(m.id);
                let ended = m.computer.as_ref().filter(|_| m.agent).and_then(|computer| super::computer::ended_label_for(&computer.state, is_live_computer));
                let settled = !matches!(form.state.as_str(), "pending" | "closed");
                let mut actions = self.form_actions(&project, m.id, form, ended.as_deref().filter(|_| settled), window, cx);
                if let Some(label) = ended.filter(|_| !settled) {
                    let badge = self.computer_ended(label);
                    actions = vec![v_flex().w_full().min_w_0().gap(px(10.0)).children(actions).child(h_flex().w_full().justify_end().child(badge)).into_any_element()];
                }
                let duplicate_title = matches!(form.state.as_str(), "pending" | "closed" | "submitted") && form.fields.len() == 1 && form.fields[0].label.trim() == m.body.trim();
                rows.push(bubbles::Row {
                    form_card: form.kind == "form" && matches!(form.state.as_str(), "pending" | "closed" | "submitted"),
                    key: row_key,
                    agent: m.agent,
                    at: m.at.clone(),
                    body: SharedString::from(if duplicate_title { String::new() } else { m.body.clone() }),
                    images,
                    actions,
                    content: m.computer.as_ref().filter(|_| m.agent && is_live_computer).and_then(|computer| self.computer_message(computer, window)),
                    on_menu: Some(self.message_menu_handler(m.id, &m.body, cx)),
                    divider_spacer,
                    ..Default::default()
                });
                continue;
            }
            if let Some(computer) = m.computer.as_ref().filter(|_| m.agent) {
                let is_live_computer = live_computer_msg == Some(m.id);
                let ended = super::computer::ended_label_for(&computer.state, is_live_computer);
                rows.push(bubbles::Row {
                    key: row_key,
                    agent: true,
                    at: m.at.clone(),
                    // FEN-769 (#2949): an ended screen keeps its message's
                    // text. Emptied, only its status was left, and that read
                    // as a stray "✓ Done" under the agent's previous reply.
                    body: SharedString::from(m.body.clone()),
                    content: is_live_computer.then(|| self.computer_message(computer, window)).flatten(),
                    actions: match (m.proposal.as_ref(), ended) {
                        (Some(proposal), Some(label)) => {
                            let actions = self.proposal_actions(&project, &key, m.id, proposal, window, cx);
                            let badge = self.computer_ended(label);
                            vec![v_flex().w_full().min_w_0().gap(px(10.0)).children(actions).child(h_flex().w_full().justify_end().child(badge)).into_any_element()]
                        }
                        (Some(proposal), None) => self.proposal_actions(&project, &key, m.id, proposal, window, cx),
                        (None, Some(label)) => vec![self.computer_ended(label)],
                        (None, None) => Vec::new(),
                    },
                    on_menu: Some(self.message_menu_handler(m.id, &m.body, cx)),
                    divider_spacer,
                    ..Default::default()
                });
                continue;
            }
            // FEN-441: a proposal (trigger, thread, agenda). FEN-477 (#727): a
            // plain agent message with its buttons in it, not a card.
            if let Some(p) = m.proposal.as_ref().filter(|_| m.agent) {
                rows.push(bubbles::Row {
                    key: row_key,
                    agent: true,
                    at: m.at.clone(),
                    body: SharedString::from(self.proposal_text(&key, m, p)),
                    images,
                    on_link: Some(on_link.clone()),
                    actions: self.proposal_actions(&project, &key, m.id, p, window, cx),
                    tray: Some(self.message_tray(m.id, m.agent, &m.body, cx)),
                    on_menu: Some(self.message_menu_handler(m.id, &m.body, cx)),
                    divider_spacer,
                    ..Default::default()
                });
                continue;
            }
            let mine = accepts.get(&m.id).cloned().unwrap_or_default();
            // FEN-316/338/368: links and review items, as last worked out.
            let d = cache.row(m, &mine, &key, known_stamp, &mut known);
            let anchored = d.anchored.clone();
            let raw_sections = d.sections.clone();
            let body = d.body.clone();
            // FEN-667: parsed once per message, not on every full build.
            let mut texts = cache.texts(m.id, cx);
            let body_text = texts.pop().flatten();
            let sections = self.build_channel_sections(&project, &key, m.id, raw_sections, texts, window, cx);
            // FEN-366: the quote it replies to, and its hover tray and menu.
            let quote = m.quote.as_ref().map(|q| self.message_quote(&row_key, q, cx));
            let tray = Some(self.message_tray(m.id, m.agent, &m.body, cx));
            let on_menu = Some(self.message_menu_handler(m.id, &m.body, cx));
            rows.push(bubbles::Row {
                key: row_key,
                agent: m.agent,
                at: m.at.clone(),
                body,
                traces: m.traces.clone(),
                form_card: false,
                images,
                content: None,
                pending: None,
                note: None,
                on_link: m.agent.then(|| on_link.clone()),
                actions: mine
                    .iter()
                    .filter(|n| !anchored.contains(n))
                    .filter_map(|&n| self.reply_mark_done(&project, &key, m.id, n, window, cx))
                    .collect(),
                sections,
                body_text,
                rise: 0.0,
                quote,
                tray,
                on_menu,
                caption: None,
                spacer: None,
                divider_spacer,
                tab_order,
            });
        }
        drop(cache);
        let now = chrono::Utc::now().to_rfc3339();
        let mut fading = false;
        for (i, p) in self.main.pending.iter().enumerate() {
            // FEN-324: faded until the board has it, then solid; FEN-600
            // (#2035): the change eases with the list's fade (glide).
            let pending = match (&p.failed, &p.sent, p.confirmed) {
                (Some(_), ..) => None,
                (None, None, _) => Some(PENDING_OPACITY),
                (None, Some(_), Some(at)) => {
                    let t = at.elapsed().as_secs_f32() / super::glide::FADE_SECONDS;
                    (t < 1.0).then(|| {
                        fading = true;
                        PENDING_OPACITY + (1.0 - PENDING_OPACITY) * super::glide::ease(t)
                    })
                }
                (None, Some(_), None) => None,
            };
            let images = (!p.images.is_empty()).then(|| self.chat_images(&p.images, u64::MAX - i as u64, false, window, cx));
            // FEN-324: confirmed by the board → drawn like any sent message
            // (same key, so nothing jumps when the channel brings it).
            let key = p.row_key();
            let at = p.sent.as_ref().map_or_else(|| now.clone(), |m| m.at.clone());
            let quote = p.quote.as_ref().map(|q| self.message_quote(&key, q, cx));
            rows.push(bubbles::Row {
                key,
                agent: false,
                at,
                // FEN-675: the lines as typed, like the board's copy.
                body: bubbles::keep_typed_lines(&p.body).into(),
                images,
                pending,
                note: None,
                on_link: None,
                actions: match &p.failed {
                    Some(_) => self.unsent_actions(p.token, window, cx),
                    None => Vec::new(),
                },
                quote,
                ..Default::default()
            });
        }
        if fading {
            window.request_animation_frame();
        }
        // FEN-344: rising messages are drawn below their place, until done.
        let motion_frame = self.main.motion_now();
        let entering = self.main.entering.borrow();
        for row in &mut rows {
            row.rise = entering.offset(&row.key, motion_frame);
        }
        drop(entering);
        // The typing bubble under the last message moves with it.
        let last_rise = rows.last().map_or(0.0, |r| r.rise);
        if self.main.entering.borrow_mut().prune(motion_frame) {
            window.request_animation_frame();
        }
        // FEN-428: the composer grew or shrank (it eases a frame at a time):
        // a list at the bottom stays there, its last message moving with
        // the composer's top edge. Applied at this layout, which has the
        // list's new height. Scrolled up, it stays where it was.
        // FEN-964 / FEN-997: `switch_project` resets `grow`, so on the first
        // frames back `composer_drawn` transitions `Some(h) -> None -> Some(h)`
        // while `max_offset` is still the previous project's (0 for an empty
        // channel). React only to a drawn height that changed, and never while
        // a restored scroll position is still waiting for its first layout
        // (`scroll_layout_pending`) or `hold_scroll`. FEN-1014: the composer
        // coming back (`None -> Some`) counts too; a list at the bottom then
        // stays there (FEN-693's typing bubble test).
        let composer = self.main.composer_drawn.get();
        let prev_composer = self.main.list_saw_composer.replace(composer);
        if composer.is_some() && prev_composer != composer
            && !self.main.hold_scroll
            && !self.main.scroll_layout_pending.get()
            && self.main.follow.get().is_none()
            && self.main.scroll.offset().y <= -self.main.scroll.max_offset().y + px(2.0)
        {
            self.main.scroll.scroll_to_bottom();
        }
        // FEN-382: the list gliding down to a new message, a frame at a time.
        if let Some(f) = self.main.follow.get() {
            if f.apply(&self.main.scroll, motion_frame) {
                window.request_animation_frame();
            } else {
                self.main.follow.set(None);
            }
        }
        // FEN-404: the scroll-to-bottom button as it is this frame.
        let frame = std::time::Instant::now();
        let (jump_look, jump_fading) = self.main.jump.get().look(frame, ui::reduce_motion());
        if jump_fading {
            window.request_animation_frame();
        }
        let row_count = rows.len();
        // FEN-432: the message jumped to, lit while the list goes there,
        // then fading.
        let reduce = ui::reduce_motion();
        let mut seek = self.main.seek.get().filter(|s| !s.done(s.clock(frame), reduce));
        let lit = seek.map(|s| (s.id.to_string(), s.light(s.clock(frame), reduce)));
        let traces_by_message: std::collections::HashMap<_, _> = self.main.channel.messages.iter().map(|message| (message.id, &message.traces)).collect();
        for row in &mut rows {
            if let Some(traces) = row.key.parse::<u64>().ok().and_then(|id| traces_by_message.get(&id)) {
                row.traces = (*traces).clone();
            }
        }
        let (items, lit_ix, built) = bubbles::bubbles_built(rows, lit.as_ref().map(|(key, (light, _))| (key.as_str(), *light)));
        if lit.as_ref().is_some_and(|(_, (_, changing))| *changing) && !reduce {
            window.request_animation_frame();
        }
        // An earlier page came in: what was at the top stays there. The
        // rows it added are all in front, so the old child moved down by
        // the number of new items (rows plus their time dividers).
        let drawn = self.main.rows_drawn.replace(row_count);
        // FEN-432: the glide, once the last layout is this list's (an
        // earlier page that just came in is put back first, below). FEN-358:
        // child 0 of the list is the earlier-page spinner row, so a
        // message's child index is its item's + 1.
        let anchoring = self.main.older_anchor.get().is_some();
        match (&mut seek, lit_ix) {
            (Some(s), Some(ix)) => {
                let fresh = drawn == row_count && !anchoring;
                let now = s.clock(frame);
                if s.step(&self.main.scroll, ix + 1, fresh, now, reduce) {
                    window.request_animation_frame();
                }
            }
            // Not in the list (any more): nothing to go to.
            (Some(_), None) => seek = None,
            _ => {}
        }
        self.main.seek.set(seek);
        if let Some((ix, from_top)) = self.main.older_anchor.take() {
            let children_before = self.main.scroll.children_count();
            // children = spinner row + items (+ the typing bubble).
            let items_before = children_before.saturating_sub(1 + usize::from(self.main.typing_shown.get()));
            let moved = items.len().saturating_sub(items_before);
            self.main.scroll.scroll_to_item_at(ix + moved, from_top);
        } else if drawn == row_count && self.wants_older_main() {
            // The last layout is this list's, and its top is near: read the
            // page before it (also when the list doesn't fill the view).
            cx.defer_in(window, |this, window, cx| this.load_older_main(window, cx));
        }
        // A failed send wakes nobody, so it shows no typing bubble. A sent
        // one shows it until the owner agent answers (FEN-336): while it is
        // on its way, while no owner agent has taken it, and while one works.
        // FEN-609: when no cloud agent or model is available, suppress the
        // typing indicator and show a restrained prompt guiding the person to
        // sign in or choose a model in the menu bar.
        let owner_working = self.main.channel.working;
        let waiting_for_reply = self.main.channel.awaiting_agent()
            || self.main.pending.iter().any(|p| p.failed.is_none());
        let agent_notice = (!owner_working && waiting_for_reply && self.main.agent_readiness.is_blocked())
            .then(|| self.main.agent_readiness.clone());
        let working = owner_working || (waiting_for_reply && agent_notice.is_none());
        let trailing = working || agent_notice.is_some();
        if trailing && !self.main.typing_shown.get() {
            // The last frame's offset: at the bottom, it stays there with the
            // bubble below the last message in view, not under the box.
            // FEN-693: "at the bottom" is FEN-382's following range, as for a
            // new message. A list a few px short of the bottom was left there,
            // the bubble pushed it past `NEAR`, and the scroll-to-bottom button
            // flashed each time the owner agent started and stopped.
            let at_bottom = follow::near_bottom(&self.main.scroll);
            // A glide on its way already ends at the bottom, bubble included;
            // FEN-432: a jump to a message keeps going there.
            // FEN-964 (from FEN-922): a channel that came back scrolled up
            // (FEN-322) stays put. On its first frame `max_offset` is still the
            // previous project's layout, so `near_bottom` can be wrong, and
            // the bubble or sign-in hint "appearing" pulled it to the bottom.
            if at_bottom
                && !self.main.hold_scroll
                && !self.main.scroll_layout_pending.get()
                && self.main.follow.get().is_none()
                && !self.main.seek_moving()
            {
                self.main.scroll.scroll_to_bottom();
            }
        }
        self.main.typing_shown.set(trailing);
        // FEN-452: what this frame built, measured at the next one; off
        // plan (the items changed with no notify of the window), the next
        // frame builds everything.
        if self.main.cull.borrow_mut().built(&plan, built.keys, built.full, trailing) {
            window.request_animation_frame();
        }
        let empty = self.main.loaded && items.is_empty();
        // FEN-364: no first read yet: say so rather than a blank page
        // (FEN-384: the onboarding's fox, over the list, `waiting.rs`).
        let episode = self.main.wait_episode;
        let overlay = if !self.main.loaded && items.is_empty() {
            self.main.wait_shown.set(true);
            Some(waiting::waiting(episode, self.main.load_failed))
        } else {
            self.main
                .reveal
                .filter(|(at, ..)| waiting::running(at.elapsed(), waiting::FADE_OUT))
                .map(|(_, from, failed)| waiting::leaving(episode, failed, from))
        };
        let revealing = self.main.reveal.is_some_and(|(at, ..)| waiting::running(at.elapsed(), waiting::REVEAL));
        let list = v_flex()
            .id("main-messages")
            .size_full()
            .overflow_y_scroll()
            .track_scroll(&self.main.scroll)
            // FEN-358: scrolling up near the top reads an earlier page.
            .on_scroll_wheel(cx.listener(|this, _: &ScrollWheelEvent, window, cx| {
                // FEN-382: the person scrolling takes over from a glide.
                this.main.follow.set(None);
                // FEN-432: and from a jump to a message (its light fades).
                this.main.stop_seek();
                if this.wants_older_main() {
                    this.load_older_main(window, cx);
                }
            }))
            .px(px(22.0))
            // FEN-318: no title bar above; a little more air at the top.
            .pt(px(20.0))
            // FEN-406: at the bottom, the last message sits fully above the
            // fade drawn over the list's last `LIST_FADE` px.
            .pb(px(LIST_FADE + 8.0))
            .when(empty, |d| {
                d.justify_center().items_center().child(
                    // FEN-414: the project's avatar and a title.
                    self.main_empty(self.main.project.as_deref()),
                )
            })
            // FEN-358: child 0, always there so the messages' child
            // indexes don't shift: the spinner while an earlier page
            // is read.
            .child(
                h_flex()
                    .id("main-older")
                    .debug_selector(|| "main-older".to_owned())
                    .w_full()
                    .justify_center()
                    .when(self.main.loading_older, |d| {
                        d.pb(px(10.0)).child(super::motion_layer::spinner("main-older-spinner"))
                    }),
            )
            .children(items)
            // FEN-318: a typing bubble, not a line of text.
            .when(working, |d| d.child(bubbles::typing(last_rise)))
            // FEN-609: when no agent or model is configured, guide the person
            // to the menu bar instead of spinning the typing dots forever.
            .when_some(agent_notice, |d, readiness| {
                let (hint, button_label, button_id, target_agent) = match readiness {
                    readiness::AgentReadiness::ModelSelectionRequired { agent } => (
                        t("channel_choose_model_hint"),
                        t("channel_choose_model"),
                        "main-agent-choose-model",
                        Some(agent),
                    ),
                    _ => (
                        t("channel_sign_in_agent_hint"),
                        t("channel_open_menubar"),
                        "main-agent-open-menubar",
                        None,
                    ),
                };
                // FEN-1129: a Tab stop like the channel's other buttons, so
                // the keyboard reaches Open menu bar / Choose model.
                let action = ui::key_stop(
                    super::mark_done::message_button(SharedString::from(button_id), None, button_label, window),
                    ui::tab_tier::CHANNEL,
                    false,
                )
                .debug_selector(move || button_id.to_owned())
                .on_click(cx.listener(move |this, _, _, cx| {
                    readiness::open_menubar_panel(target_agent.as_deref());
                    this.refresh_agent_readiness(cx);
                }))
                .into_any_element();
                d.child(bubbles::agent_notice(hint, action, last_rise))
            });
        let list = if revealing { waiting::reveal(episode, list) } else { list.into_any_element() };
        // FEN-406: the list ends above the composer (Grok Bot's input dock is
        // a block under its transcript too), and its last `LIST_FADE` px fade
        // into the background, so a message scrolled past the bottom
        // dissolves instead of being cut flat against the capsule's top edge
        // and showing beside its rounded corners. The fade is one static
        // quad with no handlers: wheel and clicks reach the list beneath it,
        // and it asks for no frames (FEN-392). The scroll-to-bottom button
        // (FEN-404) and the scrollbar (FEN-416) come after it, so they are
        // drawn over the fade, not dimmed.
        div()
            .id("main-list")
            .debug_selector(|| "main-list".to_owned())
            .relative()
            .size_full()
            .child(list)
            .child(
                div()
                    .debug_selector(|| "main-list-fade".into())
                    .absolute()
                    .left_0()
                    .right_0()
                    .bottom_0()
                    .h(px(LIST_FADE))
                    .bg(linear_gradient(
                        0.0,
                        linear_color_stop(c("background"), 0.0),
                        linear_color_stop(c("background").opacity(0.0), 1.0),
                    )),
            )
            // FEN-384: the waiting fox over the empty list, fading out as
            // the messages fade in.
            .children(overlay.map(|o| {
                div().absolute().top_0().left_0().size_full().flex().items_center().justify_center().child(o)
            }))
            // FEN-416: the scrollbar, drawn over the fade like the button.
            .child(self.main_scrollbar(cx))
            .when_some(jump_look, |d, look| d.child(self.main_jump_button(look, cx)))
            // After the list, so it sees the list's offsets as laid out.
            .child(self.main_jump_watch())
            .into_any_element()
    }

    /// FEN-404: decides after layout whether the scroll-to-bottom button
    /// shows: the list is loaded, not gliding, and further than
    /// `follow::NEAR` from the bottom. Only a change asks for a frame.
    fn main_jump_watch(&self) -> impl IntoElement {
        let scroll = self.main.scroll.clone();
        let jump = self.main.jump.clone();
        let layout_pending = self.main.scroll_layout_pending.clone();
        let wanted = self.main.loaded && self.main.follow.get().is_none();
        canvas(
            move |_, window, _| {
                layout_pending.set(false);
                let away = wanted && !follow::near_bottom(&scroll);
                let mut j = jump.get();
                if j.set(away, std::time::Instant::now(), ui::reduce_motion()) {
                    jump.set(j);
                    window.request_animation_frame();
                }
            },
            |_, _, _, _| {},
        )
        .absolute()
        .size_0()
    }

    /// FEN-404: the down arrow centred over the bottom of the list
    /// (`f_card`, hairline edge, soft shadow), with
    /// FEN-370's ladder for a filled `f_card`: hover `f_expanded`, press
    /// `f_field`.
    fn main_jump_button(&self, look: jump::Look, cx: &mut Context<Self>) -> impl IntoElement {
        let shown = self.main.jump.get().shown;
        let unread = self.main.jump.get().unread;
        let size = jump::SIZE * look.scale;
        h_flex()
            .absolute()
            .left_0()
            .right_0()
            .bottom(px(jump::BOTTOM - look.lower))
            .h(px(jump::SIZE))
            .justify_center()
            .items_center()
            .opacity(look.opacity)
            .child(
                div()
                    .id("main-jump-bottom")
                    .debug_selector(|| "main-jump-bottom".to_owned())
                    .group("main-jump")
                    .relative()
                    .size(px(size))
                    .rounded_full()
                    .flex()
                    .items_center()
                    .justify_center()
                    .bg(c("f_card"))
                    .border_1()
                    .border_color(c("f_line"))
                    .shadow(vec![BoxShadow {
                        color: gpui::black().opacity(0.18),
                        offset: point(px(0.0), px(2.0)),
                        blur_radius: px(8.0),
                        spread_radius: px(0.0),
                        inset: false,
                    }])
                    .when(shown, |d| {
                        d.cursor_pointer()
                            .hover(|s| s.bg(c("f_expanded")))
                            .active(|s| s.bg(c("f_field")))
                            .on_mouse_down(MouseButton::Left, |_, _, cx| cx.stop_propagation())
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.jump_main_to_bottom();
                                cx.notify();
                            }))
                    })
                    .child(
                        ui::icon("arrow-down", 15.0 * look.scale, c("f_muted"))
                            .group_hover("main-jump", |s| s.text_color(c("f_text"))),
                    )
                    // A message came in further down.
                    .when(unread, |d| {
                        d.child(
                            div()
                                .id("main-jump-unread")
                                .debug_selector(|| "main-jump-unread".to_owned())
                                .absolute()
                                .top(px(-1.0))
                                .right(px(-1.0))
                                .size(px(10.0))
                                .rounded_full()
                                .bg(c("ok"))
                                .border_2()
                                .border_color(c("background")),
                        )
                    }),
            )
    }

    /// FEN-404: the button's click. Glides down like a new message does
    /// (FEN-382's drawer curve), or jumps with Reduce motion on.
    pub(super) fn jump_main_to_bottom(&mut self) {
        if ui::reduce_motion() {
            self.main.follow.set(None);
            self.main.scroll.scroll_to_bottom();
        } else {
            let from = self.main.scroll.offset().y;
            self.main.follow.set(Some(follow::Follow::new(from, self.main.motion_now())));
        }
    }
}

pub(super) mod bubbles;
mod derived;
mod empty;
mod enter;
mod follow;
pub(super) mod grow;
#[cfg(test)]
mod grow_tests;
mod jump;
mod proposal;
mod forms;
pub(super) fn shown_form_answer(field: &board::FormField, text: &str) -> String {
    forms::shown_answer(field, text)
}
#[cfg(test)]
mod jump_tests;
mod quote;
pub(super) mod readiness;
mod waiting;
#[cfg(test)]
mod waiting_tests;
#[cfg(test)]
mod quote_tests;
pub(super) mod scrollbar;
mod seek;
pub(super) mod sweep;
#[cfg(feature = "qa")]
pub(super) mod churn;
pub(in crate::app) mod cull;
pub(crate) use seek::set_preview_clock as set_seek_clock;
#[cfg(test)]
mod seek_tests;
#[cfg(test)]
mod scrollbar_tests;
#[cfg(test)]
mod cull_tests;
#[cfg(test)]
mod scroll_hold_tests;
#[cfg(test)]
mod enter_tests;
mod images;
pub(super) mod disk_cache;
#[cfg(test)]
mod startup_flash_tests;
pub(super) mod thumbs;

pub(super) fn agenda_event(message: &board::MainMessage) -> bool {
    if message.proposal.as_ref().is_some_and(|p| p.action == "agenda") {
        return true;
    }
    message.system && (message.author == "agenda" || (message.author == "system" && message.body == "Agenda updated"
        && message.event.as_ref().is_some_and(|event| event.number == 0 && event.title.is_empty() && event.status.is_empty()
            && event.r#ref.is_empty() && (event.state.is_empty() || event.state == "agenda_updated"))))
}

fn reply_failure_notice(message: &board::MainMessage) -> bool {
    message.agent && message.author == "owner" && matches!(message.notice.as_str(), "reply_failed" | "reply_retrying")
}

/// FEN-922: drops the owner's sign-in notices about messages not yet
/// answered (after `handled`) while the channel shows its own sign-in hint.
pub(super) fn hide_sign_in_notices_under_hint(visible: &mut Vec<&board::MainMessage>, handled: Option<u64>) {
    let handled = handled.unwrap_or(0);
    visible.retain(|m| !(m.agent && m.author == "owner" && m.notice == "agent_sign_in" && m.id > handled));
}

fn resolved_event_status<'a>(requests: Option<&'a [board::Request]>, event: &'a board::MainEvent) -> &'a str {
    requests
        .and_then(|list| list.iter().find(|r| r.number == event.number))
        .map_or(event.status.as_str(), |r| r.status.as_str())
}

fn routine_thread_event(message: &board::MainMessage, requests: Option<&[board::Request]>) -> bool {
    if !message.system {
        return false;
    }
    let Some(event) = message.event.as_ref() else {
        return false;
    };
    if !event.trigger.is_empty() {
        return true;
    }
    requests
        .and_then(|list| list.iter().find(|r| r.number == event.number))
        .is_some_and(|r| !r.trigger.is_empty())
}

/// FEN-548: filter hidden system events (agenda, routine-opened threads),
/// deduplicate by message id, and within each contiguous run of thread-event
/// rows keep only each thread's newest occurrence at its newest position.
pub(super) fn visible_channel_messages<'a>(
    messages: &'a [board::MainMessage],
    requests: Option<&[board::Request]>,
) -> Vec<&'a board::MainMessage> {
    let mut seen_ids = std::collections::HashSet::with_capacity(messages.len());
    let mut filtered: Vec<&'a board::MainMessage> = Vec::with_capacity(messages.len());
    for m in messages {
        if agenda_event(m) || reply_failure_notice(m) || routine_thread_event(m, requests) {
            continue;
        }
        if m.id != 0 && !seen_ids.insert(m.id) {
            continue;
        }
        filtered.push(m);
    }
    let mut keep = vec![false; filtered.len()];
    let mut seen_in_run = std::collections::HashSet::new();
    let mut kept = 0usize;
    for (i, m) in filtered.iter().enumerate().rev() {
        if m.system {
            if let Some(event) = m.event.as_ref().filter(|e| e.number > 0) {
                if !seen_in_run.insert(event.number) {
                    continue;
                }
            } else {
                seen_in_run.clear();
            }
        } else {
            seen_in_run.clear();
        }
        keep[i] = true;
        kept += 1;
    }
    let mut out = Vec::with_capacity(kept);
    for (m, keep) in filtered.into_iter().zip(keep) {
        if keep {
            out.push(m);
        }
    }
    out
}

fn mentions(body: &str, key: &str, number: u64) -> bool {
    let reference = format!("{key}-{number}");
    !key.is_empty()
        && body.match_indices(&reference).any(|(i, _)| {
            !body[i + reference.len()..].starts_with(|c: char| c.is_ascii_digit())
                && !body[..i].ends_with(|c: char| c.is_ascii_alphanumeric() || c == '-')
        })
}

/// Which owner-agent reply carries each thread's Mark done, as reply id →
/// thread numbers. FEN-338: only the threads the reply itself says it asks
/// the person to accept (`reviews`, stored by the board), never threads its
/// text names. FEN-412: every reply that lists a thread carries it (a
/// thread listed in #346 and again in #348 shows in both), and since
/// button, Done or nothing is the thread's current status
/// (`reply_mark_done`), marking it done or reopening it anywhere changes
/// them all at once.
pub(super) fn review_replies(messages: &[board::MainMessage]) -> std::collections::BTreeMap<u64, Vec<u64>> {
    let mut out: std::collections::BTreeMap<u64, Vec<u64>> = Default::default();
    for m in messages.iter().filter(|m| m.agent) {
        for &n in &m.reviews {
            let v = out.entry(m.id).or_default();
            if !v.contains(&n) {
                v.push(n);
            }
        }
    }
    out
}

/// FEN-338: a reply's review-list items as (text up to the item's end,
/// thread), for the threads in `numbers` (those whose button this reply
/// carries), and the text after the last one. Anchors that don't fit the
/// body (out of order, past its end, inside a character) are ignored:
/// those threads' buttons go under the message.
pub(super) fn split_items<'a>(m: &'a board::MainMessage, numbers: &[u64]) -> (Vec<(&'a str, u64, bool)>, &'a str) {
    let mut parts = Vec::new();
    let mut from = 0;
    for item in &m.review_items {
        if !numbers.contains(&item.number)
            || item.end <= from
            || item.end > m.body.len()
            || !m.body.is_char_boundary(item.end)
        {
            continue;
        }
        parts.push((m.body[from..item.end].trim(), item.number, item.reopen));
        from = item.end;
    }
    (parts, m.body[from..].trim())
}

/// The newest channel message about a thread: the owner agent's mentioning
/// it (KEY-n as a whole word), else its event line.
fn channel_message_about(messages: &[board::MainMessage], key: &str, number: u64) -> Option<u64> {
    let mentions = |body: &str| mentions(body, key, number);
    let event = |m: &board::MainMessage| m.system && m.event.as_ref().is_some_and(|e| e.number == number);
    let last_event = messages.iter().rposition(event);
    // The owner agent's answer to that event (or a later word on the
    // thread) says more than the bare line.
    let reply = messages.iter().enumerate().rev().find(|(i, m)| {
        m.agent && mentions(&m.body) && last_event.is_none_or(|e| *i > e)
    });
    reply.map(|(_, m)| m.id).or_else(|| last_event.map(|i| messages[i].id))
}

impl FennecWindow {
    /// FEN-338 / FEN-698: turns derived review/reopen sections into bubble
    /// sections, grouping consecutive reopen summary items into a compact
    /// single-line list that collapses when there are more than 8 items.
    fn build_channel_sections(
        &self,
        project: &str,
        key: &str,
        message: u64,
        raw_sections: Vec<derived::DerivedSection>,
        texts: Vec<Option<Entity<gpui_base::text::TextViewState>>>,
        window: &mut Window,
        cx: &Context<Self>,
    ) -> Vec<bubbles::Section> {
        let mut out = Vec::new();
        let mut parsed_iter = texts.into_iter();
        let mut reopen_lead: Option<(SharedString, Option<Entity<gpui_base::text::TextViewState>>)> = None;
        let mut reopen_group: Vec<(u64, SharedString, SharedString)> = Vec::new();

        let flush_reopen = |out: &mut Vec<bubbles::Section>,
                            lead: &mut Option<(SharedString, Option<Entity<gpui_base::text::TextViewState>>)>,
                            group: &mut Vec<(u64, SharedString, SharedString)>,
                            window: &mut Window| {
            if group.is_empty() {
                return;
            }
            let items = std::mem::take(group);
            let (lead_text, lead_parsed) = match lead.take() {
                Some((t, p)) => (Some(t), p),
                None => (None, None),
            };
            let element = self.compact_reopen_list(project, message, items, window, cx);
            out.push(bubbles::Section::Compact { lead: lead_text, parsed: lead_parsed, element });
        };

        for section in raw_sections {
            let parsed = parsed_iter.next().flatten();
            match section {
                derived::DerivedSection::Review { text, number } => {
                    flush_reopen(&mut out, &mut reopen_lead, &mut reopen_group, window);
                    let button = self.reply_mark_done(project, key, message, number, window, cx);
                    out.push(bubbles::Section::Review {
                        text,
                        parsed,
                        actions: button.into_iter().collect(),
                    });
                }
                derived::DerivedSection::Reopen { lead, number, reference, summary } => {
                    if let Some(lead_text) = lead {
                        if !reopen_group.is_empty() {
                            flush_reopen(&mut out, &mut reopen_lead, &mut reopen_group, window);
                        }
                        reopen_lead = Some((lead_text, parsed));
                    }
                    reopen_group.push((number, reference, summary));
                }
            }
        }
        flush_reopen(&mut out, &mut reopen_lead, &mut reopen_group, window);
        out
    }

    /// FEN-698 (#2433): daily self-accepted reopen items are collapsed by
    /// default behind a quiet "View all N items" toggle so the message reads
    /// as a short summary; expanding shows compact single-line rows (thread
    /// ref + truncated title on the left, quiet Reopen button or Reopened
    /// status label on the right).
    fn compact_reopen_list(
        &self,
        project: &str,
        message: u64,
        items: Vec<(u64, SharedString, SharedString)>,
        window: &mut Window,
        cx: &Context<Self>,
    ) -> AnyElement {
        let total = items.len();
        let expanded = self.main.reopen_expanded.contains(&(project.to_owned(), message));

        let mut list = v_flex()
            .debug_selector(move || format!("reopen-list-{message}"))
            .w_full()
            .min_w_0()
            .gap(px(2.0));

        if expanded {
            for (number, reference, summary) in items {
                let project_for_ref = project.to_owned();
                let ref_el = ui::key_stop(
                    div()
                        .id(SharedString::from(format!("reopen-ref-{message}-{number}")))
                        .flex_none()
                        .text_size(px(13.0))
                        .font_weight(FontWeight::MEDIUM)
                        .text_color(c("f_text"))
                        .underline()
                        .rounded(px(4.0))
                        .px(px(2.0))
                        .cursor_pointer()
                        .hover(|s| s.bg(c("f_text").opacity(0.10)))
                        .active(|s| s.bg(c("f_text").opacity(0.20)))
                        .on_mouse_down(MouseButton::Left, |_, _, cx| cx.stop_propagation())
                        .on_click(cx.listener(move |this, ev: &ClickEvent, window, cx| {
                            cx.stop_propagation();
                            let return_focus = ev.is_keyboard().then(|| this.opener_focus(window, cx)).flatten();
                            this.open_thread_from(project_for_ref.clone(), number, return_focus, window, cx);
                        }))
                        .child(reference),
                    ui::tab_tier::CHANNEL,
                    false,
                );
                let left = h_flex()
                    .flex_1()
                    .min_w_0()
                    .items_center()
                    .gap(px(6.0))
                    .child(ref_el)
                    .when(!summary.is_empty(), |d| {
                        d.child(
                            div()
                                .flex_1()
                                .min_w_0()
                                .truncate()
                                .text_size(px(13.0))
                                .text_color(c("f_text"))
                                .child(summary),
                        )
                    });
                let action = self.reply_reopen(project, message, number, window, cx);
                list = list.child(
                    h_flex()
                        .debug_selector(move || format!("reopen-row-{message}-{number}"))
                        .w_full()
                        .min_w_0()
                        .h(px(24.0))
                        .gap(px(8.0))
                        .items_center()
                        .child(left)
                        .children(action),
                );
            }
        }

        let project_key = project.to_owned();
        let (id, selector, label) = if expanded {
            (
                SharedString::from(format!("reopen-summary-less-{message}")),
                format!("reopen-summary-less-{message}"),
                t("reopen_summary_less"),
            )
        } else {
            let label = if total == 1 {
                t("reopen_summary_one")
            } else {
                tf("reopen_summary_more", &[("n", &total.to_string())])
            };
            (
                SharedString::from(format!("reopen-summary-more-{message}")),
                format!("reopen-summary-more-{message}"),
                label,
            )
        };
        let forget = id.clone();
        let toggle = ui::key_stop(super::mark_done::compact_quiet_button(id, label, window), ui::tab_tier::CHANNEL, false)
            .debug_selector(move || selector.clone())
            .on_click(cx.listener(move |this, _, _, cx| {
                cx.stop_propagation();
                hover_fade::forget(&forget);
                let key = (project_key.clone(), message);
                if !this.main.reopen_expanded.remove(&key) {
                    this.main.reopen_expanded.insert(key);
                }
                cx.notify();
            }));
        list = list.child(h_flex().w_full().justify_end().when(expanded, |d| d.mt(px(2.0))).child(toggle));

        list.into_any_element()
    }

    /// FEN-312: a thread event as a centred line: status, reference and
    /// title; a click opens the thread (FEN-316: its session modal). Mark
    /// done is under the owner agent's reply, not here (one hover per row).
    fn event_line(&self, project: &str, key: &str, m: &board::MainMessage, cx: &mut Context<Self>) -> AnyElement {
        let Some(e) = &m.event else {
            return div()
                .text_size(px(12.0))
                .text_color(c("f_muted"))
                .child(m.body.clone())
                .into_any_element();
        };
        // Events retain their historical snapshot. Render the current request
        // state, refreshed by the existing board change subscription, even
        // when an owner-agent status action posts no new channel message.
        let status = resolved_event_status(self.requests.get(project).map(Vec::as_slice), e);
        let status_selector = format!("main-event-status-{}-{status}", m.id);
        let project = project.to_owned();
        let number = e.number;
        let reference = if key.is_empty() { format!("#{number}") } else { format!("{key}-{number}") };
        // FEN-677: a Tab stop from the message box; Enter opens the thread.
        ui::key_stop(h_flex().id(SharedString::from(format!("main-event-{}", m.id))), ui::tab_tier::CHANNEL, true)
            .debug_selector({
                let id = m.id;
                move || format!("main-event-{id}")
            })
            .max_w_full()
            .min_w_0()
            .gap(px(8.0))
            .px(px(9.0))
            .py(px(3.0))
            .rounded(px(10.0))
            .cursor_pointer()
            .hover(|s| s.bg(c("f_line")))
            .active(|s| s.bg(ui::press_bg()))
            .text_size(px(12.0))
            .on_click(cx.listener(move |this, ev: &ClickEvent, window, cx| {
                let return_focus = ev.is_keyboard().then(|| this.opener_focus(window, cx)).flatten();
                this.open_thread_from(project.clone(), number, return_focus, window, cx);
            }))
            .child(ui::status_pill(status).debug_selector(move || status_selector.clone()).flex_none())
            .child(div().flex_none().text_color(c("f_muted")).child(reference))
            .child(
                div()
                    .min_w_0()
                    .overflow_hidden()
                    .text_ellipsis()
                    .whitespace_nowrap()
                    .text_color(c("f_muted"))
                    .child(e.title.clone()),
            )
            .into_any_element()
    }
}
