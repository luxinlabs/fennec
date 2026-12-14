//! The window (docs/desktop-app.md): Projects and Sessions on the left; the
//! open project (its owner agent's channel beside its Sessions) or session
//! (herdr-app's terminal) on the right. A thread opens as its agent's
//! terminal in the session modal (FEN-316).

mod activity;
mod card_preview;
mod file_preview;
mod attachment_audio;
mod cloud;
mod kept_views;
mod computer;
mod context_menu;
mod glide;
mod local_state;
pub(crate) mod startup_cache;
use local_state::SideTab;
mod main_channel;
mod leaving;
pub(crate) mod motion;
mod motion_layer;
#[cfg(target_os = "macos")]
mod native_motion;
mod panes;
pub(crate) mod root;
mod row_motion;
mod session_modal;
mod thread_peek;
pub(crate) mod skeleton;
pub(crate) mod swap;
mod mark_done;
mod hover_fade;
mod request_attachments;
mod tab_close;
mod tabs;
mod thread_refs;
mod rail;
mod project_panel;
mod usage_panel;
mod model_order;
mod fenbase;
mod developer;
mod segment_slide;
pub(crate) mod screen_motion;
mod summary_panel;
mod request_list;
mod wakeups;
mod monitors;
mod main_composer;
mod nav_history;
mod keyboard;
mod list_resize;
mod rail_resize;
#[cfg(test)]
mod keyboard_tests;
#[cfg(test)]
mod preview_focus_tests;
#[cfg(test)]
mod copy_tests;
#[cfg(test)]
mod idle_redraw_tests;
#[cfg(test)]
mod thread_open_tests;
#[cfg(test)]
mod board_scope_tests;
#[cfg(test)]
mod channel_cache_tests;
#[cfg(test)]
mod typing_bubble_tests;
#[cfg(test)]
mod triggers_live_tests;
#[cfg(test)]
mod project_archive_tests;
#[cfg(test)]
mod monitors_live_tests;
#[cfg(test)]
mod load_failure_tests;
#[cfg(test)]
mod column_layout_tests;
#[cfg(test)]
mod list_motion_tests;
#[cfg(test)]
mod list_resize_tests;
#[cfg(test)]
mod rail_resize_tests;
#[cfg(test)]
mod other_sessions_tests;

use crate::board::{self, Project, Request};
use crate::hc::{Core, EventLines, Stream};
use crate::i18n::{t, tf};
use crate::sessions::{self, Session, State, thread_sessions_to_end};
use crate::terminal::{TerminalEvent, TerminalView};
use crate::ui::{self, Hairline as _, c};
use gpui::prelude::FluentBuilder as _;
use gpui::*;
use gpui_base::input::{Input, InputEditorStyle, InputEvent, InputState, TextareaState};
use gpui_base::{Textarea, h_flex, v_flex};
use gpui_shell::action::ShellAction;
use std::collections::{HashMap, HashSet};
use std::sync::Arc;
use std::time::Duration;

#[derive(Clone, PartialEq)]
pub(crate) enum Route {
    AppSettings,
    Project(String),
    Session(String),
    /// A project's settings, on one of its tabs.
    Settings(String, crate::project_settings::Tab),
}

/// The New project dialog's fields.
/// FEN-195: a new project needs only its name. Description and repository are
/// set in the project's settings, and the agent is picked per request.
struct NewProject {
    name: Entity<InputState>,
    /// FEN-603: Create was pressed and the board hasn't answered yet; a
    /// second Enter or click is ignored (it made a second project).
    creating: bool,
    _enter: Subscription,
    /// FEN-1080: the keyboard-focused button that opened the dialog, to give
    /// focus back on cancel/Esc if it is still drawn.
    return_focus: Option<FocusHandle>,
}

pub struct FennecWindow {
    /// The Main channel page (FEN-291).
    pub(crate) main: main_channel::MainState,
    /// FEN-368: the cached panes and the layer painting what moves over
    /// them, made on the first frame.
    panes: Option<panes::Panes>,
    activity_send: Option<async_channel::Sender<(serde_json::Value, Option<Arc<Core>>)>>,
    activity_input: serde_json::Value,
    activity: serde_json::Value,
    /// The last program each terminal was seen running. An activity result
    /// replaces `activity` whole, and one that briefly lacks a terminal would
    /// flash its icon back to the plain terminal glyph (FEN-161).
    programs_seen: HashMap<String, serde_json::Value>,
    cloud_listing: serde_json::Value,
    _observe_activation: Option<Subscription>,
    /// FEN-392: `terminals_shown` when the window was last notified of them.
    terminals_shown: u64,
    /// FEN-392: counts `update_terminals` calls (`start_layout` looks again only after one).
    terminals_gen: u64,
    cloud_generation: u64,
    cloud_task: Option<Task<()>>,
    cloud_views: HashMap<String, String>,
    /// FEN-468: each cloud view's state file (`FENNEC_VIEW_STATE`) and the
    /// state last written to it (true: hidden).
    view_states: HashMap<String, (std::path::PathBuf, Option<bool>)>,
    /// FEN-468: cloud views an older build left running were ended once.
    old_views_retired: bool,
    cloud_attach_pending: std::collections::HashSet<String>,
    cloud_attach_failed: std::collections::HashSet<String>,
    /// What `fen attach` printed before it exited, shown with "try again".
    cloud_attach_error: HashMap<String, String>,
    /// FEN-1122: kept cloud views, least recently shown first.
    cloud_seen: Vec<String>,
    /// FEN-1122: automatic re-attaches of a view (count, since).
    cloud_reconnects: HashMap<String, (u32, std::time::Instant)>,
    /// FEN-1122: a re-attach waits until then.
    cloud_reconnect_at: HashMap<String, std::time::Instant>,
    cloud_events: Option<EventLines>,
    core: Option<Arc<Core>>,
    core_error: Option<String>,
    events: Option<EventLines>,
    sessions: Vec<Session>,
    pub(crate) projects: Vec<Project>,
	pub(crate) board_scope: Option<board::Scope>,
    deleted_projects: std::collections::HashSet<String>,
    pub(crate) requests: HashMap<String, Vec<Request>>,
    /// FEN-398: lists whose first read failed (`"requests:<project>"`,
    /// `"monitors:<project>"`, usage). FEN-764: they keep the skeleton, and
    /// show `skeleton::failed` only once the reads have kept failing for
    /// `skeleton::FAILED_AFTER` (`Failures::shown`; `read_failed` redraws
    /// then), until a read succeeds.
    pub(crate) load_failed: skeleton::Failures,
    /// FEN-472: what is left of the agents' subscriptions (`usage_panel`).
    usage: Option<usage_panel::Usage>,
    /// A usage read (with its retries) is under way.
    usage_reading: bool,
    usage_reset: usage_panel::ResetState,
    /// Usages is redrawn once a minute while it is shown (#755).
    side_ticking: bool,
    /// THI-101: a status the user just set (Mark done / Reopen), shown at
    /// once while the board write runs. Board fetches still report the old
    /// status until the write lands, so it is applied over them until a
    /// fetch agrees or the write fails.
    status_override: HashMap<(String, u64), String>,
    request_lists: HashMap<String, request_list::State>,
    pub(crate) route: Option<Route>,
    pub(crate) terms: HashMap<String, Entity<TerminalView>>,
    pub(crate) search: Entity<InputState>,
    request_images: request_attachments::Drafts,
    image_viewer: Option<request_attachments::Viewer>,
    preview_metadata: HashMap<(String, String), file_preview::PreviewMeta>,
    preview_metadata_loading: HashSet<(String, String)>,
    /// FEN-867: what had the keyboard focus when a preview or image opened,
    /// given back when it closes (`viewer_refocus`, applied on the next render).
    viewer_return: Option<FocusHandle>,
    viewer_refocus: bool,
    session_modal: Option<session_modal::SessionModal>,
    /// FEN-1175: the last screen read of each working agent shown in a
    /// thread's Overview, by address, and the reads in flight.
    thread_peek: HashMap<String, thread_peek::Peek>,
    peek_reads: thread_peek::Reads,
    login_admission: Option<String>,
    /// The last-saved project and drafts, kept across restarts (THI-121).
    local_state: local_state::Saved,
    /// FEN-296: the tab shown in the column beside a channel (saved).
    side_tab: local_state::SideTab,
    /// FEN-926: each project's Wakeups feed (heatmap + lazy-loaded timeline).
    wakeups_feeds: HashMap<String, board::WakeupsFeed>,
    wakeups_loading_more: HashSet<String>,
    wakeups_errors: HashMap<String, String>,
    wakeups_collapsed: HashSet<String>,
    wakeups_toggle_gen: HashMap<String, u64>,
    /// FEN-619: whether the sidebar's Archived projects list is expanded.
    archived_projects_open: bool,
    /// FEN-1322: each project's monitors as last read.
    monitors: HashMap<String, monitors::Monitors>,
    /// FEN-318: the project details panel is closed (its × button).
    side_hidden: bool,
    /// FEN-318: the sidebar shows its search field (focused or holding a
    /// query), as of the last frame.
    search_shown: std::cell::Cell<bool>,
    /// FEN-677: the search result ↑/↓ picked (Enter opens it), as an
    /// index into `search_hits`; back to the first when the query changes.
    search_pick: usize,
    /// FEN-677: Settings' scroll, for Page Down, ↓ and Space.
    pub(crate) settings_scroll: ScrollHandle,
    /// FEN-677: the open thread detail or New project dialog; Tab cycles
    /// inside it (`keyboard::trap`).
    overlay_focus: FocusHandle,
    /// FEN-677: the sidebar's project rows as Tab stops, by project id.
    rail_stops: std::cell::RefCell<HashMap<String, FocusHandle>>,
    /// FEN-318: the Sessions card under the pointer and the full-summary
    /// panel shown for it, left of the right column (summary_panel.rs).
    summary: summary_panel::SummaryHover,
    /// FEN-302: a Mark done from the Sessions list or the session modal,
    /// held back a few seconds so Undo can take it back.
    just_done: Option<mark_done::JustDone>,
    done_generation: u64,
	local_profiles: std::collections::BTreeMap<String, local_state::Saved>,
	local_profiles_dirty: bool,
    /// The project reopened from the last run, until the board confirms it exists.
    restored_project: Option<String>,
    /// FEN-1084: `projects` is still the list cached on disk at launch; the
    /// daemon has not answered for this board yet.
    pub(crate) projects_cached: bool,
    opening_thread_session: bool,
    notice: Option<String>,
    /// FEN-125: the rail button that grows under the pointer, as in Slack.
    rail_hover: rail::RailHover,
    rail_drag: rail::RailDrag,
    /// Settings → the models Fennec replies on, in order (FEN-650).
    model_order: model_order::ModelOrder,
    /// FEN-1327: the hidden developer panel (Control-click the sidebar's
    /// avatar five times). Nothing else in the window leads to Fenbase.
    developer: developer::Developer,
    /// The developer panel's Fenbase connection, through the daemon
    /// (FEN-1170); read only while the daemon's `fenbase` switch is on.
    fenbase: fenbase::Fenbase,
    /// FEN-203: the places visited, for back and forward.
    history: nav_history::History,
    /// Request cards easing to a new place after their status moved them.
    list_glide: glide::Shared,
    /// FEN-430: what each active thread card and group label showed when last
    /// rendered, so one that leaves can fade out as it was.
    list_ghosts: std::cell::RefCell<HashMap<String, ListGhost>>,
    /// The project's request list, scrolled back to its top by ⌘N (FEN-106).
    list_scroll: ScrollHandle,
    pub(crate) list_resize: list_resize::State,
    list_resize_from_auto: bool,
    /// FEN-304: dragging the sidebar's right edge.
    pub(crate) rail_resize: rail_resize::State,
    focus: FocusHandle,
    pending_focus: Option<String>,
    confirmed_session: Option<String>,
    prefix: bool,
    close_others: Option<Vec<String>>,
    /// This Mac's login name (`$USER`). Writes are signed with `author()`,
    /// which prefers the account's name (FEN-631).
    pub(crate) me: String,
    context_menu: Option<context_menu::ContextMenu>,
    /// Dialogs and menus fading out after they closed (FEN-372).
    leaving: Vec<leaving::Leaving>,
    /// FEN-1102: armed when focus goes back to a dialog's opener; if the
    /// next frame no longer draws it, focus falls back instead of going nowhere.
    opener_fallback: Option<(Subscription, std::time::Instant)>,
    new_project: Option<NewProject>,
    /// A session asked for and not yet listed: shown once it appears.
    starting: Option<String>,
    /// FEN-749: the agents the sidebar Sessions + offers (`/v1/agents`).
    rail_agents: Option<Vec<String>>,
    pub(crate) settings: crate::project_settings::State,
    pub(crate) app_preferences: crate::app_preferences::State,
    /// Settings › Cloud computer export/import dialog (THI-188).
    pub(crate) archive: Option<crate::app_archive::Dialog>,
    creating_local: bool,
    has_connected: bool,
    /// This Mac's own core (Fennec's instance), for local shell tabs.
    local: Option<Arc<Core>>,
    /// Local shells by the session they sit beside (`fennec.shell-of`), in order.
    shells: HashMap<String, Vec<String>>,
    shell_names: HashMap<String, String>,
    directories: HashMap<String, String>,
    /// The tab shown in each session: a local shell's `local:<address>`, else the agent's.
    tab: HashMap<String, String>,
    layout: tabs::Layout,
    pub(crate) _subs: Vec<Subscription>,
    pub(crate) _tasks: Vec<Task<()>>,
}

impl FennecWindow {
    /// FEN-631: who the board records as the author of what the person
    /// writes here: the signed-in account's name, so every device signs the
    /// same way; this Mac's login name only until the profile is read.
    pub(crate) fn author(&self) -> String {
        self.app_preferences.profile_name.clone().unwrap_or_else(|| self.me.clone())
    }

    pub fn new(
        requests: async_channel::Receiver<crate::mods::Request>,
        window: &mut Window,
        cx: &mut Context<Self>,
        app_preferences: crate::app_preferences::State,
    ) -> Self {
        Self::build_with_preferences(requests, window, cx, true, app_preferences)
    }

    fn build(
        requests: async_channel::Receiver<crate::mods::Request>,
        window: &mut Window,
        cx: &mut Context<Self>,
        connect: bool,
    ) -> Self {
        Self::build_with_preferences(requests, window, cx, connect, Default::default())
    }

    fn build_with_preferences(
        requests: async_channel::Receiver<crate::mods::Request>,
        window: &mut Window,
        cx: &mut Context<Self>,
        connect: bool,
        app_preferences: crate::app_preferences::State,
    ) -> Self {
        let search = cx.new(|cx| {
            InputState::new(window, cx)
                .placeholder(t("search"))
                .clean_on_escape()
        });
        let main = main_channel::MainState::new(window, cx);
        let mut subs = vec![
            Self::main_subscription(&main.input, window, cx),
            cx.subscribe_in(&search, window, |this, _, ev: &InputEvent, window, cx| match ev {
                InputEvent::Change => {
                    this.search_pick = 0;
                    cx.notify()
                }
                // FEN-675: Enter opens the first project the search keeps;
                // FEN-677: or the one ↑/↓ picked.
                InputEvent::PressEnter { .. } => this.open_search_hit(window, cx),
                _ => {}
            }),
        ];
        subs.push(cx.observe_window_activation(window, |this, window, cx| {
            if window.is_window_active()
                && !this.prefix
                && this.close_others.is_none()
                && this.new_project.is_none()
                && this.image_viewer.is_none()
                && this.session_modal.is_none()
                && this.context_menu.is_none()
            {
                if let Some(Route::Session(id)) = &this.route {
                    this.pending_focus = Some(this.shown_tab(id));
                    cx.notify();
                }
            }
        }));
        // FEN-468 / FEN-735: keep cloud views live whenever the window is
        // visible (even when unfocused, matching FEN-634); hold output only
        // when occluded, minimized, in a hidden Space, or not the shown tab.
        // FEN-1041: invalidate in-flight telemetry timers when backgrounded or
        // minimized/hidden, matching iOS FEN-1039.
        subs.push(cx.observe_window_activation(window, |this, window, _| {
            this.sync_view_states(window);
            if !window.is_window_active() {
                crate::telemetry::set_timing_active(false);
            } else if window.is_visible() {
                crate::telemetry::set_timing_active(true);
            }
        }));
        // FEN-634: pause motion animations when occluded/minimized/hidden and resume immediately on reveal.
        subs.push(cx.observe_window_visibility(window, |this, visibility, window, cx| {
            this.sync_view_states(window);
            if !visibility.is_visible() {
                crate::telemetry::set_timing_active(false);
            } else if window.is_window_active() {
                crate::telemetry::set_timing_active(true);
            }
            motion_layer::on_visibility_change(window, visibility, cx);
        }));
        subs.push(cx.observe_window_appearance(window, |this, window, cx| {
            if crate::preview::active() && std::env::var("FENNEC_PREVIEW_THEME").is_ok() {
                return;
            }
            if this.app_preferences.value.theme != "system" {
                return;
            }
            let dark = matches!(
                window.appearance(),
                WindowAppearance::Dark | WindowAppearance::VibrantDark
            );
            if crate::settings::set_dark(dark) {
                for t in this.terms.values() {
                    t.read(cx).refresh_theme();
                }
                cx.notify();
            }
        }));
        // The window shows at once; the cloud computer's core is reached meanwhile
        // (over SSH from a Mac, a second or more), and sessions appear with it.
        let (core, core_error): (Option<Arc<Core>>, Option<String>) = (None, None);
        let mut this = FennecWindow {
            panes: None,
            activity_send: None,
            activity_input: serde_json::Value::Null,
            activity: serde_json::Value::Null,
            programs_seen: HashMap::new(),
            cloud_listing: serde_json::Value::Null,
            _observe_activation: None,
            terminals_shown: 0,
            terminals_gen: 0,
            cloud_generation: 0,
            cloud_task: None,
            cloud_views: HashMap::new(),
            view_states: HashMap::new(),
            old_views_retired: false,
            cloud_attach_pending: Default::default(),
            cloud_attach_failed: Default::default(),
            cloud_attach_error: HashMap::new(),
            cloud_seen: Vec::new(),
            cloud_reconnects: HashMap::new(),
            cloud_reconnect_at: HashMap::new(),
            cloud_events: None,
            core,
            core_error,
            events: None,
            sessions: Vec::new(),
            projects: Vec::new(),
			board_scope: if connect && !crate::preview::active() { None } else { Some(board::Scope::default()) },
            deleted_projects: Default::default(),
            requests: HashMap::new(),
            request_lists: HashMap::new(),
            load_failed: Default::default(),
            usage: None,
            usage_reading: false,
            usage_reset: Default::default(),
            side_ticking: false,
            route: None,
            terms: HashMap::new(),
            search,
            request_images: Default::default(),
            image_viewer: None,
            preview_metadata: HashMap::new(),
            preview_metadata_loading: HashSet::new(),
            viewer_return: None,
            viewer_refocus: false,
            session_modal: None,
            thread_peek: HashMap::new(),
            peek_reads: Default::default(),
            login_admission: None,
            status_override: HashMap::new(),
            local_state: Default::default(),
            side_tab: Default::default(),
            wakeups_feeds: HashMap::new(),
            wakeups_loading_more: HashSet::new(),
            wakeups_errors: HashMap::new(),
            wakeups_collapsed: HashSet::new(),
            wakeups_toggle_gen: HashMap::new(),
            monitors: HashMap::new(),
            archived_projects_open: false,
            side_hidden: false,
            search_shown: Default::default(),
            search_pick: 0,
            settings_scroll: ScrollHandle::new(),
            overlay_focus: cx.focus_handle(),
            rail_stops: Default::default(),
            summary: Default::default(),
            just_done: None,
            done_generation: 0,
			local_profiles: Default::default(),
			local_profiles_dirty: false,
            restored_project: None,
            projects_cached: false,
		    opening_thread_session: false,
            notice: None,
            rail_hover: Default::default(),
            rail_drag: Default::default(),
            model_order: Default::default(),
            developer: Default::default(),
            fenbase: Default::default(),
            history: Default::default(),
            list_glide: Default::default(),
            list_ghosts: Default::default(),
            list_scroll: ScrollHandle::new(),
            list_resize: Default::default(),
            list_resize_from_auto: false,
            rail_resize: Default::default(),
            focus: cx.focus_handle(),
            pending_focus: None,
            confirmed_session: None,
            prefix: false,
            close_others: None,
            main,
            me: std::env::var("USER").unwrap_or_else(|_| "me".into()),
            context_menu: None,
            leaving: Vec::new(),
            opener_fallback: None,
            new_project: None,
            starting: None,
            rail_agents: None,
            settings: Default::default(),
            archive: None,
            app_preferences,
            creating_local: false,
            has_connected: false,
            local: None,
            shells: HashMap::new(),
            shell_names: HashMap::new(),
            directories: HashMap::new(),
            tab: HashMap::new(),
            layout: tabs::Layout::default(),
            _subs: subs,
            _tasks: Vec::new(),
        };
        if connect && !crate::preview::active() {
            this.apply_desktop_preferences(window, cx);
            this.follow_desktop_preferences(window, cx);
            this.restore_local_state(window, cx);
            this.start_local_state(window, cx);
            this.start_activity(window, cx);
            this.follow_main_heads(window, cx);
            this.follow_wakeups(window, cx);
            this.start_layout(window, cx);
            this.follow_cloud(window, cx);
            this.follow_billing(window, cx);
            this.follow_thread_peek(window, cx);
        }
        if crate::preview::active() {
            this.app_preferences.billing = crate::preview::billing();
            this.preview_profile(window, cx);
            this.app_preferences.dashboard_url = Some("https://dashboard.runta.com".into());
            this.request_images.by_project=crate::preview::request_images();
            this.sessions = sessions::from_terminals(&crate::preview::terminals());
            this.shells = crate::preview::shells();
            this.activity = crate::preview::activity();
            this.remember_programs();
            this.apply_activity();
            this.core_error = Some(String::new());
        } else if connect {
            this._tasks.push(cx.spawn_in(window, async move |this, cx| {
                let connected = cx.background_spawn(async move { Core::connect() }).await;
                let _ = this.update_in(cx, |this, window, cx| match connected {
                    Ok(core) => {
                        this.core = Some(core.clone());
                        if !crate::core_bin::cloud() {
                            this.local = Some(core);
                        }
                        // FEN-106: no terminal opens by itself; the window
                        // shows the project, and terminals open from threads.
                        this.follow_core(window, cx);
                        this.has_connected = true;
                        cx.notify();
                    }
                    Err(e) => {
                        this.core_error = Some(format!("{e:#}"));
                        cx.notify();
                    }
                });
            }));
        }
        #[cfg(feature = "qa")]
        if let Some(path) = crate::shot::path() {
            this._tasks.push(cx.spawn_in(window, async move |this, cx| {
                loop {
                    cx.background_executor()
                        .timer(Duration::from_millis(500))
                        .await;
                    let Some(what) = crate::shot::request(&path) else {
                        continue;
                    };
                    if this
                        .update_in(cx, |this, window, cx| this.show(&what, window, cx))
                        .is_err()
                    {
                        break;
                    }
                    // Data the view loads (a thread, settings) arrives within a few frames.
                    cx.background_executor()
                        .timer(Duration::from_millis(if crate::preview::active() && what.starts_with("click:") { 150 } else { 2500 }))
                        .await;
                    let handle = cx.window_handle();
                    if let Err(e) = crate::shot::save(handle, cx, &path) {
                        tracing::warn!("screenshot failed: {e:#}");
                    }
                }
            }));
        }
        #[cfg(target_os = "macos")]
        this.follow_computer_endpoint(window, cx);
        if connect {
            this.show_cached_board(window, cx);
            this.follow_board(window, cx);
        }
        // What the window command channel asks (commands.rs).
        if let Some(commands) = connect.then(crate::commands::take).flatten() {
            this._tasks.push(cx.spawn_in(window, async move |this, cx| {
                while let Ok(command) = commands.recv().await {
                    if this.update_in(cx, |this, window, cx| this.run_command(command, window, cx)).is_err() {
                        break;
                    }
                }
            }));
        }
        // Toasts the terminal core asks for (a refused file drop).
        this._tasks.push(cx.spawn_in(window, async move |this, cx| {
            while let Ok(crate::mods::Request::OpenOverlay { spec, id: _ }) = requests.recv().await
            {
                let n = &spec["notification"];
                let text = [n["title"].as_str(), n["body"].as_str()]
                    .into_iter()
                    .flatten()
                    .collect::<Vec<_>>()
                    .join(": ");
                if this.update(cx, |this, cx| this.say(text, cx)).is_err() {
                    break;
                }
            }
        }));
        this
    }

    /// Shows what a screenshot request names (shot.rs).
    #[cfg(feature = "qa")]
    fn show(&mut self, what: &str, window: &mut Window, cx: &mut Context<Self>) {
        use crate::project_settings::Tab;
        let mut parts = what.splitn(3, ':');
        match (parts.next(), parts.next(), parts.next()) {
            // FEN-1078: the New project dialog, its name typed in.
            (Some("new-project"), name, _) => {
                self.open_new_project(window, cx);
                if let (Some(name), Some(np)) = (name, self.new_project.as_ref()) {
                    let field = np.name.clone();
                    field.update(cx, |f, cx| f.set_value(name.to_owned(), window, cx));
                }
            }
            (Some("notification-sound"), _, _) if crate::preview::active() => {
                crate::sound::play("notification-acceptance", 1, std::time::Instant::now());
            }
            (Some("measure-interaction"), Some(operation @ ("open" | "switch" | "open_first")), Some(id))
                if crate::shot::background() => {
                let cached = self.main.project.as_deref() == Some(id) && self.main.loaded
                    || self.main.kept.contains_key(id)
                    || self.board_scope.as_ref().is_some_and(|s| main_channel::disk_cache::has_project(&s.0, id));
                if operation == "open_first" && cached {
                    tracing::error!("first-visit benchmark encountered cached channel {id}");
                    return;
                }
                crate::interaction::begin(operation, id, cached);
                self.go(Route::Project(id.into()), window, cx);
                self.show_channel(window, cx);
                cx.notify();
            }
            // FEN-648: cold-cache channel open: evicts the in-memory channel
            // cache so the channel reloads from the board/fixture and lays out
            // from scratch.
            (Some("measure-interaction"), Some("open-cold"), Some(id))
                if crate::shot::background() => {
                self.main.kept.remove(id);
                self.main.polling = None;
                self.main.poll_gen += 1;
                if self.main.project.as_deref() == Some(id) {
                    self.main.project = None;
                    self.main.loaded = false;
                    self.main.channel = board::MainChannel::default();
                }
                crate::interaction::begin("open_cold", id, false);
                self.go(Route::Project(id.into()), window, cx);
                self.show_channel(window, cx);
                cx.notify();
            }
            // FEN-600: a thread's session modal, a side tab (activities,
            // monitors, usage) or a scroll through the shown channel.
            (Some("measure-interaction"), Some("thread"), Some(n)) if crate::shot::background() => {
                if let (Some(project), Ok(n)) = (self.project_id(), n.parse::<u64>()) {
                    crate::interaction::begin_view("thread", &project, &format!("session-overview-reveal-{n}"), false);
                    self.open_thread(project, n, window, cx);
                    cx.notify();
                }
            }
            (Some("measure-interaction"), Some("tab"), Some(which)) if crate::shot::background() => {
                let (operation, marker, tab) = match which {
                    "wakeups" | "ingestions" => ("wakeups", "wakeups-view", SideTab::Wakeups),
                    "monitors" => ("monitors", "monitors-reveal-", SideTab::Monitors),
                    "usage" => ("usages", "usage-reveal", SideTab::Usage),
                    _ => ("wakeups", "wakeups-view", SideTab::Wakeups),
                };
                if let Some(project) = self.project_id() {
                    crate::interaction::begin_view(operation, &project, marker, false);
                    self.side_tab = tab;
                    match tab {
                        SideTab::Wakeups => self.wakeups_tab_opened(cx),
                        SideTab::Monitors => self.monitors_tab_opened(cx),
                        SideTab::Usage => self.usage_tab_opened(cx),
                    }
                    cx.notify();
                }
            }
            (Some("measure-interaction"), Some("settings"), _) if crate::shot::background() => {
                let project = self.project_id().unwrap_or_default();
                crate::interaction::begin_view("settings", &project, "app-settings-ready", true);
                self.open_app_settings(window, cx);
                cx.notify();
            }
            (Some("measure-interaction"), Some("form-submit"), Some(n)) if crate::shot::background() => {
                if let Ok(msg_id) = n.parse::<u64>() {
                    self.bench_submit_form(msg_id, window, cx);
                }
            }
            (Some("measure-interaction"), Some("scroll"), Some(frames)) if crate::shot::background() => {
                if let Some(project) = self.main.project.clone() {
                    crate::interaction::begin_scroll(&project, 120.0, frames.parse().unwrap_or(120));
                    cx.notify();
                }
            }
            (Some("measure-interaction"), Some("send"), Some(text))
                if crate::shot::background() => {
                if let Some(project) = self.main.project.clone() {
                    self.main.input.update(cx, |input, cx| input.set_value(text, window, cx));
                    crate::interaction::begin("send", &project, self.main.loaded);
                    self.send_main(window, cx);
                }
            }
            // FEN-677: key presses (and releases) through the window's own
            // dispatch, as from the keyboard: `keys:tab tab enter`.
            (Some("keys"), Some(keys), _) if crate::preview::active() || crate::shot::background() => {
                let keys: Vec<Keystroke> = keys.split(' ').filter_map(|k| Keystroke::parse(k).ok()).collect();
                window.defer(cx, move |window, cx| {
                    for keystroke in keys {
                        // Down (a letter types into the focused field), then up.
                        window.dispatch_keystroke(keystroke.clone(), cx);
                        window.dispatch_event(PlatformInput::KeyUp(KeyUpEvent { keystroke }), cx);
                    }
                });
            }
            (Some("app-settings"), _, _) => self.open_app_settings(window, cx),
            (Some("file-preview"), Some(reference), _) if crate::preview::active() => {
                if let Some((session, reference)) = reference.split_once('/') {
                    self.open_cached_preview(session.to_owned(), reference.to_owned(), window, cx);
                }
            }
            (Some("project"), Some(id), _) => self.go(Route::Project(id.into()), window, cx),
            (Some(mode @ ("measure-list" | "measure-list-cold")), Some(id), _) => {
                if let Err(error) = crate::shot::measure_list(id) {
                    tracing::warn!("list measurement: {error}");
                } else {
                    if mode == "measure-list-cold" {
                        self.request_lists.remove(id);
                        self.requests.remove(id);
                    }
                    self.side_tab = SideTab::Wakeups;
                    let same_project = self.route.as_ref() == Some(&Route::Project(id.into()));
                    self.go(Route::Project(id.into()), window, cx);
                    if same_project { self.wakeups_tab_opened(cx); }
                }
            }
            // FEN-294: a project's channel (FEN-298: the project page with no
            // thread open). `main` alone is the home project's.
            (Some("main"), id, _) => {
                if let Some(route) = id.map(|id| Route::Project(id.into())).or_else(|| self.home_route()) {
                    self.go(route, window, cx);
                }
                self.show_channel(window, cx);
            }
            // FEN-384: the channel waiting for its first read, or that read
            // coming in. Preview only.
            (Some("main-wait"), Some(which), _) if crate::preview::active() => self.preview_wait(which, cx),
            // FEN-296: the right column's width, to check the title bar's tabs
            // follow it. Preview only; nothing is saved.
            (Some("column-width"), Some(w), _) if crate::preview::active() => {
                if let Ok(w) = w.parse() {
                    self.app_preferences.value.list_width = w;
                }
            }
            // FEN-304: the sidebar at a width (0 is the default). Preview
            // only; nothing is saved.
            (Some("rail-width"), Some(w), _) if crate::preview::active() => {
                if let Ok(w) = w.parse() {
                    self.app_preferences.value.rail_width = w;
                }
            }
            // FEN-404: the channel scrolled `px` up from the bottom, so a shot
            // shows the scroll-to-bottom button. Preview only.
            (Some("scroll-up"), Some(up), _) if crate::preview::active() || crate::shot::background() => {
                if let Ok(up) = up.parse::<f32>() {
                    let max = self.main.scroll.max_offset().y;
                    self.main.scroll.set_offset(point(px(0.0), (-max + px(up)).min(px(0.0))));
                    cx.notify();
                }
            }
            // FEN-452: `secs` of trackpad-like scrolling over the channel, to
            // measure scroll frames with the bench on (`main_channel::sweep`).
            // Preview only.
            (Some("scroll-sweep"), Some(secs), _) if crate::preview::active() => {
                if let Ok(secs) = secs.parse::<f32>() {
                    self._tasks.push(main_channel::sweep::run(self.main.scroll.clone(), secs, window, cx));
                }
            }
            // FEN-693: `secs` of a busy board's updates to the shown channel
            // and its Sessions list (`main_channel::churn`). Preview only.
            (Some("churn"), Some(secs), _) if crate::preview::active() => {
                if let Ok(secs) = secs.parse::<f32>() {
                    self._tasks.push(main_channel::churn::run(secs, window, cx));
                }
            }
            // FEN-428: the channel's draft set to `text` (`\n` starts a new
            // line; empty clears it), to shoot the composer growing and
            // shrinking. Preview only.
            (Some("compose"), text, _) if crate::preview::active() => {
                let text = text.unwrap_or("").replace("\\n", "\n");
                self.main.input.update(cx, |s, cx| s.set_value(text, window, cx));
            }
            (Some("input-benchmark"), _, _) if crate::preview::active()
                && std::env::var("FENNEC_DESKTOP_INPUT_BENCH").as_deref() == Ok("1") => {
                self.main.input.update(cx, |input, cx| input.set_value("i", window, cx));
                cx.activate(true);
                window.activate_window();
                self.main.input.read(cx).focus_handle(cx).focus(window, cx);
                cx.notify();
            }
            // FEN-428: the composer's last height ease held at `t` (0..1) of
            // its way, `off` lets go. Preview only.
            (Some("grow-at"), Some(at), _) if crate::preview::active() => {
                main_channel::grow::PIN.with(|p| p.set(at.parse::<f32>().ok()));
                cx.notify();
            }
            // FEN-316: the pointer at (x, y) points, as a real mouse move, so a
            // shot shows hover states. Preview only.
            (Some("file-drag"), Some(xy), _) if crate::preview::active() => {
                use gpui::InputEvent as _;
                if let Some((x, y)) = xy.split_once(',').and_then(|(x, y)| Some((x.parse::<f32>().ok()?, y.parse::<f32>().ok()?))) {
                    self._tasks.push(cx.spawn_in(window, async move |_, cx| {
                        let _ = cx.update(|window, cx| {
                            window.dispatch_event(
                                gpui::FileDropEvent::Entered {
                                    position: point(px(x), px(y)),
                                    paths: ExternalPaths([std::path::PathBuf::from("photo.heic")].into_iter().collect()),
                                }.to_platform_input(), cx,
                            );
                            window.refresh();
                        });
                    }));
                }
            }
            (Some("hover"), Some(xy), _) if crate::preview::active() || crate::shot::background() => {
                if let Some((x, y)) = xy.split_once(',').and_then(|(x, y)| Some((x.parse::<f32>().ok()?, y.parse::<f32>().ok()?))) {
                    self._tasks.push(cx.spawn_in(window, async move |_, cx| {
                        let _ = cx.update(|window, cx| {
                            window.dispatch_event(
                                PlatformInput::MouseMove(MouseMoveEvent {
                                    position: point(px(x), px(y)),
                                    pressed_button: None,
                                    modifiers: Modifiers::default(),
                                }),
                                cx,
                            );
                            window.refresh();
                        });
                    }));
                }
            }
            // FEN-402: the left button held down at (x, y) and not let go, so a
            // shot shows press states (nothing is clicked). Preview only.
            (Some(kind @ ("press" | "click")), Some(xy), _) if crate::preview::active() || crate::shot::background() => {
                if let Some((x, y)) = xy.split_once(',').and_then(|(x, y)| Some((x.parse::<f32>().ok()?, y.parse::<f32>().ok()?))) {
                    let release = kind == "click";
                    self._tasks.push(cx.spawn_in(window, async move |_, cx| {
                        let _ = cx.update(|window, cx| {
                            let position = point(px(x), px(y));
                            window.dispatch_event(
                                PlatformInput::MouseMove(MouseMoveEvent { position, pressed_button: None, modifiers: Modifiers::default() }),
                                cx,
                            );
                            window.dispatch_event(
                                PlatformInput::MouseDown(MouseDownEvent {
                                    button: MouseButton::Left,
                                    position,
                                    modifiers: Modifiers::default(),
                                    click_count: 1,
                                    first_mouse: false,
                                }),
                                cx,
                            );
                            if release {
                                window.dispatch_event(
                                    PlatformInput::MouseUp(MouseUpEvent {
                                        button: MouseButton::Left,
                                        position,
                                        modifiers: Modifiers::default(),
                                        click_count: 1,
                                    }),
                                    cx,
                                );
                            }
                            window.refresh();
                        });
                    }));
                }
            }
            // FEN-698 (#2433): expand a daily-summary reopen list for preview shots.
            (Some("reopen-expand"), Some(id), _) if crate::preview::active() => {
                if let (Some(project), Ok(msg_id)) = (self.project_id(), id.parse::<u64>()) {
                    self.main.reopen_expanded.insert((project, msg_id));
                    cx.notify();
                }
            }
            // FEN-296: a tab of the column beside the channel.
            (Some("side-tab"), Some(which), _) => {
                self.side_tab = match which {
                    "wakeups" | "ingestions" | "builtins" | "archived" => SideTab::Wakeups,
                    "monitors" => SideTab::Monitors,
                    "usage" => SideTab::Usage,
                    _ => SideTab::Wakeups,
                };
                match self.side_tab {
                    SideTab::Wakeups => self.wakeups_tab_opened(cx),
                    SideTab::Monitors => self.monitors_tab_opened(cx),
                    SideTab::Usage => self.usage_tab_opened(cx),
                }
            }
            (Some("side-scroll"), Some(offset), _) if crate::preview::active() || crate::shot::background() => {
                if let Ok(offset) = offset.parse::<f32>() {
                    self.list_scroll.set_offset(point(px(0.0), px(-offset)));
                    cx.notify();
                }
            }
            // FEN-418 (preview only): the segment's pill held at a position
            // between the tabs (0 Activities, 1 Monitors, 2 Usages); `side-slide:off` lets go.
            (Some("side-slide"), Some(pos), _) if crate::preview::active() => {
                segment_slide::SIDE_PIN.with(|p| p.set(pos.parse().ok()));
            }
            // FEN-430 (preview only): a Sessions card's status changed, as the
            // board would (`request-status:<n>:<status>`, kept across polls), and
            // the list's clock held for frames of its motion
            // (`list-clock:freeze`, then `list-clock:<seconds>`, `off`).
            (Some("request-status"), Some(n), Some(status)) if crate::preview::active() => {
                if let (Some(project), Ok(n)) = (self.project_id(), n.parse::<u64>()) {
                    crate::preview::set_status(n, status);
                    if let Some(r) = self.requests.get_mut(&project).and_then(|all| all.iter_mut().find(|r| r.number == n)) {
                        r.status = status.to_owned();
                    }
                    cx.notify();
                }
            }
            (Some("list-clock"), Some(arg), _) if crate::preview::active() => {
                glide::hold_clock(arg);
                cx.notify();
            }
            // FEN-318: the project details panel open or closed.
            (Some("side-panel"), Some(which), _) => {
                let hidden = which == "closed";
                if hidden != self.side_hidden {
                    screen_motion::side_toggled(!hidden);
                }
                self.side_hidden = hidden;
            }
            // FEN-436 (preview only): transitions started from now on hold at
            // progress <t> (0..=1); `motion-pin:off` lets them go.
            (Some("computer-shot"), Some(id), _) if crate::preview::active() || crate::shot::background() => {
                computer::snapshot(id);
            }
            (Some("computer-probe"), Some(id), _) if crate::shot::background() => {
                computer::probe(id);
                cx.notify();
            }
            (Some("computer-input"), action, _) if crate::shot::background()
                && self.project_id().is_some_and(|id| id.starts_with("browser-acceptance-")) => {
                if action == Some("focus") {
                    self.main.input.read(cx).focus_handle(cx).focus(window, cx);
                }
                if let Some(path) = crate::shot::path() {
                    let value = serde_json::json!({"text": self.main.input.read(cx).value().to_string(), "focused": self.main.input.read(cx).focus_handle(cx).is_focused(window)});
                    let _ = std::fs::write(format!("{}.channel-input.json", path.display()), value.to_string());
                }
            }
            (Some("motion-pin"), Some(t), _) if crate::preview::active() => {
                screen_motion::pin(t.parse().ok());
            }
            // FEN-436 (preview only): the dark/light switch, as Settings makes it.
            (Some("archived-projects"), Some(which), _) if crate::preview::active() || crate::shot::background() => {
                self.archived_projects_open = which == "open";
            }
            (Some("archive-project"), Some(id), _) if crate::preview::active() => {
                self.set_project_archived(id.to_owned(), true, window, cx);
            }
            (Some("project-menu"), Some(id), _) if crate::preview::active() || crate::shot::background() => {
                self.open_context_menu(
                    context_menu::Target::Project(id.to_owned()),
                    point(px(140.0), px(120.0)),
                    window,
                    cx,
                );
            }
            (Some("theme"), Some(which), _) if crate::preview::active() || crate::shot::background() => {
                crate::settings::set_dark(which == "dark");
            }
            (Some("language"), Some(which @ ("en-US" | "zh-CN")), _) if crate::preview::active() || crate::shot::background() => {
                self.app_preferences.value.language = which.into();
                self.apply_desktop_preferences(window, cx);
            }
            // FEN-33: the Settings theme buttons, for live shots of a theme
            // switch (the same change as clicking System / Light / Dark).
            (Some("theme"), Some(which @ ("system" | "light" | "dark")), _) => {
                self.change_desktop_preferences(serde_json::json!({"theme": which}), window, cx);
            }
            // FEN-302: Mark done on a card of the shown project (the Undo toast).
            (Some("mark-done"), Some(n), _) => {
                if let (Some(project), Ok(n)) = (self.project_id(), n.parse()) {
                    self.mark_done(project, n, window, cx);
                }
            }
            // FEN-296: a click on a Sessions card beside the channel.
            (Some("main-session"), Some(n), _) => {
                if let Some(route) = self.home_route() {
                    self.go(route, window, cx);
                }
                if let (Some(project), Ok(n)) = (self.project_id(), n.parse()) {
                    self.open_thread(project, n, window, cx);
                }
            }
            // FEN-366: Reply on a channel message (its quote above the box),
            // and its menu at (x, y): main-menu:<id>:<x>,<y>.
            (Some("main-reply"), Some(id), _) => {
                if let Ok(id) = id.parse() {
                    self.start_reply(id, window, cx);
                }
            }
            // FEN-432: a jump to channel message <id>, as a click on its quote.
            (Some("main-jump"), Some(id), _) => {
                if let Ok(id) = id.parse() {
                    self.jump_to_quote(id, window, cx);
                }
            }
            // FEN-432: the jump drawn <ms> after it was asked for (`off`:
            // real time again), for shots of the glide and the fade.
            (Some("seek-clock"), Some(ms), _) if crate::preview::active() => {
                main_channel::set_seek_clock(ms.parse().ok().map(Duration::from_millis));
                cx.notify();
            }
            (Some("main-menu"), Some(id), xy) => {
                let at = xy
                    .and_then(|xy| xy.split_once(','))
                    .and_then(|(x, y)| Some(point(px(x.parse::<f32>().ok()?), px(y.parse::<f32>().ok()?))))
                    .unwrap_or(point(px(400.0), px(300.0)));
                if let Some(m) = id.parse().ok().and_then(|id: u64| self.main.channel.messages.iter().find(|m| m.id == id)) {
                    let (id, text) = (m.id, m.body.clone());
                    self.open_message_menu(id, text, at, window, cx);
                }
            }
            // FEN-749: the sidebar Sessions +'s menu, under the button.
            (Some("new-session-menu"), xy, _) => {
                let at = xy
                    .and_then(|xy| xy.split_once(','))
                    .and_then(|(x, y)| Some(point(px(x.parse::<f32>().ok()?), px(y.parse::<f32>().ok()?))))
                    .unwrap_or(point(px(290.0), px(440.0)));
                self.open_new_session_menu(at, window, cx);
            }
            // FEN-749: an Other Sessions row's menu (by session name), at the point.
            (Some("other-menu"), Some(name), xy) => {
                let at = xy
                    .and_then(|xy| xy.split_once(','))
                    .and_then(|(x, y)| Some(point(px(x.parse::<f32>().ok()?), px(y.parse::<f32>().ok()?))))
                    .unwrap_or(point(px(160.0), px(480.0)));
                if let Some(s) = sessions::other_sessions(&self.sessions).into_iter().find(|s| s.name == name) {
                    let target = context_menu::Target::OtherSession(s.address.clone());
                    self.open_context_menu(target, at, window, cx);
                }
            }
            // FEN-316: a thread opens in the session modal.
            (Some("request"), Some(n), _) => {
                if let (Some(project), Ok(n)) = (self.project_id(), n.parse()) {
                    self.open_thread(project, n, window, cx);
                }
            }
            // A cloud session's address has a colon too: session:cloud:t7.
            (Some("session"), Some(a), rest) => {
                let address = rest.map_or_else(|| a.to_owned(), |rest| format!("{a}:{rest}"));
                self.go(Route::Session(address), window, cx)
            }
            (Some("settings"), Some(id), _) => {
                self.go(Route::Settings(id.into(), Tab::General), window, cx);
            }
            _ => {}
        }
        cx.notify();
    }

    pub(crate) fn say(&mut self, text: String, cx: &mut Context<Self>) {
        tracing::warn!("desktop action: {text}");
        self.inform(t("action_failed"), cx);
    }

    /// Shows `text` in the notice for 5 s (FEN-316: also for what isn't a
    /// failure, such as a thread with no session to open yet).
    pub(crate) fn inform(&mut self, text: String, cx: &mut Context<Self>) {
        self.notice = Some(text.clone());
        cx.notify();
        self._tasks.push(cx.spawn(async move |this, cx| {
            cx.background_executor().timer(Duration::from_secs(5)).await;
            let _ = this.update(cx, |this, cx| {
                if this.notice.as_ref() == Some(&text) {
                    this.notice = None;
                    cx.notify();
                }
            });
        }));
    }

    /// The cloud computer's terminals, live: which ones are Fennec sessions.
    fn follow_core(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let Some(core) = self.core.clone() else {
            return;
        };
        let (channel, stream, snapshot) = match core.subscribe() {
            Ok(s) => s,
            Err(e) => {
                self.core_error = Some(format!("{e:#}"));
                return;
            }
        };
        self.events = Some(EventLines::new(&snapshot));
        self.terminals_changed(window, cx);
        let core = core.clone();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            while let Ok(item) = stream.recv().await {
                let gone = matches!(item, Stream::Closed(_) | Stream::Lost);
                let ok = this.update_in(cx, |this, window, cx| {
                    if let Stream::Data(bytes) = &item {
                        core.credit(channel, bytes.len());
                        // Preserve intermediate status transitions even within one transport frame.
                        for line in bytes.split_inclusive(|b| *b == b'\n') {
                            let pushed = this.events.as_mut().map(|events| events.push(line)).unwrap_or_default();
                            if pushed.shown {
                                crate::bench::cause("terminal_event");
                                this.terminals_event(window, cx);
                            } else if pushed.terminals {
                                // FEN-392: a turn or a size: nothing shown
                                // changed, only what attention reads.
                                this.queue_activity(window);
                            }
                        }
                    }
                    if gone {
                        this.core_error = Some(t("terminal_closed"));
                        this.heal_core(core.clone(), window, cx);
                        cx.notify();
                    }
                });
                if ok.is_err() || gone {
                    break;
                }
            }
        }));
    }

    fn terminals_changed(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        self.update_terminals(true, window, cx);
    }

    /// FEN-392: `terminals_changed` for what arrives on its own (core
    /// events, the cloud listing every 2 s): the window is notified only
    /// when what it shows of the terminals changed. An agent at work sends
    /// several of these a second, and each used to redraw the whole window.
    pub(super) fn terminals_event(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        self.update_terminals(false, window, cx);
    }

    /// What the window shows of the terminals, as a hash: their records
    /// without the turn count and the size.
    fn terminals_shown(records: &[serde_json::Value]) -> u64 {
        use std::hash::{Hash, Hasher};
        let mut h = std::collections::hash_map::DefaultHasher::new();
        for t in records {
            let mut t = t.clone();
            if let Some(o) = t.as_object_mut() {
                for key in ["turn", "cols", "rows"] {
                    o.remove(key);
                }
            }
            t.to_string().hash(&mut h);
        }
        h.finish()
    }

    fn update_terminals(&mut self, always: bool, window: &mut Window, cx: &mut Context<Self>) {
        let records = self.terminal_records();
        let shown = Self::terminals_shown(&records);
        // FEN-392: nothing shown changed (a 2 s cloud listing with only
        // turn counts moved): what follows would rebuild the same sessions.
        if !always && shown == self.terminals_shown {
            self.queue_activity(window);
            return;
        }
        self.terminals_gen += 1;
        let route_before = self.route.clone();
        let previously_shown = match &self.route {Some(Route::Session(root))=>Some(self.shown_tab(root)),_=>None};
        let live = serde_json::json!({"terminals": records});
        if !crate::core_bin::cloud() {
            self.shells.clear();
        }
        for terminal in live["terminals"].as_array().into_iter().flatten() {
            if let Some(address) = terminal["address"].as_str() {
                self.shell_names
                    .insert(address.to_owned(), sessions::shell_name(terminal));
                self.directories
                    .insert(address.to_owned(), sessions::terminal_directory(terminal));
                if !address.starts_with("cloud:")
                    && let Some(parent) = terminal["labels"]["fennec.shell-of"].as_str()
                {
                    let list = self.shells.entry(parent.to_owned()).or_default();
                    if !list.iter().any(|a| a == address) {
                        list.push(address.to_owned());
                    }
                }
            }
        }

        self.queue_activity(window);
        crate::mods::publish_terminals(live["terminals"].clone());
        self.sessions = sessions::from_terminals(
            live["terminals"]
                .as_array()
                .map(Vec::as_slice)
                .unwrap_or_default(),
        );
        self.layout_snapshot();
        self.apply_layout();
        // `apply_layout` rebuilds sessions from raw terminal labels; overlay the
        // attention state afterwards, or every core event drops rows into their
        // raw group until the next activity result moves them back (flicker).
        self.apply_activity();
        if previously_shown.as_ref().is_some_and(|key| !self.layout.members.contains_key(key)) {
            self.focus.focus(window, cx);
        }
        if let Some(Route::Session(a)) = &self.route
            && self.confirmed_session.as_ref() != Some(a)
            && !a.starts_with("local:")
            && !self.sessions.iter().any(|s| &s.address == a)
        {
            self.route = self.home_route();
        }
        if self
            .confirmed_session
            .as_ref()
            .is_some_and(|id| self.sessions.iter().any(|s| &s.address == id))
        {
            self.confirmed_session = None;
        }
        // A session opens only when it is picked: attaching resizes its terminal.
        if let Some(name) = self.starting.clone()
            && let Some(s) = self.sessions.iter().find(|s| s.name == name)
        {
            self.starting = None;
            startup_cache::session_listed(&name);
            self.pending_focus = Some(s.address.clone());
            self.route = Some(Route::Session(s.address.clone()));
        }
        if always || shown != self.terminals_shown || self.route != route_before {
            self.terminals_shown = shown;
            cx.notify();
        }
    }

    /// Projects and the open project's requests, fetched again the moment the
    /// board on this Mac changes (`board::wait_change`). Agents answer on the
    /// cloud computer; the daemon's sync brings their writes here as they
    /// happen (FEN-193). FEN-468: the wait's stamp covers the projects' sync
    /// status too (it can turn offline with nothing written), so the loop
    /// waits up to `BOARD_WAIT` instead of re-reading every 2 s.
    ///
    /// FEN-464: the requests are read only when the board's stamp moved
    /// since they were last read: the list is made of nothing but board
    /// files, and reading and decoding it (~0.5 MB for 460 requests) every
    /// 2 s was most of the idle window's background CPU.
    fn follow_board(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        /// How long one `board.wait` may hold. An older daemon caps it at 5 s
        /// and doesn't cover the sync status in its stamp; the window then
        /// sees an offline badge up to 5 s late.
        const BOARD_WAIT: Duration = Duration::from_secs(25);
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let mut quick_refetches = 2;
            // 100 ms looks while the board has no projects yet, for 5 s at most
            // (signed out, the board stays empty).
            let mut empty_looks = 50;
            // FEN-464: the board, project and stamp the requests were last read at.
            let mut requests_read: Option<(board::Scope, String, String)> = None;
            loop {
                let Ok((project, selected_scope, have)) = this.update(cx, |this, _| {
                    let project = this.project_id();
                    let have = project.as_ref().is_some_and(|p| this.requests.contains_key(p));
                    (project, this.board_scope.clone(), have)
                }) else {
                    break;
                };
                let read_at = requests_read.clone().filter(|_| have);
                let fetched = cx
                    .background_spawn(async move {
						let scope = board::Scope::current()?;
						let project = project.filter(|_| selected_scope.as_ref() == Some(&scope));
						let fetched = scope.run(|| {
                        // Taken before the reads: a change landing during them
                        // makes the wait below return at once.
                        let stamp = board::wait_change("", Duration::ZERO);
                        let projects = board::projects();
                        let unchanged = |p: &String| {
                            matches!((&read_at, &stamp), (Some((s, at_p, at)), Some(now)) if *s == scope && at_p == p && at == now)
                        };
                        let requests = project.as_ref().filter(|p| !unchanged(p)).map(|p| (p.clone(), board::requests(p)));
                        (stamp, (projects, requests))
						});
						Ok::<_,anyhow::Error>((scope, fetched))
                    })
                    .await;
                let mut wait_from = None;
                if let Ok((scope, (stamp, (_, requests)))) = &fetched {
                    match (stamp, requests) {
                        (Some(stamp), Some((p, Ok(_)))) => requests_read = Some((scope.clone(), p.clone(), stamp.clone())),
                        (_, Some(_)) | (None, _) => requests_read = None,
                        _ => {}
                    }
                }
                let Ok((ready, scope_changed)) = this.update_in(cx, |this, window, cx| {
                    let mut scope_changed = false;
                    // FEN-1084: while the list cached at launch shows, a
                    // daemon still starting (no answer, or its unverified
                    // board with no projects) leaves it alone; a board with
                    // projects (this account's, or another's) replaces it.
                    let fetched = fetched.ok().filter(|(_, (_, (projects, _)))| {
                        !this.projects_cached || projects.as_ref().is_ok_and(|p| !p.is_empty())
                    });
                    if let Some((scope, (stamp, fetched))) = fetched {
                        wait_from = stamp.map(|stamp| (scope.clone(), stamp));
                        scope_changed = this.board_scope.as_ref() != Some(&scope);
                        this.switch_board_scope(scope, window, cx);
                        this.board_loaded(fetched, cx);
                    }
                    (this.board_ready(), scope_changed)
                }) else {
                    break;
                };
                if scope_changed {
                    quick_refetches = 2;
                }
                // The first fetches can miss the shown project's requests (made
                // before the computer was known, or before a project was chosen);
                // fetch again now rather than in 2 s, so the window opens with
                // them (`board_ready`). Twice at most, so failures do not spin.
                if !ready && quick_refetches > 0 {
                    quick_refetches -= 1;
                    continue;
                }
                // FEN-231: no projects yet means the daemon is still starting
                // (the board always has one). Its board changes scope without
                // a change stamp, so `wait_change` would sit out its 2 s while
                // the window shows "Loading…"; look again shortly instead.
                if empty_looks > 0 && this.update(cx, |this, _| this.projects.is_empty() || this.projects_cached).unwrap_or(false) {
                    empty_looks -= 1;
                    cx.background_executor().timer(Duration::from_millis(100)).await;
                    continue;
                }
                let waited = match wait_from {
                    Some((scope, stamp)) => cx
                        .background_spawn(async move {
                            scope.run(|| board::wait_change(&stamp, BOARD_WAIT))
                        })
                        .await
                        .is_some(),
                    None => false,
                };
                if !waited {
                    cx.background_executor().timer(Duration::from_secs(2)).await;
                }
            }
        }));
    }

    #[allow(clippy::type_complexity)]
    fn board_loaded(
        &mut self,
        (projects, requests): (
            anyhow::Result<Vec<Project>>,
            Option<(String, anyhow::Result<Vec<Request>>)>,
        ),
        cx: &mut Context<Self>,
    ) {
        // FEN-392: fetched every 2 s and on each board change; the window is
        // notified only when what it shows changed.
        let route = self.route.clone();
        let mut changed = false;
        let refresh_requests = requests.as_ref().map(|(id, _)| id.clone());
        match projects {
            Ok(p) => {
                let p: Vec<Project> = p
                    .into_iter()
                    .filter(|p| !self.deleted_projects.contains(&p.id))
                    .collect();
                if !p.is_empty() {
                    startup_cache::profile_once("desktop.projects_read");
                }
                let confirmed = std::mem::take(&mut self.projects_cached);
                if p != self.projects || confirmed {
                    // FEN-1084: kept on disk for the next launch.
                    if let Some(scope) = self.board_scope.clone() {
                        let keep = p.clone();
                        cx.background_spawn(async move { startup_cache::save(&scope.0, &keep) }).detach();
                    }
                }
                if p != self.projects {
                    // FEN-464: kept, but drawn again only when it shows.
                    changed |= !same_shown(&p, &self.projects);
                    self.projects = p;
                }
                self.check_restored_project();
                self.warm_uncached_main_channels(cx);
            }
            Err(e) if self.projects.is_empty() => tracing::debug!("board unavailable: {e:#}"),
            Err(_) => {}
        }
        match requests {
            Some((id, Ok(mut list))) => {
                if !crate::preview::active() {
                    let state = self.request_lists.entry(id.clone()).or_default();
                    state.fallback = list.clone();
                    if !state.legacy {
                        if let Some(project) = refresh_requests { self.refresh_request_list(project, cx); }
                        if changed { cx.notify(); }
                        return;
                    }
                }
                for r in &mut list {
                    self.apply_status_override(&id, r);
                }
                // FEN-693: the same order as the index's reads, so Running
                // doesn't follow each thread's latest output here either.
                request_list::sort(&mut list);
                if self.load_failed.remove(&format!("requests:{id}")) {
                    changed = true;
                }
                if self.requests.get(&id) != Some(&list) {
                    self.requests.insert(id, list);
                    changed = true;
                }
            }
            // FEN-398: a first read that failed stops the skeleton.
            Some((id, Err(e))) if !self.requests.contains_key(&id) => {
                tracing::debug!("requests of {id}: {e:#}");
                if self.read_failed(format!("requests:{id}"), cx) {
                    changed = true;
                }
            }
            _ => {}
        }
        if self.route.is_none() {
            self.route = self
                .visible_projects()
                .first()
                .map(|p| Route::Project(p.id.clone()));
        }
        if changed || self.route != route {
            crate::bench::cause("board");
            cx.notify();
        }
        if let Some(project) = refresh_requests { self.refresh_request_list(project, cx); }
    }

    pub(crate) fn visible_projects(&self) -> Vec<&Project> {
        let mut list: Vec<&Project> = self.projects.iter().filter(|p| !p.archived).collect();
        // FEN-281: an order just dragged in the rail shows until the board
        // has it, so a refresh already on its way can't undo the drop.
        if let Some(order) = &self.rail_drag.pending {
            list.sort_by_key(|p| order.iter().position(|id| id == &p.id).unwrap_or(usize::MAX));
        }
        list
    }

    pub(crate) fn archived_projects(&self) -> Vec<&Project> {
        self.projects.iter().filter(|p| p.archived).collect()
    }

    pub(crate) fn is_project_archived(&self, id: &str) -> bool {
        self.projects.iter().any(|p| p.id == id && p.archived)
    }

    /// Whether the board has loaded far enough to draw the window as it will
    /// look: the projects, and the shown project's requests. main.rs keeps the window
    /// hidden until then (briefly), so it does not open empty and fill in.
    pub(crate) fn board_ready(&self) -> bool {
        // FEN-1084: the list cached at launch is drawn as it will look.
        self.projects_cached
            || (self.board_scope.is_some()
                && !self.projects.is_empty()
                && self.project_id().is_none_or(|p| self.requests.contains_key(&p)))
    }

    pub(crate) fn project_id(&self) -> Option<String> {
        match &self.route {
            Some(Route::Project(id) | Route::Settings(id, _)) => Some(id.clone()),
            _ => None,
        }
    }

    pub(crate) fn refresh_now(&mut self, window: &mut Window, cx: &mut Context<Self>) {
		let Some(scope) = self.board_scope.clone() else { return; };
		let worker_scope = scope.clone();
        let project = self.project_id();
        if let Some(project) = &project { self.refresh_request_list_now(project.clone(), cx); }
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let fetched = cx
                .background_spawn(async move { worker_scope.run(|| {
                    let projects = board::projects();
                    let requests = project.as_ref().map(|p| (p.clone(), board::requests(p)));
                    (projects, requests)
                }) })
                .await;
            let _ = this.update(cx, |this, cx| {
				if this.board_scope.as_ref() != Some(&scope) { return; }
                this.board_loaded(fetched, cx)
            });
        }));
    }

    pub(crate) fn go(&mut self, mut route: Route, window: &mut Window, cx: &mut Context<Self>) {
        if let Route::Project(project) = &route {
            let operation = if matches!(&self.route, Some(Route::Project(previous)) if previous != project) { "switch" } else { "open" };
            let cached = self.main.project.as_deref() == Some(project.as_str()) && self.main.loaded
                || self.main.kept.contains_key(project)
                || self.board_scope.as_ref().is_some_and(|s| main_channel::disk_cache::has_project(&s.0, project));
            crate::interaction::action(operation, project, cached);
        }
        self.close_session_modal(window, cx);
        self.close_others = None;
        self.prefix = false;
        self.layout.intent += 1;
        self.context_menu = None;
        if let Route::Session(address) = &route {
            if !address.starts_with("local:")
                && !self.sessions.iter().any(|s| &s.address == address)
            {
                if let Some(first) = self.sessions.first() {
                    route = Route::Session(first.address.clone());
                }
            }
        }
        if let Route::Session(address) = &route {
            self.cloud_attach_failed.remove(address);
            self.pending_focus = Some(self.shown_tab(address));
        }
        if self.route.as_ref() != Some(&route) {
            if matches!(&self.route, Some(Route::Project(_))) && !matches!(&route, Route::Project(_)) {
                // FEN-676: capture measured message heights before unmounting
                // the channel (e.g. opening Settings), so returning can cull
                // off-screen messages on the first frame.
                self.main.capture_cull();
            }
            // Only the session on screen streams: every attached terminal shares one
            // paced connection to the cloud computer, so a busy hidden agent would
            // delay the echo of what is typed here. Coming back attaches again
            // (the core repaints the screen and its history). FEN-1122: a cloud
            // session's view stays attached (`kept_views`): its `fen attach`
            // tells the cloud it is hidden, so it costs next to nothing, and
            // coming back shows it as it was, without a second attach.
            if let Some(Route::Session(old)) = &self.route {
                let shown = self.shown_tab(old);
                if !shown.starts_with("cloud:") {
                    if let Some(view) = self.terms.remove(&shown) {
                        view.read(cx).detach();
                    }
                }
            }
            if let Route::Settings(id, _) = &route {
                self.open_settings(id.clone(), window, cx);
            }
            if let Route::Session(address) = &route {
                self.pending_focus = Some(self.shown_tab(address));
            }
            // FEN-298: a project opens on its owner agent's channel.
            let channel = match &route {
                Route::Project(id) => Some(id.clone()),
                _ => None,
            };
            self.route = Some(route);
            if let Some(project) = channel {
                self.open_main(project, window, cx);
            }
            self.refresh_now(window, cx);
        }
        cx.notify();
    }

    /// The board's loaded request a session was launched for, with its project.
    fn loaded_session_request(&self, s: &Session) -> Option<(&str, &Request)> {
        self.requests.iter().find_map(|(pid, list)| {
            list.iter()
                .find(|r| r.session == s.name || r.runs.iter().any(|run| run.session == s.name))
                .map(|r| (pid.as_str(), r))
        })
    }

    /// The request a session was launched for, as (project, number, title):
    /// from the board's loaded requests, or else the session's own
    /// `fennec.project`/`fennec.request` labels.
    pub(super) fn session_request(&self, s: &Session) -> Option<(String, u64, String)> {
		if !s.address.starts_with("cloud:") && self.board_scope.as_ref().is_none_or(|scope| scope.0 != s.board_scope) { return None; }
        self.loaded_session_request(s)
            .map(|(pid, r)| (pid.to_owned(), r.number, r.title.clone()))
            .or_else(|| {
                s.request
                    .filter(|_| !s.project.is_empty())
                    .map(|n| (s.project.clone(), n, t("view_thread")))
            })
    }

    /// Ask the board for a request's session (resuming it when it ended) and
    /// show it in the modal, if its thread (or the Main page) is still shown.
    /// Resumes (or finds) thread `number`'s session for the modal's Session
    /// tab (FEN-330). False when nothing was started.
    pub(super) fn open_request_session(
        &mut self,
        project: String,
        number: u64,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> bool {
        if self.opening_thread_session {
            return false;
        }
        let Some(scope) = self.board_scope.clone() else { return false; };
        self.opening_thread_session = true;
        let origin = project.clone();
        let worker_scope = scope.clone();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let result = cx
                .background_spawn(async move { worker_scope.run(|| {
                    board::control_call(
                        "board.session",
                        serde_json::json!({"project":project,"number":number}),
                    )
                }) })
                .await;
            let _ = this.update_in(cx, |this, window, cx| { if this.board_scope.as_ref() != Some(&scope) { return; }
                this.opening_thread_session = false;
                let mut opened = None;
                match result {
                    Ok(result) => {
                        let mut record = result["terminal"].clone();
                        if let Some(address) = record["address"].as_str().map(str::to_owned) {
                            let address =
                                if crate::core_bin::cloud() || result["location"] == "local" {
                                    address
                                } else {
                                    format!("cloud:{address}")
                                };
                            record["address"] = serde_json::json!(address);
                            this.adopt_local_terminal(record, false, cx);
                            opened = Some(address);
                            this.refresh_now(window, cx);
                        }
                    }
                    Err(e) => this.say(format!("{e:#}"), cx),
                }
                // FEN-316/330: into the modal, if it still shows the thread.
                this.session_modal_resumed(&origin, number, opened, cx);
                cx.notify();
            });
        }));
        true
    }

    /// Writes a status already shown (`status_override`) to the board, and
    /// puts `previous` back if the board refuses it.
    pub(super) fn write_status(
        &mut self,
        project: String,
        n: u64,
        status: &'static str,
        previous: Option<String>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let key = (project.clone(), n);
        let Some(scope) = self.board_scope.clone() else { return; };
        let worker_scope = scope.clone();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let changed = project.clone();
            let done = cx
                .background_spawn(async move { worker_scope.run(|| { board::set_status(&changed, n, status) }) })
                .await;
            let _ = this.update_in(cx, |this, window, cx| { if this.board_scope.as_ref() != Some(&scope) { return; } match done {
                Ok(_) => {
                    if status == "resolved" {
                        this.end_thread_sessions(&project, n, window, cx);
                    }
                    this.refresh_now(window, cx)
                }
                Err(e) => {
                    this.forget_just_done(&project, n);
                    if this.status_override.get(&key).map(String::as_str) == Some(status) {
                        this.status_override.remove(&key);
                        if let Some(previous) = previous {
                            this.show_status(&project, n, &previous);
                        }
                        this.refresh_now(window, cx);
                    }
                    this.say(format!("{e:#}"), cx)
                }
            } });
        }));
    }

    /// Sets request `n`'s status everywhere the window shows it.
    fn show_status(&mut self, project: &str, n: u64, status: &str) {
        if let Some(r) = self
            .requests
            .get_mut(project)
            .and_then(|list| list.iter_mut().find(|r| r.number == n))
        {
            r.status = status.to_owned();
        }
    }

    /// A fetched request keeps the status the user just set until the board
    /// reports it too.
    fn apply_status_override(&mut self, project: &str, r: &mut Request) {
        let key = (project.to_owned(), r.number);
        match self.status_override.get(&key) {
            Some(status) if *status == r.status => {
                self.status_override.remove(&key);
            }
            Some(status) => r.status = status.clone(),
            None => {}
        }
    }

    /// THI-47: the thread scheduler ends a done thread's sessions (threadrunner
    /// reclaim), but only after the Mac's board syncs to the cloud and the
    /// cloud's scheduler and session list catch up, so the sidebar kept the
    /// row for several seconds. End them here, the way closing the tab does,
    /// so the row goes at once. A working agent is left to finish its turn,
    /// as the thread scheduler does; it ends it afterwards.
    fn end_thread_sessions(&mut self, project: &str, n: u64, window: &mut Window, cx: &mut Context<Self>) {
		let scoped: Vec<_> = self.sessions.iter().filter(|s| s.address.starts_with("cloud:") || self.board_scope.as_ref().is_some_and(|scope| scope.0 == s.board_scope)).cloned().collect();
        for key in thread_sessions_to_end(&scoped, project, n) {
            self.close_tab_key(key, window, cx);
        }
    }

    /// The terminal view of a cloud terminal, or of a local shell (`local:<address>`).
    fn terminal(
        &mut self,
        key: &str,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Option<Entity<TerminalView>> {
        if let Some(t) = self.terms.get(key) {
            let t = t.clone();
            if key.starts_with("cloud:") {
                self.touch_cloud_view(key, window, cx);
            }
            return Some(t);
        }
        let (core, address) = if let Some(a) = key.strip_prefix("cloud:") {
            let _ = a;
            self.ensure_cloud_view(key, window, cx);
            let address = self.cloud_views.get(key)?.clone();
            self.touch_cloud_view(key, window, cx);
            (self.local.clone()?, address)
        } else if let Some(a) = key.strip_prefix("local:") {
            (self.local.clone()?, a.to_owned())
        } else {
            (self.core.clone()?, key.to_owned())
        };
        let addr = key.to_owned();
        let cloud = key.starts_with("cloud:");
        let view = cx.new(|cx| {
            let mut view = TerminalView::attach(core, address, (120, 40), cx);
            if cloud {
                view.relay_colors();
            }
            view
        });
        let sub = cx.subscribe_in(
            &view,
            window,
            move |this, _, ev: &TerminalEvent, window, cx| match ev {
                TerminalEvent::Link(click) => {
                    if let Some(target @ crate::links::Target::Url(_)) = &click.native {
                        crate::links::open(target);
                    }
                }
                TerminalEvent::Notice { title, body } => this.say(format!("{title}: {body}"), cx),
                TerminalEvent::Ended => {
                    if addr.starts_with("cloud:") {
                        this.cloud_view_ended(addr.clone(), window, cx);
                    } else {
                        this.tab_closed(&addr, window, cx);
                    }
                    cx.notify();
                }
                TerminalEvent::TitleChanged => cx.notify(),
                _ => {}
            },
        );
        self._subs.push(sub);
        self.terms.insert(key.to_owned(), view.clone());
        Some(view)
    }

    /// The key of the tab shown in a session (its agent's address, or `local:<shell>`).
    fn shown_tab(&self, session: &str) -> String {
        self.tab
            .get(session)
            .cloned()
            .unwrap_or_else(|| session.to_owned())
    }

    /// Whether cloud view `key` should currently be held by the cloud (`hidden`)
    /// because the window is not visible or `key` is not the shown session/modal.
    pub(super) fn is_cloud_view_hidden(&self, key: &str, window: &Window) -> bool {
        if !window.is_visible() {
            return true;
        }
        if let Some(Route::Session(id)) = &self.route {
            if self.shown_tab(id) == key {
                return false;
            }
        }
        if let Some(m) = self.session_modal.as_ref().filter(|m| m.tab == session_modal::ModalTab::Session) {
            if m.address.as_deref() == Some(key) {
                return false;
            }
        }
        true
    }

    /// FEN-468 / FEN-735: tells each cloud view's `fen attach` whether the view
    /// is on screen (the shown session tab, or the session modal's Session tab,
    /// in a visible window). The cloud merges a hidden view's output into one
    /// frame every few seconds, so a busy agent in a background tab or occluded
    /// window costs next to nothing here; shown again, its latest screen comes
    /// at once. Files are written only when a view's state changes.
    fn sync_view_states(&mut self, window: &Window) {
        if self.view_states.is_empty() {
            return;
        }
        let visible = window.is_visible();
        let mut shown = Vec::new();
        if let Some(Route::Session(id)) = &self.route {
            shown.push(self.shown_tab(id));
        }
        if let Some(m) = self.session_modal.as_ref().filter(|m| m.tab == session_modal::ModalTab::Session) {
            if let Some(address) = &m.address {
                shown.push(address.clone());
            }
        }
        for (key, (path, last)) in self.view_states.iter_mut() {
            let hidden = !(visible && shown.iter().any(|k| k == key));
            if *last == Some(hidden) {
                continue;
            }
            let next = path.with_extension("next");
            let written = std::fs::write(&next, if hidden { "hidden\n" } else { "shown\n" })
                .and_then(|_| std::fs::rename(&next, path));
            if written.is_ok() {
                *last = Some(hidden);
            }
        }
    }

    /// FEN-468: cloud views started by an older build don't follow a view
    /// state file, so their output is never held. End them once (the cloud
    /// sessions stay); a view reattaches, following its state, when shown.
    fn retire_old_views(&mut self, cx: &mut Context<Self>) {
        if self.old_views_retired {
            return;
        }
        let (Some(core), Some(events)) = (self.local.clone(), self.events.as_ref()) else {
            return;
        };
        self.old_views_retired = true;
        let kept: std::collections::HashSet<&String> = self.cloud_views.values().collect();
        let old: Vec<String> = events.live()["terminals"]
            .as_array()
            .into_iter()
            .flatten()
            .filter(|r| r["labels"]["fennec.cloud-view"].is_string() && r["labels"]["fennec.view-state"] != "1")
            .filter_map(|r| r["address"].as_str().map(str::to_owned))
            .filter(|a| !kept.contains(a))
            .collect();
        // FEN-1122: state files of views that ended without being let go
        // (173 had piled up on one Mac). A file still followed by a running
        // `fen attach` stays: its view would otherwise count as shown.
        let mut followed: std::collections::HashSet<std::path::PathBuf> =
            self.view_states.values().map(|(path, _)| path.clone()).collect();
        followed.extend(
            events.live()["terminals"]
                .as_array()
                .into_iter()
                .flatten()
                .filter(|r| !old.iter().any(|a| r["address"].as_str() == Some(a)))
                .filter_map(|r| r["labels"]["fennec.cloud-view"].as_str())
                .map(cloud::view_state_path),
        );
        cx.background_spawn(async move { cloud::sweep_view_states(&followed) }).detach();
        if old.is_empty() {
            return;
        }
        self._tasks.push(cx.spawn(async move |_, cx| {
            let _ = cx
                .background_spawn(async move {
                    for address in old {
                        let _ = core.call("terminal.kill", serde_json::json!({"terminal": address}));
                    }
                })
                .await;
        }));
    }

    fn shown_terminal(&self) -> Option<Entity<TerminalView>> {
        match &self.route {
            Some(Route::Session(a)) => self.terms.get(&self.shown_tab(a)).cloned(),
            _ => None,
        }
    }

    // ---------- local shells ----------

    /// Connects to this Mac's core once, and finds the shells left from before.
    fn with_local(
        &mut self,
        window: &mut Window,
        cx: &mut Context<Self>,
        then: impl FnOnce(&mut Self, &mut Window, &mut Context<Self>) + 'static,
    ) {
        if self.local.as_ref().is_some_and(|c| !c.is_closed()) {
            return then(self, window, cx);
        }
        self.local = None;
        let Some(program) = crate::core_bin::local() else {
            return;
        };
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let connected = cx
                .background_spawn(async move {
                    let core = crate::core_bin::using(program, Core::connect)?;
                    let listed = core.call("terminal.list", serde_json::json!({}))?;
                    anyhow::Ok((core, listed))
                })
                .await;
            let _ = this.update_in(cx, |this, window, cx| match connected {
                Ok((core, listed)) => {
                    for t in listed["terminals"].as_array().into_iter().flatten() {
                        if let (Some(of), Some(a)) = (
                            t["labels"]["fennec.shell-of"].as_str(),
                            t["address"].as_str(),
                        ) {
                            this.shell_names
                                .insert(a.to_owned(), sessions::shell_name(t));
                            this.directories
                                .insert(a.to_owned(), sessions::terminal_directory(t));
                            let list = this.shells.entry(of.to_owned()).or_default();
                            if !list.iter().any(|x| x == a) {
                                list.push(a.to_owned());
                            }
                        }
                    }
                    this.watch_core(core.clone(), window, cx);
                    this.local = Some(core);
                    then(this, window, cx);
                    cx.notify();
                }
                Err(e) => {
                    this.creating_local = false;
                    this.say(format!("{e:#}"), cx)
                }
            });
        }));
    }

    fn new_shell(&mut self, session: Session, window: &mut Window, cx: &mut Context<Self>) {
        if crate::preview::active() {
            return;
        }
        self.new_shell_once(session, true, window, cx);
    }

    /// `retry`: a core left running by an earlier Fennec.app refuses new terminals
    /// once the app (and its herdr-core) was replaced ("no holder ... is not
    /// current"); Fennec's own instance is restarted and asked once more.
    fn new_shell_once(
        &mut self,
        session: Session,
        retry: bool,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.with_local(window, cx, move |this, window, cx| {
            let Some(core) = this.local.clone() else {
                return;
            };
            let display = crate::terminal::initial_display(window);
            let name = session.group_key();
            this._tasks.push(cx.spawn_in(window, async move |this, cx| {
                let started = cx
                    .background_spawn(async move {
                        let shell = std::env::var("SHELL").unwrap_or_else(|_| "/bin/zsh".into());
                        let home = std::env::var("HOME").ok();
                        core.run(
                            vec!["/usr/bin/env".into(), "-u".into(), "NO_COLOR".into(), shell, "-l".into()],
                            home,
                            serde_json::json!({"fennec.shell-of": name}),
                            None,
                            None,
                            display,
                        )
                    })
                    .await;
                let stale = matches!(&started, Err(e) if format!("{e:#}").contains("no holder") || format!("{e:#}").contains("is not current"));
                if stale && retry {
                    let restarted = cx
                        .background_spawn(async move {
                            let program = crate::core_bin::local()?;
                            crate::spawn::command(program).args(["server", "restart"]).output().ok()
                        })
                        .await;
                    let _ = this.update_in(cx, |this, window, cx| {
                        if restarted.is_none() {
                            return this.say(t("try_again"), cx);
                        }
                        this.local = None;
                        this.new_shell_once(session, false, window, cx);
                    });
                    return;
                }
                let _ = this.update_in(cx, |this, window, cx| match started {
                    Ok(address) => {
                        if let Some(group) = this.layout_group(&session.address) {
                            this.layout.pending = Some(serde_json::json!({"operation":"move","tab":format!("local:{address}"),"target":group.id}));
                        }
                        let list=this.shells.entry(session.group_key()).or_default();
                        if !list.contains(&address){list.push(address.clone());}
                        this.shell_names.entry(address.clone()).or_insert_with(||sessions::shell_name(&serde_json::Value::Null));
                        this.set_shown_tab(session.address.clone(), format!("local:{address}"), cx);
                        this.route = Some(Route::Session(session.address.clone()));
                        this.pending_focus = Some(format!("local:{address}"));
                        this.focus.focus(window, cx);
                        cx.notify();
                    }
                    Err(e) => this.say(format!("{e:#}"), cx),
                });
            }));
        });
    }

    fn close_shell(&mut self, address: String, window: &mut Window, cx: &mut Context<Self>) {
        let Some(core) = self.local.clone() else {
            return;
        };
        let target = address.clone();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let result = cx
                .background_spawn(async move {
                    core.call("terminal.kill", serde_json::json!({"terminal":target}))
                })
                .await;
            let _ = this.update_in(cx, |this, window, cx| {
                if result.is_ok() {
                    this.tab_closed(&format!("local:{address}"), window, cx);
                } else {
                    this.say(t("try_again"), cx);
                }
                cx.notify();
            });
        }));
    }
    pub(crate) fn open_app_settings(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if self.route != Some(Route::AppSettings) {
            self.app_preferences.previous = self.route.clone();
        }
        self.go(Route::AppSettings, window, cx);
        self.load_billing(window, cx);
        self.load_model_order(window, cx);
        self.focus.focus(window, cx);
    }

    fn new_tab(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let context = if self.route == Some(Route::AppSettings) {
            &self.app_preferences.previous
        } else {
            &self.route
        };
        if let Some(Route::Session(id)) = context {
            if let Some(session) = self.sessions.iter().find(|s| &s.address == id).cloned() {
                self.new_shell(session, window, cx);
                return;
            }
        }
        self.start_session(String::new(), window, cx);
    }
    fn tab_keys(&self) -> Vec<String> {
        let Some(Route::Session(id)) = &self.route else {
            return Vec::new();
        };
        self.group_tabs(id)
    }
    fn pick_tab(&mut self, index: usize, cx: &mut Context<Self>) {
        let Some(Route::Session(id)) = &self.route else {
            return;
        };
        if let Some(key) = self.tab_keys().get(index) {
            self.set_shown_tab(id.clone(), key.clone(), cx);
            self.pending_focus = Some(key.clone());
            cx.notify();
        }
    }
    fn step_tab(&mut self, delta: isize, cx: &mut Context<Self>) {
        let Some(Route::Session(id)) = &self.route else {
            return;
        };
        let keys = self.tab_keys();
        if keys.is_empty() {
            return;
        }
        let current = keys
            .iter()
            .position(|k| k == &self.shown_tab(id))
            .unwrap_or(0);
        self.pick_tab(
            (current as isize + delta).rem_euclid(keys.len() as isize) as usize,
            cx,
        );
    }
    fn adopt_local_terminal(
        &mut self,
        record: serde_json::Value,
        select: bool,
        cx: &mut Context<Self>,
    ) {
        let Some(terminal) = sessions::from_terminals(&[record]).pop() else {
            return;
        };
        let address = terminal.address.clone();
        if let Some(view) = self.terms.remove(&format!("local:{address}")) {
            view.read(cx).detach();
        }
        if let Some(tabs) = self.shells.get_mut(&terminal.group_key()) {
            tabs.retain(|a| a != &address);
        }
        self.sessions.retain(|s| s.address != address);
        self.sessions.push(terminal);
        if select {
            self.confirmed_session = Some(address.clone());
            self.pending_focus = Some(address.clone());
            self.route = Some(Route::Session(address));
        }
        cx.notify();
    }
    pub(super) fn close_tab_key(&mut self, key: String, window: &mut Window, cx: &mut Context<Self>) {
        if matches!(&self.route,Some(Route::Session(root)) if self.shown_tab(root)==key) {
            self.focus.focus(window, cx);
        }
        if let Some(address) = key.strip_prefix("local:") {
            self.close_shell(address.to_owned(), window, cx);
            return;
        }
        if key.starts_with("cloud:") {
            self.close_cloud_session(key, window, cx);
            return;
        }
        let remote = crate::core_bin::cloud();
        let Some(core) = self.core.clone() else {
            return;
        };
        let address = key.clone();
        let root = self.layout.members.get(&key).or_else(|| self.sessions.iter().find(|s| s.address == key));
        let thread = root.filter(|s| !s.project.is_empty()).and_then(|s| s.request.map(|number| (board::Scope(s.board_scope.clone()), s.project.clone(), number, s.name.clone())));
        let remote_target = if remote {
            root.map(|s| (s.name.clone(), s.runtime_id.clone()))
        } else {
            None
        };
        let promotion = if remote || !self.layout.groups.is_empty() {
            None
        } else {
            root.and_then(|s| {
                self.shells
                    .get(&s.group_key())
                    .and_then(|tabs| tabs.first())
                    .map(|a| (s.name.clone(), a.clone()))
            })
        };
        self._tasks.push(cx.spawn_in(window,async move|this,cx|{
            let result=cx.background_spawn(async move{
                if let Some((scope,project,number,session))=thread {
                    let stopped=scope.run(|| board::call("POST", &format!("/v1/projects/{project}/requests/{number}/stop"), Some(serde_json::json!({"session":session}))))?;
                    if stopped["scheduled"].as_bool()==Some(true) { return anyhow::Ok(None); }
                }
                let promoted=if let Some((name,child))=promotion{Some(core.call("terminal.label",serde_json::json!({"terminal":child,"labels":{"fennec.session":name,"fennec.agent":"shell","fennec.shell-of":""}}))?)}else{None};
                if let Some((name,runtime_id))=remote_target{let params=if runtime_id.is_empty(){serde_json::json!({"session_id":name})}else{serde_json::json!({"session_id":name,"expected_runtime_id":runtime_id})};crate::control::call("sessions.stop",params)?;}else{core.call("terminal.kill",serde_json::json!({"terminal":address}))?;}
                anyhow::Ok(promoted)
            }).await;
            let _=this.update_in(cx,|this,window,cx|match result{
                Ok(promoted)=>{
                    let select=this.route==Some(Route::Session(key.clone()))||this.route.is_none();
                    this.tab_closed(&key,window,cx);
                    if let Some(record)=promoted{this.adopt_local_terminal(record,select,cx);}
                    cx.notify();
                },Err(e)=>this.say(format!("{e:#}"),cx)
            });
        }));
    }
    fn step_session(&mut self, delta: isize, window: &mut Window, cx: &mut Context<Self>) {
        if self.sessions.is_empty() {
            return;
        }
        let current = self
            .sessions
            .iter()
            .position(|s| self.route == Some(Route::Session(s.address.clone())))
            .unwrap_or(0);
        let index = (current as isize + delta).rem_euclid(self.sessions.len() as isize) as usize;
        self.go(
            Route::Session(self.sessions[index].address.clone()),
            window,
            cx,
        );
    }

    /// Key bindings the terminal core sends up (keys.rs).
    fn on_shell_action(&mut self, a: &ShellAction, window: &mut Window, cx: &mut Context<Self>) {
        if self.context_menu.is_some() {
            return;
        }
        match a.id() {
            "app.settings" => {
                self.open_app_settings(window, cx);
                return;
            }
            "tab.new" => {
                self.new_tab(window, cx);
                return;
            }
            "tab.next" => {
                self.step_tab(1, cx);
                return;
            }
            "tab.prev" => {
                self.step_tab(-1, cx);
                return;
            }
            "tab.close" => {
                if let Some(Route::Session(id)) = &self.route {
                    self.close_tab_key(self.shown_tab(id), window, cx);
                } else if !self.close_top(window, cx) {
                    // FEN-677: nothing open over the project; ⌘W isn't ours.
                    cx.propagate();
                }
                return;
            }
            "focus.next" | "focus.prev" => {
                self.step_focus(a.id() == "focus.next", window, cx);
                return;
            }
            "workspace.next" | "workspace.prev" | "project.next" | "project.prev" => {
                self.step_project(if a.id() == "workspace.next" || a.id() == "project.next" { 1 } else { -1 }, window, cx);
                return;
            }
            "space.next" | "agent.next" => {
                self.step_session(1, window, cx);
                return;
            }
            "space.prev" | "agent.prev" => {
                self.step_session(-1, window, cx);
                return;
            }
            "request.new" => {
                self.focus_new_request(window, cx);
                return;
            }
            "history.back" | "history.forward" => {
                self.go_history(a.id() == "history.back", window, cx);
                return;
            }
            "mod.open:picker" => {
                self.focus_search(window, cx);
                return;
            }
            "mod.open:tui-prefix" => {
                self.prefix = true;
                self.focus.focus(window, cx);
                cx.notify();
                return;
            }
            "mod.open:tui-close-others" => {
                self.confirm_close_other_tabs(window, cx);
                return;
            }
            "app.zoom_in" | "app.zoom_out" | "app.zoom_reset" => {
                let mut settings = (*crate::settings::get()).clone();
                settings.zoom = match a.id() {
                    "app.zoom_in" => (settings.zoom + 0.1).min(2.0),
                    "app.zoom_out" => (settings.zoom - 0.1).max(0.5),
                    _ => 1.0,
                };
                crate::settings::set(settings);
                cx.notify();
                return;
            }
            _ => {}
        }
        if let Some(index) = a
            .id()
            .strip_prefix("tab.select:")
            .and_then(|n| n.parse::<usize>().ok())
        {
            self.pick_tab(index.saturating_sub(1), cx);
            return;
        }
        if let Some(index) = a
            .id()
            .strip_prefix("workspace.select:")
            .or_else(|| a.id().strip_prefix("project.select:"))
            .and_then(|n| n.parse::<usize>().ok())
        {
            self.pick_project(index.saturating_sub(1), window, cx);
            return;
        }
        if let Some(index) = a
            .id()
            .strip_prefix("space.select:")
            .and_then(|n| n.parse::<usize>().ok())
        {
            if let Some(s) = self.sessions.get(index.saturating_sub(1)) {
                self.go(Route::Session(s.address.clone()), window, cx);
            }
            return;
        }
        let Some(t) = self.shown_terminal() else {
            return cx.propagate();
        };
        match a.id() {
            "terminal.copy" => {
                t.update(cx, |t, cx| t.copy(cx));
            }
            "terminal.paste" => t.update(cx, |t, cx| t.paste(cx)),
            "terminal.paste_image" => t.update(cx, |t, cx| t.paste_image(cx)),
            "terminal.select_all" => t.update(cx, |t, cx| t.select_all(cx)),
            "terminal.search" => t.update(cx, |t, cx| t.open_search(window, cx)),
            _ => cx.propagate(),
        }
    }

    fn query(&self, cx: &App) -> String {
        self.search.read(cx).value().trim().to_lowercase()
    }

    // ---------- organization, new project, new session ----------

    fn start_session(&mut self, agent: String, window: &mut Window, cx: &mut Context<Self>) {
        self.start_session_selection(agent, true, window, cx);
    }
    pub(super) fn start_session_selection(
        &mut self,
        agent: String,
        select: bool,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if crate::preview::active() {
            cx.notify();
            return;
        }
        if !crate::core_bin::cloud() || agent.is_empty() {
            if self.creating_local {
                return;
            }
            self.creating_local = true;
            let origin = self.route.clone();
            let display = crate::terminal::initial_display(window);
            self.with_local(window, cx, move |this, window, cx| {
                let Some(core) = this.local.clone() else { return; };
                this._tasks.push(cx.spawn_in(window, async move |this, cx| {
                    let started = cx.background_spawn(async move {
                        let shell = std::env::var("SHELL").unwrap_or_else(|_| "/bin/zsh".into());
                        let command = if agent == "cursor" { "cursor-agent" } else { &agent };
                        let argv = if agent.is_empty() { vec![shell, "-l".into()] }
                            else { vec![shell, "-ilc".into(), format!("exec {command}")] };
                        let name = format!("desktop-{}", sessions::now_ms());
                        // A long-lived core can retain NO_COLOR from a noninteractive launcher.
                        let argv = [vec!["/usr/bin/env".into(), "-u".into(), "NO_COLOR".into()], argv].concat();
                        let cwd = if agent.is_empty() { None } else { board::local_folder(&agent, &name) }
                            .or_else(|| std::env::var("HOME").ok());
                        core.run(argv, cwd, serde_json::json!({"fennec.session":name, "fennec.agent":if agent.is_empty() { "shell" } else { &agent }}), None, None, display)
                    }).await;
                    let _ = this.update(cx, |this, cx| {this.creating_local=false;match started {
                        Ok(address) => { let key = if crate::core_bin::cloud() { format!("local:{address}") } else { address }; this.confirmed_session = Some(key.clone()); if select && (this.route==origin || this.route.is_none()) {this.pending_focus = Some(key.clone()); this.route = Some(Route::Session(key));} cx.notify(); },
                        Err(e) => this.say(format!("{e:#}"), cx),
                    }});
                }));
            });
            return;
        }
        let origin = self.route.clone();
        self.starting = Some(String::new());
        startup_cache::session_clicked(&agent);
        cx.notify();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let started = cx
                .background_spawn(async move { board::start_session(&agent) })
                .await;
            startup_cache::session_started(started.as_ref().ok().map(String::as_str));
            let _ = this.update_in(cx, |this, window, cx| match started {
                Ok(name) => {
                    this.starting = if this.route == origin {
                        Some(name)
                    } else {
                        None
                    };
                    this.terminals_changed(window, cx);
                }
                Err(e) => {
                    this.starting = None;
                    this.say(format!("{e:#}"), cx);
                }
            });
        }));
    }

    fn open_new_project(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        self.open_new_project_from(None, window, cx);
    }

    pub(super) fn open_new_project_from(
        &mut self,
        return_focus: Option<FocusHandle>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let name = cx.new(|cx| InputState::new(window, cx).placeholder(t("name_project")));
        name.read(cx).focus_handle(cx).focus(window, cx);
        let enter = cx.subscribe_in(&name, window, |this, _, ev: &InputEvent, window, cx| {
            if let InputEvent::PressEnter { .. } = ev {
                this.create_project(window, cx);
            }
        });
        self.new_project = Some(NewProject {
            name,
            creating: false,
            _enter: enter,
            return_focus,
        });
        // FEN-1078: fresh readiness for the dialog's no-agent hint.
        self.refresh_agent_readiness(cx);
        cx.notify();
    }

    fn create_project(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let Some(np) = self.new_project.as_mut() else {
            return;
        };
        let name = np.name.read(cx).value().trim().to_owned();
        if name.is_empty() || np.creating {
            return;
        }
        let Some(scope) = self.board_scope.clone() else { return; };
        np.creating = true;
        cx.notify();
        let color = board::COLORS[self.projects.len() % board::COLORS.len()];
        let created_by = self.author();
        let language = crate::i18n::language().to_owned();
        let worker_scope = scope.clone();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let created = cx
                .background_spawn(async move { worker_scope.run(|| {
                    // FEN-603: every agent ready on the cloud computer; if
                    // the list can't be read, Claude Code as before.
                    let agents = board::ready_agents().unwrap_or_default();
                    board::create_project(&name, "", "", "", color, &agents, &created_by, &language)
                }) })
                .await;
            let _ = this.update_in(cx, |this, window, cx| {
                if let Some(np) = this.new_project.as_mut() {
                    np.creating = false;
                }
                if this.board_scope.as_ref() != Some(&scope) { return; }
                match created {
                    Ok(p) => {
                        if let Some(np) = this.new_project.as_mut() {
                            np.return_focus = None;
                        }
                        this.close_new_project(window, cx);
                        *this.rail_drag.reveal.borrow_mut() = Some(p.id.clone());
                        this.projects.push(p.clone());
                        this.go(Route::Project(p.id), window, cx);
                    }
                    Err(err) => {
                        let msg = if crate::control::fault_code(&err) == "name_taken" {
                            t("name_taken")
                        } else {
                            t("create_project_failed")
                        };
                        this.say(msg, cx);
                    }
                }
                cx.notify();
            });
        }));
    }

    /// FEN-372: the New project dialog fades out. FEN-1066: focus goes
    /// back to the window (the channel's box on a project), as when a
    /// thread detail closes; left on the fading name field or Cancel, it
    /// went nowhere, and Tab, typing and ⌘K did nothing until a click.
    /// FEN-1080: when opened from a keyboard-focused button that is still
    /// drawn, focus returns to that button.
    fn close_new_project(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if let Some(mut np) = self.new_project.take() {
            let opener = np.return_focus.take();
            self.leave(leaving::Ghost::NewProject(np), cx);
            self.restore_modal_focus(opener, window, cx);
            cx.notify();
        }
    }

    fn new_project_dialog(&self, cx: &mut Context<Self>) -> Option<AnyElement> {
        const WIDTH: f32 = 380.0;
        let np = self.new_project.as_ref()?;
        let empty = np.name.read(cx).value().trim().is_empty();
        let creating = np.creating;
        // FEN-1078: with no agent ready the project gets no replies yet, so
        // the dialog says so with the channel's own hint and menu bar action.
        // Creating is never blocked, and with an agent ready nothing shows.
        let agent_hint = match &self.main.agent_readiness {
            main_channel::readiness::AgentReadiness::ReadyOrUnknown => None,
            main_channel::readiness::AgentReadiness::SignInRequired => {
                Some((t("channel_sign_in_agent_hint"), t("channel_open_menubar"), None))
            }
            main_channel::readiness::AgentReadiness::ModelSelectionRequired { agent } => {
                Some((t("channel_choose_model_hint"), t("channel_choose_model"), Some(agent.clone())))
            }
        };
        let card = v_flex()
            .id("new-project")
            // FEN-677: Tab cycles between the name and Cancel.
            .track_focus(&self.overlay_focus)
            .w(px(WIDTH))
            .pt(px(18.0))
            .px(px(18.0))
            .pb(px(16.0))
            .gap(px(14.0))
            .rounded(px(14.0))
            .border_1()
            .border_color(c("f_field"))
            .bg(c("f_card"))
            .shadow_lg()
            .on_click(|_, _, cx| cx.stop_propagation())
            .child(
                div()
                    .text_size(px(15.0))
                    .font_weight(FontWeight::SEMIBOLD)
                    .child(t("new_project")),
            )
            .child(
                div()
                    .h(px(38.0))
                    .px(px(11.0))
                    .rounded(px(9.0))
                    .border_1()
                    .border_color(c("f_field"))
                    .bg(c("f_card"))
                    .flex()
                    .items_center()
                    .text_size(px(14.0))
                    .child(Input::new(&np.name)),
            )
            .when_some(agent_hint, |card, (hint, label, agent)| {
                card.child(
                    h_flex()
                        .debug_selector(|| "np-agent-hint".into())
                        .gap(px(10.0))
                        .items_center()
                        .child(div().flex_1().min_w_0().text_size(px(12.5)).text_color(c("f_muted")).child(hint))
                        .child(
                            ui::key_stop(secondary_button("np-open-menubar", label, false), ui::tab_tier::OVERLAY, false)
                                .flex_none()
                                .debug_selector(|| "np-open-menubar".into())
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    main_channel::readiness::open_menubar_panel(agent.as_deref());
                                    this.refresh_agent_readiness(cx);
                                })),
                        ),
                )
            })
            .child(
                h_flex()
                    .justify_end()
                    .gap(px(8.0))
                    .child(ui::key_stop(secondary_button("np-cancel", t("cancel"), false), ui::tab_tier::OVERLAY, false).on_click(
                        cx.listener(|this, _, window, cx| this.close_new_project(window, cx)),
                    ))
                    .child(
                        // Enter in the name creates it; no stop here.
                        primary_button("np-create", if creating { t("creating_project") } else { t("create") })
                            .when(empty || creating, |b| b.opacity(0.4))
                            .on_click(cx.listener(|this, _, window, cx| {
                                this.create_project(window, cx)
                            })),
                    ),
            );
        let scrim = div()
            .id("scrim")
            .absolute()
            .inset_0()
            .flex()
            .items_center()
            .justify_center()
            .occlude()
            .on_click(cx.listener(|this, _, window, cx| this.close_new_project(window, cx)))
            // FEN-372: the scrim fades in; the card keeps its width and
            // fades in rising 8 px (it used to spring its width, re-laying
            // its text out every frame).
            .child(motion::backdrop("np-scrim-in", div().absolute().inset_0().bg(hsla(0.0, 0.0, 0.0, 0.35))))
            .child(motion::dialog("np-card-in", card));
        Some(scrim.into_any_element())
    }

    // ---------- project ----------

    fn project(&self, p: &Project, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let visible: Vec<u64> = self.requests.get(&p.id).into_iter().flatten()
            .filter(|request| !request.resolved() && (Self::can_mark_done(&request.status) || request.status == "working"))
            .map(|request| request.number).collect();
        let wakeups = self.side_tab == SideTab::Wakeups;
        let monitors = self.side_tab == SideTab::Monitors;
        let usage = self.side_tab == SideTab::Usage;
        if !wakeups || self.side_hidden {
            self.list_glide.borrow_mut().reset();
            self.list_ghosts.borrow_mut().clear();
        }
        // FEN-418: the segment's pill slides and the list fades up from
        // half opacity; frames only while that runs.
        let slide =
            segment_slide::side(project_panel::side_index(self.side_tab), std::time::Instant::now());
        if slide.running {
            window.request_animation_frame();
        }
        // FEN-436: frames come from the window's render (`screen_motion::running`).
        let project_in = screen_motion::project_opacity(std::time::Instant::now());
        v_flex()
            .relative()
            .debug_selector(|| "list-column".into())
            .w(px(self.list_width(window)))
            .min_w_0()
            .h_full()
            .flex_none()
            // FEN-318: the project details pane. FEN-342: on the channel's
            // background, like Grok bot's right panel (only the sidebar is
            // darker). FEN-394: its lists have no cards on it.
            .bg(c("background"))
            .sep_l()
            .child(self.side_top(p, cx))
            // FEN-482 (#791): the tabs stay put; only what is under them
            // scrolls (FEN-318 had them scroll with the list).
            .child(div().w_full().flex_none().px(px(14.0)).child(self.side_head(slide, cx)))
            .child(
                v_flex()
                    .id("requests")
                    .debug_selector(|| "side-scroll".into())
                    .flex_1()
                    .min_h_0()
                    .overflow_y_scroll()
                    .track_scroll(&self.list_scroll)
                    .px(px(14.0))
                    .pb(px(14.0))
                    .child(
                        v_flex()
                            .w_full()
                            // FEN-436: another project's list fades in too.
                            .when(slide.running || project_in < 1.0, |d| {
                                let tab = if slide.running {
                                    segment_slide::CONTENT_FROM + (1.0 - segment_slide::CONTENT_FROM) * slide.progress
                                } else {
                                    1.0
                                };
                                d.opacity(tab * project_in)
                            })
                    // FEN-926: owner-agent wake heatmap and activity timeline.
                    .when(wakeups, |d| d.child(self.wakeups_view(p, window, cx)))
                    // FEN-1322: the project's monitors.
                    .when(monitors, |d| d.child(self.monitors_view(p, cx)))
                    // FEN-472 (#699): the subscriptions' usage.
                    .when(usage, |d| d.child(self.usage_view(window, cx))),
                    ),
            )
            .child(self.list_resize_handle(cx))
            .when(!wakeups, |element| {
                computer::occlude(None, window);
                element
            })
            .when(wakeups, |element| element.children(self.summary_panel(p, &visible, window)))
    }

    /// One Sessions card. `live: false` is the copy fading out after the
    /// card left the list (FEN-430): the same look, but nothing to click,
    /// hover or right-click, and no spinner (native spinners don't fade).
    #[allow(clippy::too_many_arguments)]
    fn session_card(
        &self,
        p: &Project,
        r: &Request,
        opacity: f32,
        just_done: bool,
        live: bool,
        now: u64,
        cx: &mut Context<Self>,
    ) -> AnyElement {
        let n = r.number;
        if just_done {
            // FEN-338: marked done → at once a one-line "✓ Done" row in its
            // place (the cards under it glide up), then it leaves.
            return self.done_card(&p.key, r);
        }
        let age = sessions::age(sessions::rfc3339_ms(r.age_timestamp()), now);
        let state = ui::CardState::of(&r.status, &r.failure_code);
        // FEN-444 (user: the right-hand column of spinner / blank / age read
        // as sparse filler): the state is a mark in a fixed slot left of
        // the title, aligned with its first line, Linear/Things style.
        let (mark, age, action) = if live {
            let steady = if state == ui::CardState::Running {
                // FEN-352: the orange-yellow spinner, drawn by the motion
                // layer (natively on macOS: no idle frames, still while the
                // window is inactive and with Reduce motion).
                div()
                    .debug_selector(move || format!("session-card-running-{n}"))
                    .child(motion_layer::spinner(SharedString::from(format!("card-spinner-{n}"))))
                    .into_any_element()
            } else {
                Self::card_status_face(n, state.key())
            };
            let action = Self::can_mark_done(&r.status).then(|| self.card_mark_done(p.id.clone(), n, cx));
            (
                // FEN-434: a status change (Running → In review) fades the
                // old mark out and the new one in.
                swap::swap(format!("card-status-{n}"), state.key(), steady, move |key| {
                    Self::card_status_face(n, key)
                })
                .enter_ghost()
                .flex_none()
                .into_any_element(),
                // FEN-434: "5m" → "6m" swaps like a status (only when the
                // words change, never per tick).
                swap::swap_text(format!("card-age-{n}"), age, |d| d).end().flex_none().into_any_element(),
                // In review's Mark done (FEN-302), at the title's right; it
                // fades in and out with the status like the mark.
                swap::swap(
                    format!("card-action-{n}"),
                    if action.is_some() { "mark-done" } else { "" },
                    action.unwrap_or_else(|| div().into_any_element()),
                    |key| match key {
                        "mark-done" => Self::mark_done_face().into_any_element(),
                        _ => div().into_any_element(),
                    },
                )
                .end()
                .flex_none()
                .into_any_element(),
            )
        } else {
            // The copy fading out (FEN-430): the still mark; a running
            // card's slot stays empty (a native spinner wouldn't fade, a
            // gpui one would ask for frames).
            (
                if state == ui::CardState::Running {
                    div().size(px(ui::SPINNER_SIZE)).into_any_element()
                } else {
                    Self::card_status_face(n, state.key())
                },
                div().child(age).into_any_element(),
                if Self::can_mark_done(&r.status) {
                    Self::mark_done_face().into_any_element()
                } else {
                    div().into_any_element()
                },
            )
        };
        let body = h_flex()
            .relative()
            .debug_selector(move || format!("session-card-{n}"))
            .opacity(opacity)
            .w_full()
            .items_start()
            .px(px(11.0))
            .py(px(7.0))
            .gap(px(8.0))
            .rounded(px(9.0))
            .border_1()
            .border_color(transparent_black())
            // FEN-430: the pane's own color, so a card sliding to another
            // group covers what it passes (looks the same at rest, FEN-394).
            .bg(c("background"))
            // The status slot: as tall as the title's line, the mark centered.
            .child(
                h_flex()
                    .debug_selector(move || format!("session-card-mark-{n}"))
                    .flex_none()
                    .w(px(CARD_SLOT))
                    .h(px(CARD_TITLE_LINE))
                    .justify_center()
                    .child(mark),
            )
            .child(
                v_flex()
                    .flex_1()
                    .min_w_0()
                    .gap(px(2.0))
                    // FEN-318: the title leads, on one line. In review's
                    // Mark done (FEN-302) sits at its right, in the card's
                    // top-right corner (user trial, FEN-444); the title
                    // truncates before it. Otherwise the title runs to the
                    // card's right edge.
                    .child(
                        h_flex()
                            .h(px(CARD_TITLE_LINE))
                            .gap(px(if Self::can_mark_done(&r.status) { 8.0 } else { 0.0 }))
                            .child(
                                div()
                                    .debug_selector(move || format!("session-card-title-{n}"))
                                    .flex_1()
                                    .min_w_0()
                                    .line_height(px(CARD_TITLE_LINE))
                                    .truncate()
                                    .text_size(px(13.5))
                                    .font_weight(FontWeight::MEDIUM)
                                    .text_color(c("f_text"))
                                    .child(r.title.clone()),
                            )
                            .child(action),
                    )
                    // FEN-330: one line of what was asked, in the person's
                    // own words, so the card says what the thread is about.
                    // Same right edge as the title. FEN-545: a thread that
                    // needs you says what it is waiting on instead.
                    .when(!Self::card_line(r).is_empty(), |d| {
                        d.child(
                            div()
                                .debug_selector(move || format!("session-card-snippet-{n}"))
                                .min_w_0()
                                .truncate()
                                .text_size(px(12.0))
                                .text_color(c("f_muted"))
                                .child(Self::card_line(r).to_owned()),
                        )
                    })
                    // FEN-444: all the meta on one quiet line: the key and
                    // the agent's icon at the left, the age at the card's
                    // right edge, no separators (user: drop the dots, align
                    // the time to the right). No tags (FEN-326), no reply
                    // count.
                    .child(
                        h_flex()
                            .debug_selector(move || format!("session-card-meta-{n}"))
                            .h(px(CARD_META_LINE))
                            .gap(px(5.0))
                            .text_size(px(11.5))
                            .text_color(c("f_muted"))
                            .child(div().flex_none().child(format!("{}-{}", p.key, r.number)))
                            .when(!r.agent.is_empty(), |d| d.child(ui::agent_icon(&r.agent, 13.0)))
                            .when(r.votes > 0, |d| d.child(format!("+{}", r.votes)))
                            .child(div().flex_1())
                            .child(age),
                    ),
            );
        if !live {
            return body.into_any_element();
        }
        let open_project = p.id.clone();
        // FEN-677: a Tab stop; Enter or Space opens the thread. Its edge
        // (clear at rest) is the ring.
        let card = ui::key_stop(body.id(SharedString::from(format!("req-{n}"))), ui::tab_tier::PANE, false)
            .on_hover(cx.listener(move |this, hovered: &bool, _, cx| this.card_hover(n, *hovered, cx)))
            .child(self.summary.tracker(n))
            .hover(|s| s.bg(c("f_line")))
            .active(|s| s.bg(ui::press_bg()))
            .cursor_pointer()
            // FEN-316: a card opens its thread's session in the modal.
            .on_click(cx.listener(move |this, ev: &ClickEvent, window, cx| {
                let return_focus = ev.is_keyboard().then(|| this.opener_focus(window, cx)).flatten();
                this.open_thread_from(open_project.clone(), n, return_focus, window, cx);
            }));
        // FEN-5: right-click (or Control-click) a card to delete its request.
        self.context_row(card, context_menu::Target::Request { project: p.id.clone(), number: n }, cx)
            .into_any_element()
    }

    /// The Sessions card's second line: what a needs-you thread is waiting
    /// on (FEN-545), else what was asked (FEN-330).
    fn card_line(r: &Request) -> &str {
        if r.status == "you" && !r.waiting.is_empty() { &r.waiting } else { &r.snippet }
    }

    /// The hairline under a Sessions card that has another under it.
    fn card_hairline() -> AnyElement {
        div().mx(px(11.0)).h(px(ui::HAIRLINE)).bg(c("f_sep")).into_any_element()
    }

    /// A Sessions group's label and its count ("Running 9", FEN-422). While
    /// `roll` runs, the old number leaves upward (downward when the count
    /// fell) as the new one comes in from the other side, both fading
    /// (FEN-430). Only paint offsets and opacity move.
    pub(super) fn group_label(status: &str, count: usize, roll: Option<glide::Roll>, top: f32) -> Div {
        let header_key = format!("group-{status}");
        let (head_sel, count_sel) = (format!("side-{header_key}"), format!("side-{header_key}-count"));
        let number = div()
            .relative()
            .debug_selector(move || count_sel)
            .text_color(c("f_muted").opacity(0.6));
        let number = match roll {
            None => number.child(count.to_string()),
            Some(roll) => {
                // Up when the count rose, as an odometer.
                let dir = if count > roll.from { 1.0 } else { -1.0 };
                let travel = glide::ROLL_TRAVEL * dir;
                number
                    .child(
                        div()
                            .relative()
                            .top(px(travel * (1.0 - roll.progress)))
                            .opacity(roll.progress)
                            .child(count.to_string()),
                    )
                    .child(
                        div()
                            .absolute()
                            .left_0()
                            .top(px(-travel * roll.progress))
                            .opacity(1.0 - roll.progress)
                            .child(roll.from.to_string()),
                    )
            }
        };
        h_flex()
            .debug_selector(move || head_sel)
            .gap(px(6.0))
            .px(px(14.0))
            .pt(px(top))
            .pb(px(7.0))
            .text_size(px(12.0))
            .text_color(c("f_muted"))
            .child(t(match status {
                "you" => "needs_you",
                "review" => "review",
                "working" => "working",
                "failed" => "failed",
                "unknown" => "unknown",
                "routines" => "monitor_routines",
                "projects" => "projects",
                "other_sessions" => "rail_sessions",
                _ => "resolved",
            }))
            .child(number)
    }

    /// FEN-434: a card's status mark with nothing live in it (the spinner
    /// turning in place, not in the motion layer), for the copy that fades
    /// out or in when the status changes. `key` is a `ui::CardState` key.
    fn card_status_face(n: u64, key: &str) -> AnyElement {
        match ui::CardState::from_key(key) {
            ui::CardState::Running => ui::activity_spinner(SharedString::from(format!("card-spinner-swap-{n}"))),
            state => ui::card_state_mark(state).into_any_element(),
        }
    }

    // ---------- session ----------

    fn session(
        &mut self,
        address: &str,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> impl IntoElement {
        let s = self.sessions.iter().find(|s| s.address == address).cloned();
        let shown = self.shown_tab(address);
        let view = self.terminal(&shown, window, cx);
        // The terminal schedules output paints only while marked in this frame.
        if let Some(view) = &view {
            view.read(cx).mark_shown();
        }
        let cloud_failed = self.cloud_attach_failed.contains(&shown);
        let connecting_cloud = shown.starts_with("cloud:") && view.is_none() && !cloud_failed;
        if self.pending_focus.as_deref() == Some(&shown) {
            if let Some(view) = &view {
                view.read(cx).focus_target(cx).focus(window, cx);
                self.pending_focus = None;
            }
        }
        let request = s.as_ref().and_then(|s| self.session_request(s));
        // The request's status beside its button, as on its card and thread (THI-85).
        let request_status = s
            .as_ref()
            .and_then(|s| self.loaded_session_request(s))
            .map(|(_, r)| r.status.clone());
        v_flex()
            .flex_1()
            .min_w_0()
            .h_full()
            .bg(c("background"))
            .child(
                h_flex()
                    .id("tabs")
                    .h(px(TAB_ROW_HEIGHT))
                    .flex_none()
                    .px(px(10.0))
                    .gap(px(8.0))
                    .bg(c("f_bg"))
                    .sep_b()
                    .on_mouse_down(MouseButton::Left, ui::drag_titlebar)
                    .child(self.tab_strip(address, cx))
                    .child(div().flex_1())
                    .when_some(request_status, |d, status| {
                        d.child(
                            // FEN-434: a status change fades across.
                            swap::swap(
                                "session-request-status",
                                status.clone(),
                                ui::status_pill(&status)
                                    .debug_selector(|| "session-request-status".into()),
                                |status| ui::status_pill(status).into_any_element(),
                            )
                            .end()
                            .flex_none(),
                        )
                    })
                    // FEN-316: the thread's title leads to its project's
                    // channel, at what was said there about it.
                    .when_some(request, |d, (pid, n, title)| {
                        d.child(secondary_button("goto-request", title, false).on_click(
                            cx.listener(move |this, _, window, cx| {
                                this.go(Route::Project(pid.clone()), window, cx);
                                this.focus_channel_thread(n, cx);
                            }),
                        ))
                    }),
            )
            .child(
                div()
                    .flex_1()
                    .min_h_0()
                    .when(connecting_cloud, |d| {
                        d.flex().items_center().justify_center().child(
                            svg()
                                .path("programs/activity-spinner.svg")
                                .size(px(18.0))
                                .text_color(c("muted"))
                                .with_animation(
                                    "cloud-connecting",
                                    Animation::new(Duration::from_millis(900)).repeat(),
                                    |icon, delta| {
                                        icon.with_transformation(Transformation::rotate(
                                            percentage(delta),
                                        ))
                                    },
                                ),
                        )
                    })
                    .when(cloud_failed, |d| {
                        d.flex()
                            .items_center()
                            .justify_center()
                            .child(self.cloud_failure("retry-cloud-attach", shown.clone(), cx))
                    })
                    .when_some(view, |d, v| d.child(v)),
            )
    }
}

pub(crate) fn primary_button(id: &'static str, label: String) -> Stateful<Div> {
    div()
        .id(id)
        .h(px(25.0))
        .px(px(10.0))
        .rounded(px(7.0))
        .bg(c("f_text"))
        .text_color(c("f_card"))
        .text_size(px(12.0))
        .font_weight(FontWeight::MEDIUM)
        .flex()
        .items_center()
        // FEN-370: the filled button lightens on hover and more on press.
        .hover(|s| s.bg(c("f_text").opacity(0.9)))
        .active(|s| s.bg(c("f_text").opacity(0.8)))
        .child(label)
}

pub(crate) fn secondary_button(
    id: impl Into<ElementId>,
    label: impl Into<SharedString>,
    check: bool,
) -> Stateful<Div> {
    h_flex()
        .id(id)
        .on_mouse_down(MouseButton::Left, |_, _, cx| cx.stop_propagation())
        .h(px(25.0))
        .px(px(9.0))
        .gap(px(5.0))
        .rounded(px(7.0))
        .bg(c("f_card"))
        .border_1()
        .border_color(c("f_field"))
        .text_size(px(12.0))
        .font_weight(FontWeight::MEDIUM)
        .text_color(c("f_text"))
        .hover(|s| s.bg(ui::secondary_fill(1.0)))
        .active(|s| s.bg(ui::secondary_press()))
        .when(check, |d| d.child(ui::icon("check", 13.0, c("f_text"))))
        .child(label.into())
}

impl FennecWindow {
    /// gpui-kit inputs fall back to its own theme, not the app palette, so the
    /// caret and text would stay dark on a dark card. Re-applied each frame to
    /// follow theme switches.
    fn input_editor_style() -> InputEditorStyle {
        InputEditorStyle {
            foreground: c("f_text"),
            muted_foreground: c("f_muted"),
            selection: c("selection"),
            caret: c("f_text"),
            ..InputEditorStyle::default()
        }
    }

    fn sync_input_styles(&mut self, cx: &mut Context<Self>) {
        let style = Self::input_editor_style();
        self.sync_form_input_styles(&style, cx);
        self.search
            .update(cx, |s, _| s.set_editor_style(style.clone()));
        // FEN-294: the main channel's box too, or its caret stays black.
        self.main
            .input
            .update(cx, |s, _| s.set_editor_style(style.clone()));
        self.settings.sync_input_styles(&style, cx);
        if let Some(project) = &self.new_project {
            project.name.update(cx, |s, _| s.set_editor_style(style.clone()));
        }
        for input in &self.fenbase.inputs {
            input.update(cx, |s, _| s.set_editor_style(style.clone()));
        }
    }
}

impl Render for FennecWindow {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        // FEN-392: the root (`root.rs`) caches this view: it renders only
        // when the window was notified, not for a spinner's frame.
        let _render_time = crate::bench::timed(&crate::bench::WINDOW_US);
        crate::terminal::next_frame();
        motion_layer::begin_frame();
        self.retire_old_views(cx);
        self.sync_view_states(window);
        // FEN-424: every `.hover()` background fades in and out over Grok
        // Bot's 150 ms (gpui patch, `set_hover_fade`); Reduce motion
        // switches at once. Frames run only while a fade moves.
        // FENNEC_HOVER_FADE_MS (checks only) slows it, so a shot can catch
        // a fade halfway.
        static FADE: std::sync::OnceLock<Duration> = std::sync::OnceLock::new();
        let fade = *FADE.get_or_init(|| {
            std::env::var("FENNEC_HOVER_FADE_MS")
                .ok()
                .and_then(|ms| ms.parse().ok())
                .map_or(hover_fade::DURATION, Duration::from_millis)
        });
        gpui::set_hover_fade(if ui::reduce_motion() { Duration::ZERO } else { fade });
        // Spinners in the window's own tree (the session tab row) are
        // painted by the motion layer too.
        motion_layer::present(motion_layer::PaneId::Window);
        motion_layer::building(Some(motion_layer::PaneId::Window));
        // FEN-436: the pane's slide, a project's fade-in and the theme's
        // blend redraw the window only while they run. The theme applied
        // at launch (before this first draw) doesn't blend.
        crate::settings::arm_theme_fade();
        let screen_now = std::time::Instant::now();
        if screen_motion::running(screen_now) {
            window.request_animation_frame();
        }
        window.set_rem_size(px(crate::settings::ui_font_size()));
        self.sync_input_styles(cx);
        self.step_tabs(window, cx);
        let route = self.route.clone();
        self.note_place();
        self.note_looking(window);
        if let Some(Route::Project(id)) = &route {
            if self.main.project.as_ref() != Some(id) || self.main.polling.as_ref() != Some(id) {
                self.sync_main(id.clone(), window, cx);
            }
        }
        if !matches!(route, Some(Route::Project(_))) {
            computer::retain(&[]);
            // Hidden meanwhile: the list's cards are placed at once when it shows again.
            self.list_glide.borrow_mut().reset();
            self.list_ghosts.borrow_mut().clear();
        } else if self.channel_covered() {
            computer::hide_inline();
        }
        let main = match &route {
            Some(Route::AppSettings) => self.desktop_preferences_view(cx).into_any_element(),
            // FEN-298: the project's owner agent channel in the middle, its
            // Sessions on the right. FEN-316: a thread opens in the session
            // modal over them; there is no thread page. FEN-318: the right pane
            // (project details) can be closed, and reopened from the
            // channel's top right. The user had the project's label floating
            // over the channel removed: nothing covers the messages.
            Some(Route::Project(id)) => match self.projects.iter().find(|p| &p.id == id).cloned() {
                Some(_) => {
                // FEN-436: while the pane slides, the channel already has its
                // final width (an opening pane's place is kept by a spacer in
                // the channel's color) and the pane moves over it.
                let slide = screen_motion::side(screen_now);
                let list_width = self.list_width(window);
                h_flex()
                    .relative()
                    .flex_1()
                    .min_w_0()
                    .h_full()
                    .child(
                        div()
                            .relative()
                            .flex_1()
                            .min_w_0()
                            .h_full()
                            .flex()
                            .child(self.main_page(window, cx))
                            .when(self.side_hidden, |d| {
                                d.child(div().absolute().top(px(9.0)).right(px(12.0)).child(self.side_open_button(cx)))
                            }),
                    )
                    .when(!self.side_hidden && slide.is_none(), |d| {
                        let style = StyleRefinement::default()
                            .w(px(list_width))
                            .min_w_0()
                            .h_full()
                            .flex_none();
                        d.child(self.pane(motion_layer::PaneId::List, style, cx))
                    })
                    .when_some(slide, |d, slide| {
                        let out = slide.out(screen_now).unwrap_or(0.0);
                        let style = StyleRefinement::default().size_full();
                        d.when(slide.opening(), |d| {
                            d.child(div().w(px(list_width)).h_full().flex_none().bg(c("background")))
                        })
                        .child(
                            div()
                                .absolute()
                                .top_0()
                                .bottom_0()
                                .w(px(list_width))
                                .right(px(-list_width * out))
                                .child(self.pane(motion_layer::PaneId::List, style, cx)),
                        )
                    })
                    .into_any_element()
                }
                None => self.no_project(window, cx),
            },
            Some(Route::Session(a)) => {
                let a = a.clone();
                self.session(&a, window, cx).into_any_element()
            }
            Some(Route::Settings(id, tab)) => {
                match self.projects.iter().find(|p| &p.id == id).cloned() {
                    Some(p) => self
                        .project_settings(&p, *tab, window, cx)
                        .into_any_element(),
                    None => empty(),
                }
            }
            None => self.no_project(window, cx),
        };
        // FEN-392: menus and dialogs draw their spinners in place: the
        // motion layer is painted under them.
        motion_layer::building(None);
        let motion_layer = self.motion_layer(cx);
        let context_menu = self.context_menu_view(window, cx);
        let dialog = self.new_project_dialog(cx);
        self.restore_viewer_focus(window, cx);
        let image_viewer = self.image_viewer_view(window, cx);
        let session_modal = self.session_modal_view(window, cx);
        let archive = self.archive_dialog(cx);
        let developer = self.developer_dialog(cx);
        let leaving = self.leaving_views(window, cx);
        let root = h_flex()
            .relative()
            .track_focus(&self.focus)
            .key_context("FennecWindow")
            .size_full()
            .font_family(crate::settings::get().ui_font_family.clone())
            .text_size(px(13.0))
            .font_weight(FontWeight::NORMAL)
            .line_height(relative(1.45))
            .bg(c("f_card"))
            .text_color(c("f_text"))
            // Text views (thread messages) select through this window-wide layer;
            // without it nothing in the window can be selected (THI-169).
            .child(gpui_base::TextSelectionLayer)
            // Trackpad flicks keep gliding after the fingers lift (FEN-205).
            .child(crate::inertia::layer())
            .on_action(cx.listener(Self::on_shell_action))
            .on_mouse_down(MouseButton::Right, cx.listener(|this, e: &MouseDownEvent, window, cx| {
                this.open_text_context_menu(e.position, window, cx)
            }))
            // Captured first: a focused reply box would otherwise copy its own empty selection.
            // Any click clears the window selection, so a non-empty one is what was just selected.
            .capture_action(cx.listener(|_, _: &gpui_base::input::Copy, window, cx| copy_selected_text(window, cx)))
            // FEN-675: Esc in an empty search closes it; with text in it the
            // field clears itself first. Captured: the field takes Esc as an
            // action before any key-down listener hears it.
            .capture_action(cx.listener(|this, _: &gpui_base::input::Escape, window, cx| {
                let search = this.search.read(cx);
                if search.value().is_empty() && search.focus_handle(cx).is_focused(window) {
                    this.leave_search(window, cx);
                    cx.stop_propagation();
                }
            }))
            // FEN-677: Tab in a text field moves focus on, as from a
            // button; Fennec's fields have nothing to indent.
            .capture_action(cx.listener(|this, _: &gpui_base::input::IndentInline, window, cx| {
                this.step_focus(true, window, cx);
                cx.stop_propagation();
            }))
            .capture_action(cx.listener(|this, _: &gpui_base::input::OutdentInline, window, cx| {
                this.step_focus(false, window, cx);
                cx.stop_propagation();
            }))
            // FEN-677: ↑ / ↓ in search pick among its results.
            .capture_action(cx.listener(|this, _: &gpui_base::input::MoveUp, window, cx| {
                if this.search.read(cx).focus_handle(cx).is_focused(window) && this.move_search_pick(-1, cx) {
                    cx.stop_propagation();
                }
            }))
            .capture_action(cx.listener(|this, _: &gpui_base::input::MoveDown, window, cx| {
                if this.search.read(cx).focus_handle(cx).is_focused(window) && this.move_search_pick(1, cx) {
                    cx.stop_propagation();
                }
            }))
            .capture_action(cx.listener(|this,_:&gpui_base::input::Paste,window,cx|{
                if this.paste_request_image(window,cx){cx.stop_propagation();}
            }))
            .capture_action(cx.listener(|this,action:&ShellAction,window,cx|{
                if matches!(action.id(),"terminal.paste"|"terminal.paste_image")&&this.paste_request_image(window,cx){cx.stop_propagation();}
            }))
            .on_drag_move::<list_resize::ListDrag>(cx.listener(Self::drag_list))
            .on_drop(cx.listener(|this,_:&list_resize::ListDrag,window,cx|this.finish_list_resize(window,cx)))
            .on_drag_move::<rail_resize::RailResizeDrag>(cx.listener(Self::drag_rail))
            .on_drop(cx.listener(|this,_:&rail_resize::RailResizeDrag,window,cx|this.finish_rail_resize(window,cx)))
            // FEN-281: a project dragged off the rail goes back to its place.
            .on_drop(cx.listener(|this, _: &rail::ProjectDrag, _, cx| this.cancel_project_drag(cx)))
            // FEN-650: so does a model dragged off its list in Settings.
            .on_drop(cx.listener(|this, _: &model_order::ModelDrag, _, cx| this.cancel_model_drag(cx)))
            .capture_any_mouse_up(cx.listener(|this,event:&MouseUpEvent,window,cx| {
                if event.button==MouseButton::Left {this.finish_list_resize(window,cx);this.finish_rail_resize(window,cx);}
            }))
            .on_mouse_up_out(MouseButton::Left,cx.listener(|this,_,window,cx|{this.finish_list_resize(window,cx);this.finish_rail_resize(window,cx);}))
            // ⌘K (Ctrl-K elsewhere) goes to search; Esc there clears it.
            .on_key_down(cx.listener(|this, e: &KeyDownEvent, window, cx| {
                if this.image_viewer_key(&e.keystroke.key, cx) {
                    return;
                }
                if this.context_key(&e.keystroke.key, window, cx) {
                    return;
                }
                let k = &e.keystroke;
                if k.key == "escape" && cx.has_active_drag() {
                    this.cancel_list_resize(window,cx);
                    this.cancel_rail_resize(window,cx);
                    cx.stop_active_drag(window);
                    this.layout.hover = None;
                    cx.stop_propagation();
                    cx.notify();
                    return;
                }
                if this.prefix {
                    this.prefix = false;
                    match k.key.as_str() {
                        "s" => {
                            this.focus_search(window, cx);
                        }
                        "." => {
                            this.open_app_settings(window, cx);
                        }
                        _ => {}
                    }
                    if k.key != "s" {
                        if let Some(Route::Session(id)) = &this.route {
                            this.pending_focus = Some(this.shown_tab(id));
                        }
                    }
                    cx.stop_propagation();
                    cx.notify();
                    return;
                }
                if this.new_project.is_some() && k.key == "escape" {
                    this.close_new_project(window, cx);
                    return;
                }
                if this.developer.open && k.key == "escape" {
                    this.close_developer(window, cx);
                    cx.stop_propagation();
                    return;
                }
                // FEN-608: Esc closes a request's detail on its Overview; on
                // the Session tab Esc belongs to the terminal.
                if k.key == "escape"
                    && this.session_modal.as_ref().is_some_and(|m| m.tab == session_modal::ModalTab::Overview)
                {
                    this.close_session_modal(window, cx);
                    cx.stop_propagation();
                    return;
                }
                // FEN-675: Esc on Settings or a project's settings does what
                // their back arrow does, unless a text field there has the cursor.
                if k.key == "escape" && (this.escape_page(window, cx) || this.escape_stop(window, cx)) {
                    cx.stop_propagation();
                    return;
                }
                // FEN-677: Page Down, ↓ and Space scroll Settings.
                if this.scroll_settings_key(k, window, cx) {
                    cx.stop_propagation();
                    return;
                }
                if k.key == "k"
                    && (k.modifiers.platform
                        || (cfg!(not(target_os = "macos")) && k.modifiers.control))
                {
                    this.focus_search(window, cx);
                    cx.stop_propagation();
                }
            }))
            // FEN-318: three panes side by side (sidebar | channel | project
            // details), each with its own top controls; no title bar runs
            // across the window. The traffic lights sit in the sidebar's top row.
            .child(
                h_flex()
                    .flex_1()
                    .min_w_0()
                    .h_full()
                    .bg(c("f_bg"))
                    .child({
                        let style = StyleRefinement::default().w(px(self.rail_width(window))).h_full().flex_none();
                        self.pane(motion_layer::PaneId::Rail, style, cx)
                    })
            // FEN-308: the content is flush with the window, set off from the
            // sidebar by one hairline (FEN-125's Slack-style rounded, inset
            // panel is gone).
            .child(
                div()
                    .id("main-panel")
                    .debug_selector(|| "main-panel".into())
                    .relative()
                    .flex_1()
                    .min_w_0()
                    .h_full()
                    .flex()
                    .flex_col()
                    .bg(c("background"))
                    .overflow_hidden()
                    .when_some(self.login_admission.clone(), |panel, admission| {
                        let (title, body) = if admission == "account_access_blocked" {
                            (t("runta_admission_blocked_title"), t("runta_admission_blocked_body"))
                        } else {
                            (t("runta_admission_waiting_title"), t("runta_admission_waiting_body"))
                        };
                        panel.child(
                            div()
                                .id("runta-admission-notice")
                                .flex_none()
                                .p(px(16.0))
                                .border_b_1()
                                .border_color(c("f_line"))
                                .child(div().font_weight(FontWeight::SEMIBOLD).child(title))
                                .child(div().mt(px(8.0)).child(body)),
                        )
                    })
                    .child(div().flex_1().min_h_0().flex().child(main))
                    .when_some(self.notice.clone(), |d, text| {
                        d.child(
                            div()
                                .absolute()
                                .bottom(px(2.0))
                                .left(px(18.0))
                                .text_size(px(11.0))
                                .text_color(c("f_muted"))
                                .child(text),
                        )
                    }),
            ))
            // FEN-368: spinners and typing dots over the panes, under menus
            // and dialogs. FEN-392: drawn here only while one of those is
            // open; otherwise the root draws the layer (`root.rs`).
            .when(!motion_layer::at_root(), |d| d.child(motion_layer))
            // Under whatever is open now, over the rest.
            .children(leaving)
            .when_some(context_menu, |d, m| d.child(m))
            .when_some(dialog, |d, m| d.child(m))
            .when_some(session_modal, |d, m| d.child(m))
            .when_some(archive, |d, m| d.child(m))
            .when_some(developer, |d, m| d.child(m))
            .when_some(image_viewer, |d, m| d.child(m))
            .when(self.prefix, |d| {
                d.child(
                    div()
                        .absolute()
                        .top(px(50.0))
                        .left(px(270.0))
                        .p(px(16.0))
                        .rounded(px(9.0))
                        .bg(c("f_card"))
                        .border_1()
                        .border_color(c("f_line"))
                        .text_size(px(13.0))
                        .child(t("keyboard_prefix")),
                )
            });
        motion_layer::building(None);
        root
    }
}

/// The fixed gap below the right pane's tabs, shared by all four tabs. It is
/// part of `side_head`, not the scrolling list, so it stays visible on scroll.
const SIDE_LIST_TOP: f32 = 18.0;

/// FEN-444: a Sessions card's status slot (left of the title), the title's
/// line, which the slot's mark is centered on, and the meta line's height
/// (In review's 19 px Mark done fits it with no taller card).
const CARD_SLOT: f32 = 16.0;
const CARD_TITLE_LINE: f32 = 20.0;
const CARD_META_LINE: f32 = 19.0;
/// The Sessions group's inset around its cards (keeps their hover fill in place).
const CARD_INSET: f32 = 4.0;

/// FEN-430: an active thread list item as last rendered, drawn fading out once
/// it leaves the list.
pub(super) enum ListGhost {
    /// A card; `done` is the one-line "✓ Done" row (FEN-338).
    Card { request: Request, done: bool },
    /// A group's label and its count, with its original spacing above.
    Label { status: String, count: usize, top: f32 },
}

const TAB_ROW_HEIGHT: f32 = 46.0;

fn empty() -> AnyElement {
    div()
        .flex_1()
        .h_full()
        .bg(c("background"))
        .into_any_element()
}

/// The Mac shows its replica of the board. While the cloud is unreachable that
/// replica is frozen, so "Running" may be hours out of date (THI-55). A quiet
/// "Offline · 13m ago" in the header says so; FEN-75 replaced a full-width
/// explanatory banner that read as noise.
/// FEN-464: whether two project lists draw the same. `synced_at` moves
/// with every sync (~4 s) but is drawn only while a project is offline
/// (`offline_badge`); redrawing the whole window for it cost a frame every
/// few seconds.
fn same_shown(a: &[Project], b: &[Project]) -> bool {
    let online = |p: &Project| p.sync_status != "offline";
    a.len() == b.len()
        && a.iter().zip(b).all(|(x, y)| {
            x == y
                || online(x)
                    && online(y)
                    && Project { synced_at: String::new(), ..x.clone() } == Project { synced_at: String::new(), ..y.clone() }
        })
}

fn offline_badge(synced_at: &str, now: u64) -> impl IntoElement {
    let since = sessions::rfc3339_ms(synced_at);
    let text = if since == 0 || now.saturating_sub(since) < 60_000 {
        t("offline")
    } else {
        tf("offline_since", &[("age", &sessions::age(since, now))])
    };
    h_flex()
        .debug_selector(|| "offline-badge".into())
        .flex_none()
        .gap(px(6.0))
        .text_size(px(11.5))
        .text_color(c("f_muted"))
        .child(div().size(px(6.0)).rounded_full().bg(c("blocked")))
        .child(text)
}

/// ⌘C copies the text selected in the window's text views (thread messages);
/// with nothing selected there, the focused input handles it as before.
fn copy_selected_text(window: &mut Window, cx: &mut App) {
    let text = gpui_base::TextSelection::selected_text(window, cx);
    let text = text.trim();
    if !text.is_empty() {
        cx.write_to_clipboard(ClipboardItem::new_string(text.to_owned()));
        cx.stop_propagation();
    }
}
