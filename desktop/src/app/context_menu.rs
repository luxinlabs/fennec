//! Sidebar, tab, request card and selected-text context menus, using Herdr's compact menu metrics.
use super::*;
use crate::i18n::tf;

pub(super) fn message_content(source: &str) -> (String, Vec<String>) {
    use markdown::mdast::Node;
    fn visit(node: &Node, text: &mut String, links: &mut Vec<String>) {
        let url = match node {
            Node::Link(link) => Some(&link.url),
            Node::Image(image) => Some(&image.url),
            Node::Definition(definition) => Some(&definition.url),
            _ => None,
        };
        if let Some(url) = url {
            if !links.contains(url) { links.push(url.clone()); }
        }
        if let Some(children) = node.children() {
            for child in children { visit(child, text, links); }
        } else {
            match node {
                Node::Image(image) => text.push_str(&image.alt),
                Node::Break(_) => text.push('\n'),
                Node::Html(_) => {},
                _ => text.push_str(&node.to_string()),
            }
        }
        if matches!(node, Node::Paragraph(_) | Node::Heading(_) | Node::Code(_) | Node::ListItem(_) | Node::TableRow(_)) && !text.ends_with('\n') {
            text.push('\n');
        }
        if matches!(node, Node::TableCell(_)) { text.push('\t'); }
    }
    let Ok(root) = markdown::to_mdast(source, &markdown::ParseOptions::gfm()) else { return (source.to_owned(), Vec::new()); };
    let mut text = String::new();
    let mut links = Vec::new();
    visit(&root, &mut text, &mut links);
    (text.trim_end().to_owned(), links)
}

#[cfg(test)]
mod message_content_tests {
    #[test]
    fn copy_preserves_plain_blocks_and_extracts_links() {
        let (text, links) = super::message_content("## Heading\n\n**Bold** and `code`\n\n- [Read](https://example.com)\n- Second\n\n```rs\nlet value = 1;\n```");
        assert_eq!(text, "Heading\nBold and code\nRead\nSecond\nlet value = 1;");
        assert_eq!(links, ["https://example.com"]);
    }
}

/// FEN-749: the Sessions + menu's "Local Terminal", a shell on this Mac.
pub(super) const LOCAL_SHELL: &str = "local-shell";

#[derive(Clone)]
pub(super) enum Target {
    Project(String),
    Terminal { session: String, tab: String },
    /// A request card in a project's request list (FEN-5).
    Request { project: String, number: u64 },
    /// Right-click with text selected in a thread (THI-169).
    Text(String),
    /// FEN-366: a channel message (right-click, or its tray's "…").
    Message { id: u64, text: String },
    /// FEN-749: a sidebar Other Sessions row (a cloud session outside every
    /// project), by its address.
    OtherSession(String),
    /// FEN-749: the sidebar Sessions group's +: a Terminal or one of
    /// these agents, started on the cloud computer.
    NewSession(Vec<String>),
    /// FEN-491: Settings' Agent button: the agents to pick from.
    Agents { project: String, current: String, agents: Vec<String> },
    /// FEN-1322: a Monitors tab row (its "…", or a right-click).
    Monitor { project: String, name: String, title: String },
}
#[derive(Clone)]
enum Action {
    ArchiveProject(String),
    UnarchiveProject(String),
    DeleteRequest(String, u64),
    RenameProject(String),
    ProjectSettings(String),
    OpenTerminal(String, String),
    NewTab(String),
    CopyDirectory(String),
    CloseTab(String),
    SplitTab(String),
    CopyText(String),
    CopyImage(String),
    /// FEN-366: quote-reply to a channel message.
    Reply(u64),
    /// FEN-491: the project's single agent, picked in Settings.
    ProjectAgent(String, String),
    /// FEN-749: starts this agent ("shell": a Terminal) on the cloud
    /// computer and opens it.
    StartSession(String),
    /// FEN-749: ends a cloud session outside every project.
    StopSession(String),
    /// FEN-1322: deletes a monitor (project, name, title), after asking.
    DeleteMonitor(String, String, String),
}
impl Action {
    fn destructive(&self) -> bool {
        matches!(self, Action::DeleteRequest(..) | Action::StopSession(_) | Action::DeleteMonitor(..))
    }
    /// Closing, archiving and deleting sit below a divider, apart from the other items.
    fn separated(&self) -> bool {
        matches!(self, Action::CloseTab(_) | Action::ArchiveProject(_)) || self.destructive()
    }
}
struct Item {
    label: &'static str,
    icon: &'static str,
    action: Action,
}
pub(super) struct ContextMenu {
    position: Point<Pixels>,
    items: Vec<Item>,
    selected: Option<usize>,
    /// Keys this opening's entrance (FEN-372), so a menu opened over
    /// another one comes in afresh.
    opened: u64,
    /// FEN-366: the channel message it is for (keeps the message's tray shown).
    message: Option<u64>,
    /// FEN-366: uses Grok Bot's rounder, roomier message menu style.
    message_style: bool,
}

/// A fresh key per menu opened.
fn next_menu_key() -> u64 {
    use std::sync::atomic::{AtomicU64, Ordering};
    static OPENED: AtomicU64 = AtomicU64::new(0);
    OPENED.fetch_add(1, Ordering::Relaxed) + 1
}


impl FennecWindow {
    fn copy_message_image(&mut self, id: String, cx: &mut Context<Self>) {
        let Some(scope) = self.board_scope.clone() else { return; };
        self._tasks.push(cx.spawn(async move |this, cx| {
            let result = cx.background_spawn(async move {
                scope.run(|| -> anyhow::Result<Image> {
                    let value = board::control_call("board.attachment.url", serde_json::json!({"id": id}))?;
                    let path = value["url"].as_str().and_then(super::request_attachments::file_url_path)
                        .ok_or_else(|| anyhow::anyhow!("attachment has no local file"))?;
                    let bytes = std::fs::read(path)?;
                    let format = match image::guess_format(&bytes)? {
                        image::ImageFormat::Png => ImageFormat::Png,
                        image::ImageFormat::Jpeg => ImageFormat::Jpeg,
                        image::ImageFormat::Gif => ImageFormat::Gif,
                        image::ImageFormat::WebP => ImageFormat::Webp,
                        image::ImageFormat::Tiff => ImageFormat::Tiff,
                        image::ImageFormat::Bmp => ImageFormat::Bmp,
                        _ => anyhow::bail!("unsupported clipboard image"),
                    };
                    Ok(Image::from_bytes(format, bytes))
                })
            }).await;
            let _ = this.update(cx, |this, cx| match result {
                Ok(image) => cx.write_to_clipboard(ClipboardItem::new_image(&image)),
                Err(_) => this.say(t("attachment_not_ready").to_string(), cx),
            });
        }));
    }

    pub(super) fn context_row(
        &self,
        row: Stateful<Div>,
        target: Target,
        cx: &Context<Self>,
    ) -> Stateful<Div> {
        let control_target = target.clone();
        row.on_mouse_down(
            MouseButton::Right,
            cx.listener(move |this, event: &MouseDownEvent, window, cx| {
                cx.stop_propagation();
                this.open_context_menu(target.clone(), event.position, window, cx);
            }),
        )
        .on_mouse_down(
            MouseButton::Left,
            cx.listener(move |this, event: &MouseDownEvent, window, cx| {
                if event.modifiers.control {
                    cx.stop_propagation();
                    this.open_context_menu(control_target.clone(), event.position, window, cx);
                }
            }),
        )
    }

    /// Right-click anywhere else: offers Copy when text views have a selection. The text is
    /// read now, because the left click on the menu item clears the window selection.
    pub(super) fn open_text_context_menu(
        &mut self,
        position: Point<Pixels>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let text = gpui_base::TextSelection::selected_text(window, cx);
        let text = text.trim();
        if !text.is_empty() {
            self.open_context_menu(Target::Text(text.to_owned()), position, window, cx);
        }
    }

    /// FEN-366: the channel message whose menu is open.
    #[cfg(test)]
    pub(super) fn context_menu_labels(&self) -> Vec<&'static str> {
        self.context_menu
            .as_ref()
            .map(|m| m.items.iter().map(|i| i.label).collect())
            .unwrap_or_default()
    }

    pub(super) fn message_menu_open(&self) -> Option<u64> {
        self.context_menu.as_ref().and_then(|m| m.message)
    }

    /// FEN-366: a channel message's menu, at `position`.
    pub(super) fn open_message_menu(
        &mut self,
        id: u64,
        text: String,
        position: Point<Pixels>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.open_context_menu(Target::Message { id, text }, position, window, cx);
    }

    /// FEN-366: what a right-click on a channel message does.
    pub(super) fn message_menu_handler(
        &self,
        id: u64,
        text: &str,
        cx: &Context<Self>,
    ) -> Box<dyn Fn(&MouseDownEvent, &mut Window, &mut App)> {
        let text = text.to_owned();
        Box::new(cx.listener(move |this, event: &MouseDownEvent, window, cx| {
            if event.button != MouseButton::Right && !(event.button == MouseButton::Left && event.modifiers.control) {
                return;
            }
            cx.stop_propagation();
            this.open_message_menu(id, text.clone(), event.position, window, cx);
        }))
    }

    pub(super) fn open_context_menu(
        &mut self,
        target: Target,
        position: Point<Pixels>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let message = match &target {
            Target::Message { id, .. } => Some(*id),
            _ => None,
        };
        let message_style = matches!(target, Target::Message { .. });
        let selected = match &target {
            Target::Agents { current, agents, .. } => agents.iter().position(|a| a == current),
            _ => None,
        };
        let items = match target {
            Target::Agents { project, agents, .. } => agents
                .into_iter()
                .map(|a| Item { label: "", icon: "", action: Action::ProjectAgent(project.clone(), a) })
                .collect(),
            Target::Message { id, text } => {
                let (plain, links) = message_content(&text);
                let selection = gpui_base::TextSelection::selected_text(window, cx);
                let mut items = vec![
                    Item { label: "main_quote_reply", icon: "reply", action: Action::Reply(id) },
                    Item { label: "context_copy_text", icon: "copy", action: Action::CopyText(if selection.is_empty() { plain } else { selection }) },
                ];
                for link in links {
                    items.push(Item { label: "context_copy_link", icon: "copy", action: Action::CopyText(link) });
                }
                if let Some(message) = self.main.channel.messages.iter().find(|message| message.id == id) {
                    for image in message.attachments.iter().filter(|image| image.is_image()) {
                        items.push(Item { label: "context_copy_image", icon: "copy", action: Action::CopyImage(image.id.clone()) });
                    }
                }
                items
            },
            Target::Request { project, number } => vec![Item {
                label: "delete_request",
                icon: "trash",
                action: Action::DeleteRequest(project, number),
            }],
            Target::Monitor { project, name, title } => vec![Item {
                label: "monitor_delete",
                icon: "trash",
                action: Action::DeleteMonitor(project, name, title),
            }],
            Target::Text(text) => vec![Item {
                label: "context_copy",
                icon: "copy",
                action: Action::CopyText(text),
            }],
            Target::Project(id) => {
                if self.is_project_archived(&id) {
                    vec![Item {
                        label: "unarchive_project",
                        icon: "archive",
                        action: Action::UnarchiveProject(id),
                    }]
                } else {
                    vec![
                        Item {
                            label: "context_rename",
                            icon: "context-rename",
                            action: Action::RenameProject(id.clone()),
                        },
                        Item {
                            label: "project_settings",
                            icon: "gear",
                            action: Action::ProjectSettings(id.clone()),
                        },
                    ]
                    .into_iter()
                    // FEN-231 / FEN-619: Fennec always keeps at least one active
                    // project; the board refuses archiving the last one.
                    .chain((self.visible_projects().len() > 1).then_some(Item {
                        label: "archive_project",
                        icon: "archive",
                        action: Action::ArchiveProject(id),
                    }))
                    .collect()
                }
            }
            // FEN-749 (#2973): a terminal on this Mac, one on the Fennec
            // cloud computer, then the agents. FEN-1363: Fenbase has no raw
            // cloud shell harness, so omit "shell" while a Fenbase context is
            // explicitly selected.
            Target::NewSession(agents) => {
                let mut heads = vec![LOCAL_SHELL.to_owned()];
                if self.fenbase_active_context().is_none() {
                    heads.push("shell".to_owned());
                }
                heads
                    .into_iter()
                    .chain(agents)
                    .map(|a| Item {
                        label: if a == LOCAL_SHELL { "rail_local_terminal" } else { "rail_cloud_terminal" },
                        icon: "term",
                        action: Action::StartSession(a),
                    })
                    .collect()
            }
            Target::OtherSession(address) => vec![
                Item {
                    label: "context_open_terminal",
                    icon: "term",
                    action: Action::OpenTerminal(address.clone(), address.clone()),
                },
                Item {
                    label: "context_stop_session",
                    icon: "stop",
                    action: Action::StopSession(address),
                },
            ],
            Target::Terminal { session, tab } => {
                let mut items = vec![Item {
                    label: "context_open_terminal",
                    icon: "term",
                    action: Action::OpenTerminal(session.clone(), tab.clone()),
                }];
                if crate::core_bin::local().is_some() || crate::preview::active() {
                    items.push(Item {
                        label: "context_new_tab",
                        icon: "plus",
                        action: Action::NewTab(session.clone()),
                    });
                }
                let address = tab.strip_prefix("local:").unwrap_or(&tab);
                if self.group_tabs(&session).len()>1 {
                    items.push(Item{label:"tabs_split",icon:"layers",action:Action::SplitTab(tab.clone())});
                }
                let directory = self
                    .directories
                    .get(address)
                    .cloned()
                    .or_else(|| {
                        self.sessions
                            .iter()
                            .find(|s| s.address == address)
                            .map(|s| s.directory.clone())
                    })
                    .unwrap_or_default();
                if !directory.is_empty() {
                    items.push(Item {
                        label: "context_copy_directory",
                        icon: "link",
                        action: Action::CopyDirectory(directory),
                    });
                }
                items.push(Item {
                    label: "close_tab",
                    icon: "close",
                    action: Action::CloseTab(tab),
                });
                items
            }
        };
        self.pending_focus = None;
        // A menu still open fades out while this one comes in.
        if let Some(old) = self.context_menu.take() {
            self.leave(super::leaving::Ghost::Menu(old), cx);
        }
        self.context_menu = Some(ContextMenu {
            position,
            items,
            selected,
            opened: next_menu_key(),
            message,
            message_style,
        });
        self.focus.focus(window, cx);
        cx.notify();
    }

    /// FEN-749: whether the sidebar Sessions +'s menu is open (its button
    /// stays lit meanwhile).
    pub(super) fn context_menu_for_new_session(&self) -> bool {
        self.context_menu.as_ref().is_some_and(|m| m.items.first().is_some_and(|i| matches!(&i.action, Action::StartSession(a) if a == LOCAL_SHELL)))
    }

    /// FEN-749: the Sessions +: Terminal and the agents Settings › Agents
    /// lists (`/v1/agents`), read again each time; until the first read
    /// answers, every agent Fennec runs.
    pub(super) fn open_new_session_menu(&mut self, position: Point<Pixels>, window: &mut Window, cx: &mut Context<Self>) {
        let fenbase_context = self.fenbase_active_context().map(str::to_owned);
        if fenbase_context.is_none() {
            crate::telemetry::record("onboarding_action", serde_json::json!({"step":"session_create","action":"click"}));
            crate::telemetry::record("onboarding_action", serde_json::json!({"step":"session_harness","action":"shown"}));
        }
        let default_agents = || {
            ["claude", "agy", "codex", "kimi", "zcode", "opencode", "cursor", "grok", "pi"].map(str::to_owned).to_vec()
        };
        let agents = if fenbase_context.is_some() {
            self.fenbase.agents.clone().unwrap_or_else(default_agents)
        } else {
            self.rail_agents.clone().unwrap_or_else(default_agents)
        };
        self.open_context_menu(Target::NewSession(agents), position, window, cx);
        if let Some(context) = fenbase_context {
            self._tasks.push(cx.spawn(async move |this, cx| {
                let read = cx.background_spawn(async move { board::fenbase_agents() }).await;
                let _ = this.update(cx, |this, _| {
                    if this.fenbase_active_context() != Some(context.as_str()) {
                        return;
                    }
                    if let Some(agents) = read.ok().filter(|a| !a.is_empty()) {
                        this.fenbase.agents = Some(agents);
                    }
                });
            }));
            return;
        }
        let Some(scope) = self.board_scope.clone() else { return };
        self._tasks.push(cx.spawn(async move |this, cx| {
            let read = cx.background_spawn(async move { scope.run(board::ready_agents) }).await;
            let _ = this.update(cx, |this, _| {
                if let Some(agents) = read.ok().filter(|a| !a.is_empty()) {
                    this.rail_agents = Some(agents);
                }
            });
        }));
    }

    /// FEN-749: starts `agent` ("shell": a login shell) on the cloud
    /// computer, outside every project, and opens its terminal once the
    /// listing shows it (`starting`, as New session did).
    fn start_cloud_session(&mut self, agent: String, window: &mut Window, cx: &mut Context<Self>) {
        if crate::preview::active() {
            return;
        }
        let fenbase_context = self.fenbase_active_context().map(str::to_owned);
        if fenbase_context.is_none() && agent != "shell" {
            crate::telemetry::record("onboarding_action", serde_json::json!({"step":"session_harness","action":"submit","agent":agent}));
        }
        let origin = self.route.clone();
        self.starting = Some(String::new());
        crate::app::startup_cache::session_clicked(&agent);
        cx.notify();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let request_context = fenbase_context.clone();
            let started = cx
                .background_spawn(async move {
                    match request_context {
                        Some(context) => board::start_fenbase_session(&agent, &context),
                        None => board::start_session(&agent),
                    }
                })
                .await;
            crate::app::startup_cache::session_started(started.as_ref().ok().map(String::as_str));
            let _ = this.update_in(cx, |this, window, cx| {
                if this.fenbase_active_context() != fenbase_context.as_deref() {
                    return;
                }
                match started {
                    Ok(name) => {
                        this.starting = (this.route == origin).then_some(name);
                        this.terminals_changed(window, cx);
                    }
                    Err(e) => {
                        this.starting = None;
                        this.say(format!("{e:#}"), cx);
                    }
                }
            });
        }));
    }

    /// FEN-491: Settings' Agent button opens the agents to pick from, the
    /// current one marked, under the pointer.
    pub(crate) fn open_agent_menu(
        &mut self,
        project: String,
        current: String,
        agents: Vec<String>,
        position: Point<Pixels>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.open_context_menu(Target::Agents { project, current, agents }, position, window, cx);
    }

    fn dismiss_context_menu(&mut self, restore_focus: bool, cx: &mut Context<Self>) {
        if self.context_menu_for_new_session() {
            crate::telemetry::record("onboarding_action", serde_json::json!({"step":"session_harness","action":"close"}));
        }
        // FEN-372: it fades out over 100 ms.
        if let Some(menu) = self.context_menu.take() {
            self.leave(super::leaving::Ghost::Menu(menu), cx);
        }
        if restore_focus {
            if let Some(Route::Session(id)) = &self.route {
                self.pending_focus = Some(self.shown_tab(id));
            }
        }
        cx.notify();
    }

    fn choose_context_item(&mut self, index: usize, window: &mut Window, cx: &mut Context<Self>) {
        let action = self
            .context_menu
            .as_ref()
            .and_then(|menu| menu.items.get(index))
            .map(|item| item.action.clone());
        if let Some(Action::StartSession(agent)) = &action {
            if agent != "shell" && agent != LOCAL_SHELL {
                crate::telemetry::record("onboarding_action", serde_json::json!({"step":"session_harness","action":"click","agent":agent}));
            }
        }
        self.dismiss_context_menu(true, cx);
        match action {
            Some(Action::ArchiveProject(id)) => self.set_project_archived(id, true, window, cx),
            Some(Action::UnarchiveProject(id)) => self.set_project_archived(id, false, window, cx),
            Some(Action::DeleteRequest(project, number)) => {
                self.delete_request(project, number, window, cx)
            }
            Some(Action::DeleteMonitor(project, name, title)) => {
                self.delete_monitor(project, name, title, window, cx)
            }
            Some(Action::RenameProject(id)) => {
                self.go(
                    Route::Settings(id, crate::project_settings::Tab::General),
                    window,
                    cx,
                );
                self.focus_project_name(window, cx);
            }
            Some(Action::ProjectSettings(id)) => self.go(
                Route::Settings(id, crate::project_settings::Tab::General),
                window,
                cx,
            ),
            Some(Action::OpenTerminal(session, tab)) => {
                self.set_shown_tab(session.clone(), tab, cx);
                self.go(Route::Session(session), window, cx);
            }
            Some(Action::NewTab(id)) => {
                if let Some(session) = self.sessions.iter().find(|s| s.address == id).cloned() {
                    self.go(Route::Session(id), window, cx);
                    self.new_shell(session, window, cx);
                }
            }
            Some(Action::CopyDirectory(path) | Action::CopyText(path)) => {
                cx.write_to_clipboard(ClipboardItem::new_string(path))
            }
            Some(Action::CopyImage(id)) => self.copy_message_image(id, cx),
            Some(Action::CloseTab(key)) if !crate::preview::active() => {
                self.close_tab_key(key, window, cx)
            }
            Some(Action::StartSession(agent)) if agent == LOCAL_SHELL => {
                self.start_session_selection(String::new(), true, window, cx)
            }
            Some(Action::StartSession(agent)) => self.start_cloud_session(agent, window, cx),
            // A cloud session: the listing drops the row at once and the
            // cloud stops it; a local terminal is killed (as Close tab).
            Some(Action::StopSession(key)) if !crate::preview::active() => {
                self.close_tab_key(key, window, cx)
            }
            Some(Action::Reply(id)) => self.start_reply(id, window, cx),
            Some(Action::ProjectAgent(project, agent)) => {
                if self.settings.project == project {
                    self.patch_project(serde_json::json!({"dispatch": "single", "agent": agent}), window, cx);
                }
            }
            Some(Action::SplitTab(key)) => {
                let drag=self.drag_tab(&key);
                self.move_tab(&drag,String::new(),String::new(),cx);
            }
            _ => {}
        }
    }

    pub(super) fn set_project_archived(
        &mut self,
        id: String,
        archived: bool,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if archived && self.visible_projects().len() <= 1 {
            return;
        }
        let Some(pos) = self.projects.iter().position(|p| p.id == id) else {
            return;
        };
        if self.projects[pos].archived == archived {
            return;
        }
        self.projects[pos].archived = archived;
        if archived
            && matches!(&self.route, Some(Route::Project(p) | Route::Settings(p, _)) if p == &id)
        {
            self.settings = Default::default();
            if let Some(home) = self.home_route() {
                self.go(home, window, cx);
            } else {
                self.route = None;
            }
        }
        if !archived && self.archived_projects().is_empty() {
            self.archived_projects_open = false;
        }
        cx.notify();
        if crate::preview::active() {
            return;
        }
        let Some(scope) = self.board_scope.clone() else { return; };
        let worker_scope = scope.clone();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let target_id = id.clone();
            let result = cx.background_spawn(async move {
                worker_scope.run(|| {
                    let body = serde_json::json!({ "archived": archived });
                    board::call("PATCH", &format!("/v1/projects/{target_id}"), Some(body))
                })
            }).await;
            let _ = this.update_in(cx, |this, window, cx| {
                if this.board_scope.as_ref() != Some(&scope) {
                    return;
                }
                match result {
                    Ok(_) => {
                        this.refresh_now(window, cx);
                    }
                    Err(_) => {
                        if let Some(p) = this.projects.iter_mut().find(|p| p.id == id) {
                            p.archived = !archived;
                        }
                        let msg = if archived { "archive_project_failed" } else { "unarchive_project_failed" };
                        this.say(t(msg), cx);
                        cx.notify();
                    }
                }
            });
        }));
    }

    /// FEN-5: deletes a request from its card's context menu, after asking.
    fn delete_request(&mut self, project: String, number: u64, window: &mut Window, cx: &mut Context<Self>) {
        if crate::preview::active() {
            return;
        }
        let Some(entry) = self.projects.iter().find(|p| p.id == project) else {
            return;
        };
        let reference = format!("{}-{number}", entry.key);
        let request_title = self
            .requests
            .get(&project)
            .and_then(|list| list.iter().find(|r| r.number == number))
            .map(|r| r.title.clone())
            .unwrap_or_else(|| reference.clone());
        let title = tf("delete_request_title", &[("reference", &reference)]);
        let detail = tf("delete_request_detail", &[("title", &request_title)]);
        let answer = window.prompt(
            PromptLevel::Warning,
            &title,
            Some(&detail),
            &[t("cancel").as_str(), t("delete_request").as_str()],
            cx,
        );
        let Some(scope) = self.board_scope.clone() else { return; };
        let worker_scope = scope.clone();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            if answer.await.ok() != Some(1) { return; }
            let deleted = project.clone();
            let result = cx.background_spawn(async move { worker_scope.run(|| {
                board::delete_request(&deleted, number)
            }) }).await;
            let _ = this.update_in(cx, |this, window, cx| { if this.board_scope.as_ref() != Some(&scope) { return; } match result {
                Ok(_) => {
                    if let Some(list) = this.requests.get_mut(&project) {
                        list.retain(|r| r.number != number);
                    }
                    this.refresh_now(window, cx);
                    cx.notify();
                }
                Err(_) => this.say(t("delete_request_failed"), cx),
            } });
        }));
    }

    pub(super) fn context_key(
        &mut self,
        key: &str,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> bool {
        let Some(menu) = &mut self.context_menu else {
            return false;
        };
        let count = menu.items.len();
        match key {
            "down" => menu.selected = Some(menu.selected.map_or(0, |i| (i + 1) % count)),
            "up" => {
                menu.selected = Some(menu.selected.map_or(count - 1, |i| (i + count - 1) % count))
            }
            "enter" => {
                let selected = menu.selected.unwrap_or(0);
                self.choose_context_item(selected, window, cx);
            }
            "escape" => self.dismiss_context_menu(true, cx),
            _ => {}
        }
        cx.stop_propagation();
        cx.notify();
        true
    }

    pub(super) fn context_menu_view(
        &self,
        window: &Window,
        cx: &Context<Self>,
    ) -> Option<AnyElement> {
        super::computer::occlude_menu(None, window);
        let menu = self.context_menu.as_ref()?;
        Some(self.context_menu_element(menu, true, window, cx))
    }

    /// `menu` drawn where it was opened. A `live` one comes in (opacity
    /// 0→1, rising 4 px, 200 ms ease-sharp, FEN-372) and takes clicks; one
    /// that is leaving is only drawn.
    pub(super) fn context_menu_element(
        &self,
        menu: &ContextMenu,
        live: bool,
        window: &Window,
        cx: &Context<Self>,
    ) -> AnyElement {
        if menu.message_style {
            return self.message_menu_element(menu, live, window, cx);
        }
        let height = px(12.0
            + menu.items.len() as f32 * 31.0
            + if menu
                .items
                .iter()
                .skip(1)
                .any(|i| i.action.separated())
            {
                9.0
            } else {
                0.0
            });
        let viewport = window.viewport_size();
        let position = point(
            menu.position
                .x
                .min((viewport.width - px(238.0)).max(px(8.0))),
            menu.position
                .y
                .min((viewport.height - height - px(8.0)).max(px(8.0))),
        );
        let element = v_flex()
                .id("sidebar-context-menu")
                .absolute()
                .left(position.x)
                .top(position.y)
                .w(px(230.0))
                .p(px(5.0))
                .rounded(px(9.0))
                .bg(c("popover"))
                .border_1()
                .border_color(c("border"))
                .child(canvas(|_, _, _| {}, |bounds, _, window, _| super::computer::occlude_menu(Some(bounds), window)).absolute().inset_0())
                .when(live, |d| {
                    d.occlude()
                        .on_mouse_down_out(
                            cx.listener(|this, _, _, cx| this.dismiss_context_menu(false, cx)),
                        )
                })
                .children(menu.items.iter().enumerate().map(|(index, item)| {
                    v_flex()
                        .when(
                            index > 0 && item.action.separated(),
                            |d| d.child(div().mx(px(7.0)).my(px(4.0)).h(px(ui::HAIRLINE)).bg(c("f_sep"))),
                        )
                        .child(
                            h_flex()
                                .id(SharedString::from(format!("context-item-{index}")))
                                .h(px(31.0))
                                .px(px(8.0))
                                .gap(px(9.0))
                                .rounded(px(7.0))
                                .text_size(px(12.8))
                                .font_weight(FontWeight::MEDIUM)
                                .text_color(c(if item.action.destructive() {
                                    "blocked"
                                } else {
                                    "foreground"
                                }))
                                .when(menu.selected == Some(index), |d| d.bg(c("selected")))
                                .when(live, |d| {
                                    d.hover(|s| s.bg(c("hover")))
                                        .active(|s| s.bg(c("selected")))
                                        .on_mouse_down(
                                            MouseButton::Left,
                                            cx.listener(move |this, _, window, cx| {
                                                cx.stop_propagation();
                                                this.choose_context_item(index, window, cx);
                                            }),
                                        )
                                })
                                .map(|d| match &item.action {
                                    // FEN-491: an agent shows its own icon and name.
                                    Action::ProjectAgent(_, agent) => d
                                        .child(ui::agent_icon(agent, 14.0))
                                        .child(crate::sessions::agent_name(agent).to_string()),
                                    // FEN-749: agents in their own colors; Terminal, the term glyph.
                                    Action::StartSession(agent) if agent != "shell" && agent != LOCAL_SHELL => d
                                        .child(ui::agent_icon(agent, 14.0))
                                        .child(crate::sessions::agent_name(agent).to_string()),
                                    _ => d
                                        .child(ui::icon(
                                            item.icon,
                                            14.0,
                                            c(if item.action.destructive() { "blocked" } else { "muted" }),
                                        ))
                                        .child(t(item.label)),
                                }),
                        )
                }));
        if !live {
            return element.into_any_element();
        }
        super::motion::enter(
            ElementId::NamedInteger("context-menu-in".into(), menu.opened),
            super::motion::POPOVER,
            element,
            move |menu, dy| menu.top(position.y + dy),
        )
    }

    /// FEN-366: a channel message's menu, Grok Bot's (`--sand-menu-*`):
    /// 16 px corners, 6 px inside, 32 px rows with 10 px corners, 14 px text,
    /// 16 px icons in the secondary color. It comes and goes like every
    /// menu (FEN-372's `motion::POPOVER` and the leaving fade).
    fn message_menu_element(&self, menu: &ContextMenu, live: bool, window: &Window, cx: &Context<Self>) -> AnyElement {
        const WIDTH: f32 = 200.0;
        const ROW: f32 = 32.0;
        let height = px(12.0 + menu.items.len() as f32 * ROW);
        let viewport = window.viewport_size();
        let position = point(
            menu.position.x.min((viewport.width - px(WIDTH + 8.0)).max(px(8.0))),
            menu.position.y.min((viewport.height - height - px(8.0)).max(px(8.0))),
        );
        let element = v_flex()
            .id("message-context-menu")
            .debug_selector(|| "message-context-menu".into())
            .absolute()
            .left(position.x)
            .top(position.y)
            .w(px(WIDTH))
            .p(px(6.0))
            .rounded(px(16.0))
            .bg(c("popover"))
            .border_1()
            .border_color(c("f_text").opacity(0.08))
            .shadow_lg()
            .child(canvas(|_, _, _| {}, |bounds, _, window, _| super::computer::occlude_menu(Some(bounds), window)).absolute().inset_0())
            .when(live, |d| {
                d.occlude()
                    .on_mouse_down_out(cx.listener(|this, _, _, cx| this.dismiss_context_menu(false, cx)))
            })
            .children(menu.items.iter().enumerate().map(|(index, item)| {
                h_flex()
                    .id(SharedString::from(format!("context-item-{index}")))
                    .debug_selector(move || format!("message-menu-item-{index}"))
                    .h(px(ROW))
                    .px(px(8.0))
                    .gap(px(8.0))
                    .rounded(px(10.0))
                    .text_size(px(14.0))
                    .line_height(px(20.0))
                    .text_color(c("f_text"))
                    .when(menu.selected == Some(index), |d| d.bg(c("f_text").opacity(0.06)))
                    .when(live, |d| {
                        d.hover(|s| s.bg(c("f_text").opacity(0.06)))
                            .active(|s| s.bg(c("f_text").opacity(0.10)))
                            .on_mouse_down(
                                MouseButton::Left,
                                cx.listener(move |this, _, window, cx| {
                                    cx.stop_propagation();
                                    this.choose_context_item(index, window, cx);
                                }),
                            )
                    })
                    .child(ui::icon(item.icon, 16.0, c("f_text").opacity(0.62)))
                    .child(t(item.label))
            }));
        if !live {
            return element.into_any_element();
        }
        super::motion::enter(
            ElementId::NamedInteger("context-menu-in".into(), menu.opened),
            super::motion::POPOVER,
            element,
            move |menu, dy| menu.top(position.y + dy),
        )
    }
}
