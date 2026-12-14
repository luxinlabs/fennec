//! The sidebar, the window's left pane. FEN-106 made it a rail of project
//! icons under a title bar across the window; FEN-287 turned the icons into
//! rows (icon, name, a second line) and FEN-304 made it resizable.
//!
//! FEN-318: three panes (sidebar | channel | project details), each with its
//! own top controls, and no title bar across the window. The sidebar's top
//! row holds the traffic lights, search (⌘K, which used to sit in the title
//! bar) and New project; then the projects, each with its channel's last
//! message as the second line and the needs-you / unread dot on its icon;
//! and at the foot who is signed in, with Settings beside the name. The
//! panes are set off by hairlines (FEN-308), never cards or margins.
use crate::ui::Hairline as _;
use super::*;

/// The sidebar's default width. FEN-287: a list of rows (icon, then the name
/// and a second line beside it, like a chat app's conversation list); it was
/// a 72 pt rail of icons lined up under the traffic lights. FEN-304: its right
/// edge drags it wider or narrower (`rail_width`, rail_resize.rs). FEN-378:
/// Grok Bot's `expandedWidth` 280 (was 232), then 320 (user asked for 40 more).
pub(crate) const RAIL_WIDTH: f32 = crate::app_preferences::RAIL_DEFAULT as f32;
/// The title bar's height; the traffic lights (y 17–29) sit in its middle.
pub(crate) const TITLEBAR_HEIGHT: f32 = 46.0;
/// The square a row's icon sits in, with room for the needs-you dot.
const RAIL_ITEM: f32 = 40.0;
/// A project icon, and a button's tile, at rest. FEN-318: larger, as in a
/// chat app's conversation list.
const RAIL_ICON: f32 = 36.0;
/// A project row: its name and the channel's last message.
const ROW_HEIGHT: f32 = 56.0;
/// The rows' inset from the sidebar's edges. FEN-378: Grok Bot's list
/// `padding-inline: 12px`; with the row's 6 and the icon box's 2 the icon
/// sits 20 from the edge, as with Grok's 8 px row padding.
const ROW_INSET: f32 = 12.0;

/// The rail's project list: its top padding and the gap between icons, for
/// finding the slot under a dragged project (FEN-281).
const PROJECTS_PAD: f32 = 4.0;
const PROJECTS_GAP: f32 = 2.0;
/// FEN-749, FEN-875: an Other Sessions row (agent icon, title, status) and its
/// icon, as dense as Fennec's early Sessions list (30 pt rows, 13 pt titles).
/// Every row icon fits inside its 16 pt box without overflowing; its visible
/// artwork is drawn at 12 pt so Lucide glyphs (like `>_` at 16 pt) match the
/// sidebar's + and search icons in size and stroke weight.
const OTHER_ROW_HEIGHT: f32 = 30.0;
pub(super) const OTHER_ICON: f32 = 16.0;
pub(super) const ROW_GLYPH: f32 = 12.0;

/// FEN-749: where a Sessions row's icon comes from.
#[derive(Debug, PartialEq)]
pub(super) enum RowIcon {
    /// The agent's own icon (Claude, Codex, Kimi…).
    Agent(String),
    /// The foreground program's, as its tab shows it.
    Program,
}

/// FEN-749, FEN-875: a one-line sidebar row: 1 px border + 7 px padding = 8 px
/// inset (matching a Projects row's 8 px avatar inset), with the 12 pt artwork
/// centered in its 16 pt box (aligned with the group labels at +10 px).
fn rail_compact_row(icon: impl IntoElement, name: SharedString, bright: bool) -> Div {
    h_flex()
        .h(px(OTHER_ROW_HEIGHT))
        .px(px(7.0))
        .border_1()
        .border_color(transparent_black())
        .gap(px(8.0))
        .rounded(px(7.0))
        .child(div().size(px(OTHER_ICON)).flex_none().flex().items_center().justify_center().child(icon))
        .child(
            div()
                .flex_1()
                .min_w_0()
                .truncate()
                .text_size(px(13.0))
                .text_color(if bright { c("f_text") } else { c("f_muted") })
                .child(name),
        )
}

/// FEN-749: a sidebar group's label and count, styled as the Sessions and
/// Monitors groups' (`group_label`), its text in line with the rows' names'
/// column start (the Archived label's inset).
fn rail_group_label(key: &str, count: usize) -> Div {
    let label = if count == 0 {
        // FEN-749: the Sessions group stays for its +; no "0".
        h_flex().text_size(px(12.0)).text_color(c("f_muted")).child(t(match key {
            "other_sessions" => "rail_sessions",
            key => key,
        }))
    } else {
        FennecWindow::group_label(key, count, None, super::SIDE_LIST_TOP)
    };
    label.px(px(ROW_INSET + 10.0)).pt(px(14.0)).pb(px(4.0))
}

/// FEN-749 (#3037): a sidebar group's + at the right of its label (New
/// project on Projects, the Sessions menu on Sessions): the chrome's round
/// icon button, as the top bar's + was, without growing the label's row.
fn rail_group_plus(id: &'static str) -> Stateful<Div> {
    ui::key_stop(ui::icon_button(id, "plus"), ui::tab_tier::RAIL, true)
        .debug_selector(move || id.into())
        .my(px(-6.0))
}

/// FEN-749: a group label with its + at the right.
fn rail_group_head(key: &str, count: usize, plus: Stateful<Div>) -> Div {
    rail_group_label(key, count).pr(px(ROW_INSET + 2.0)).child(div().flex_1()).child(plus)
}

struct ArchivedTip;

impl Render for ArchivedTip {
    fn render(&mut self, _: &mut Window, _: &mut Context<Self>) -> impl IntoElement {
        div()
            .px(px(8.0))
            .py(px(4.0))
            .rounded(px(6.0))
            .border_1()
            .border_color(c("f_line"))
            .bg(c("f_card"))
            .text_size(px(11.5))
            .text_color(c("f_text"))
            .child(t("archived_projects"))
    }
}

/// A project being dragged to a new place in the rail (FEN-281).
#[derive(Clone)]
pub(crate) struct ProjectDrag {
    id: String,
    project: Project,
    /// The row's second line.
    detail: SharedString,
    /// The sidebar's width when the drag started.
    width: f32,
}

impl Render for ProjectDrag {
    fn render(&mut self, _: &mut Window, _: &mut Context<Self>) -> impl IntoElement {
        // Drawn where the icon was picked up (gpui keeps the pointer's offset
        // in the dragged element); the row is lifted by a shadow, the icon
        // stays flat (FEN-474).
        rail_row(
            ROW_HEIGHT,
            ui::project_icon(&self.project, RAIL_ICON),
            self.project.display_name().into(),
            Some(self.detail.clone()),
            true,
        )
        .w(px(self.width - 2.0 * ROW_INSET))
        .bg(c("f_field"))
        .shadow_lg()
    }
}

/// Dragging projects in the rail to reorder them (FEN-281).
#[derive(Default)]
pub(crate) struct RailDrag {
    /// The dragged project and the slot it would land in.
    hover: Option<(String, usize)>,
    /// The order just dropped, shown until the board has it.
    pub(crate) pending: Option<Vec<String>>,
    scroll: ScrollHandle,
    /// FEN-1071: a project just made, to scroll into view once its row is
    /// laid out (it lands at the end of the list, often below the fold).
    /// FEN-1094: also a project picked from the keyboard.
    pub(crate) reveal: std::cell::RefCell<Option<String>>,
}

/// FEN-1071: scrolls the sidebar so the `index`th project row shows, after
/// the frame that lays it out. Rows are uniform (see the drag slot maths);
/// child 1 of the scrolled column is the project list, under the heading.
fn reveal_project_row(scroll: ScrollHandle, index: usize, window: &mut Window) {
    window.on_next_frame(move |window, _cx| {
        let Some(list) = scroll.bounds_for_item(1) else { return };
        let view = scroll.bounds();
        let offset = scroll.offset();
        let top = list.top() + px(PROJECTS_PAD + index as f32 * (ROW_HEIGHT + PROJECTS_GAP));
        let bottom = top + px(ROW_HEIGHT + PROJECTS_PAD);
        let y = if bottom + offset.y > view.bottom() {
            view.bottom() - bottom
        } else if top + offset.y < view.top() {
            view.top() - top
        } else {
            return;
        };
        scroll.set_offset(point(offset.x, y));
        window.refresh();
    });
}

/// `ids` with `drag` moved to `slot` (counted without it).
fn moved(mut ids: Vec<String>, drag: &str, slot: usize) -> Vec<String> {
    if let Some(from) = ids.iter().position(|id| id == drag) {
        let id = ids.remove(from);
        ids.insert(slot.min(ids.len()), id);
    }
    ids
}

/// The hovered rail button. FEN-390: hovering only tints the row; the icon
/// no longer grows (FEN-125 scaled it by 10%).
#[derive(Default)]
pub(crate) struct RailHover {
    hovered: Option<SharedString>,
}

impl RailHover {
    fn set(&mut self, id: SharedString, hovered: bool) {
        if hovered {
            self.hovered = Some(id);
        } else if self.hovered.as_ref() == Some(&id) {
            self.hovered = None;
        }
    }

    fn is_hovered(&self, id: &str) -> bool {
        self.hovered.as_ref().is_some_and(|h| h == id)
    }
}

/// FEN-677: a project row as a Tab stop: its focus, whether the keyboard
/// focused it (the ring shows), and whether it is the search result ↑ / ↓
/// picked (lit like a hovered row).
pub(super) struct RowStop {
    focus: FocusHandle,
    ring: bool,
    picked: bool,
}

/// FEN-287: a sidebar row, as in a chat app's conversation list: the icon,
/// then the name with an optional second line (a project's description)
/// beside it. Long text ends in an ellipsis. It replaces FEN-119's hover
/// bubble, since the name is always shown.
/// FEN-1084: the project rows before the first list (a list cached at
/// launch shows instead when there is one): icon, name and detail as bars.
fn rail_skeleton() -> AnyElement {
    const WIDTHS: [(f32, f32); 3] = [(0.62, 0.84), (0.48, 0.7), (0.56, 0.78)];
    let row = |(name, detail): (f32, f32)| {
        div().w_full().px(px(ROW_INSET)).flex_none().child(
            h_flex()
                .h(px(ROW_HEIGHT))
                .px(px(5.0))
                .border_1()
                .border_color(transparent_black())
                .gap(px(10.0))
                .child(div().size(px(RAIL_ITEM)).flex_none().flex().items_center().justify_center().child(skeleton::dot(RAIL_ICON)))
                .child(
                    v_flex()
                        .flex_1()
                        .min_w_0()
                        .gap(px(1.0))
                        .child(skeleton::line(13.5, relative(name)))
                        .child(skeleton::line(12.0, relative(detail))),
                ),
        )
    };
    skeleton::pulse(
        "rail-skeleton",
        "background",
        v_flex().w_full().gap(px(PROJECTS_GAP)).children(WIDTHS.map(row)),
    )
    .w_full()
    .into_any_element()
}

fn rail_row(
    height: f32,
    icon: impl IntoElement,
    name: SharedString,
    detail: Option<SharedString>,
    bright: bool,
) -> Div {
    let detail = detail.filter(|d| !d.trim().is_empty());
    // FEN-677: a clear 1 px edge (inside the old 6 px inset) that turns
    // into the keyboard focus ring.
    h_flex()
        .h(px(height))
        .px(px(5.0))
        .border_1()
        .border_color(transparent_black())
        .gap(px(10.0))
        .rounded(px(8.0))
        .child(div().size(px(RAIL_ITEM)).flex_none().flex().items_center().justify_center().child(icon))
        .child(
            v_flex()
                .flex_1()
                .min_w_0()
                .gap(px(1.0))
                .child(
                    div()
                        .truncate()
                        .text_size(px(13.5))
                        .font_weight(FontWeight::MEDIUM)
                        .text_color(if bright { c("f_text") } else { c("f_muted") })
                        .child(name),
                )
                .children(detail.map(|d| {
                    div().truncate().text_size(px(12.0)).text_color(c("f_muted")).child(d)
                })),
        )
}

impl FennecWindow {
    /// The project to come back to from settings or a terminal: the one shown,
    /// else the last one shown, else the first.
    pub(super) fn home_route(&self) -> Option<Route> {
        let id = self
            .project_id()
            .or_else(|| self.local_state.last_workspace.clone())
            .filter(|id| self.projects.iter().any(|p| &p.id == id && !p.archived))
            .or_else(|| self.visible_projects().first().map(|p| p.id.clone()))?;
        Some(Route::Project(id))
    }

    pub(super) fn go_home(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        match self.home_route() {
            Some(route) => self.go(route, window, cx),
            None => {
                self.route = None;
                cx.notify();
            }
        }
    }

    /// ⌘N: a new request, from anywhere (FEN-106). FEN-298: the project's
    /// owner agent files threads, so ⌘N goes to its channel's box.
    pub(super) fn focus_new_request(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if !matches!(self.route, Some(Route::Project(_))) {
            self.go_home(window, cx);
        }
        self.close_session_modal(window, cx);
        self.main.input.read(cx).focus_handle(cx).focus(window, cx);
        cx.notify();
    }

    /// What the window command channel asks (commands.rs).
    pub(super) fn run_command(
        &mut self,
        command: crate::commands::Command,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        match command {
            crate::commands::Command::Preview { url } => { self.open_file_preview(&url, window, cx); }
        }
    }

    /// ⌘K: search the project's requests.
    pub(super) fn focus_search(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if !matches!(self.route, Some(Route::Project(_))) {
            self.go_home(window, cx);
        }
        self.search.read(cx).focus_handle(cx).focus(window, cx);
        cx.notify();
    }

    /// FEN-318: the sidebar's top row, where the window's title bar was. It
    /// moves the window like a native title bar, holds the traffic lights at
    /// its left (main.rs puts them at 16,17) and, at its right, search (⌘K)
    /// and New project. There is no title bar across the window: each pane
    /// has its own top controls.
    fn rail_top(&self, cx: &mut Context<Self>) -> impl IntoElement {
        h_flex()
            .id("rail-top")
            .debug_selector(|| "rail-top".into())
            .w_full()
            .h(px(TITLEBAR_HEIGHT))
            .flex_none()
            .pl(px(80.0))
            .pr(px(10.0))
            .gap(px(4.0))
            .on_mouse_down(MouseButton::Left, ui::drag_titlebar)
            .child(div().flex_1())
            .child(
                ui::key_stop(ui::icon_button("rail-search", "search"), ui::tab_tier::RAIL_TOP, true)
                    .debug_selector(|| "rail-search".into())
                    .when(self.search_shown_flag(), |d| d.bg(c("f_line")))
                    .on_click(cx.listener(|this, _, window, cx| this.toggle_search(window, cx))),
            )
    }

    /// Whether the sidebar shows its search field: while it has the cursor
    /// or holds a query. Set each frame by `rail` (focus needs the window).
    fn search_shown_flag(&self) -> bool {
        self.search_shown.get()
    }

    /// The search button: shows the field with the cursor in it, or, when
    /// it is already up, clears and hides it.
    fn toggle_search(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if self.search_shown.get() {
            self.search.update(cx, |s, cx| s.set_value("", window, cx));
            self.focus.focus(window, cx);
            self.search_shown.set(false);
            cx.notify();
        } else {
            self.focus_search(window, cx);
        }
    }

    /// A project row's second line: the channel's last message, else the
    /// project's description.
    fn project_detail(&self, p: &Project) -> SharedString {
        match self.main_preview(&p.id).map(|body| super::card_preview::preview(&body).text) {
            Some(text) if !text.trim().is_empty() => text.into(),
            // A project row always has two lines, so drag slots stay
            // one height.
            _ => match p.display_description() {
                d if d.trim().is_empty() => " ".into(),
                d => d.into(),
            },
        }
    }

    /// The projects the sidebar shows for a search (`query` lowercased;
    /// empty keeps them all), in sidebar order.
    pub(super) fn search_hits(&self, query: &str) -> Vec<&Project> {
        let mut projects = self.visible_projects();
        if !query.is_empty() {
            projects.retain(|p| {
                [p.display_name(), p.display_description(), self.project_detail(p).to_string()]
                    .iter()
                    .any(|text| text.to_lowercase().contains(query))
            });
        }
        projects
    }

    /// FEN-675: Enter in search opens the first project it keeps, so ⌘K, a
    /// few letters and Enter reach a project without the mouse. The search
    /// closes and the cursor goes to that project's message box. FEN-677:
    /// with several kept, ↑ / ↓ pick which one Enter opens.
    pub(super) fn open_search_hit(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let query = self.query(cx);
        if query.is_empty() {
            return;
        }
        let Some(id) = self.search_picked(&query) else {
            return;
        };
        self.search.update(cx, |s, cx| s.set_value("", window, cx));
        self.search_shown.set(false);
        if self.route == Some(Route::Project(id.clone())) {
            self.show_channel(window, cx);
        } else {
            self.go(Route::Project(id), window, cx);
        }
    }

    /// FEN-675: Esc in an empty search closes it (the field clears itself
    /// on the first Esc) and gives the cursor back to the message box.
    pub(super) fn leave_search(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        self.search_shown.set(false);
        if matches!(self.route, Some(Route::Project(_))) {
            self.main.input.read(cx).focus_handle(cx).focus(window, cx);
        } else {
            self.focus.focus(window, cx);
        }
        cx.notify();
    }

    /// The sidebar's search field (⌘K), under its top row while shown. It
    /// filters the project list and the shown project's Sessions.
    fn search_field(&self) -> Stateful<Div> {
        h_flex()
            .id("rail-search-field")
            .debug_selector(|| "rail-search-field".into())
            .w_full()
            .h(px(30.0))
            .px(px(10.0))
            .gap(px(7.0))
            .rounded(px(15.0))
            .bg(c("f_line"))
            .on_mouse_down(MouseButton::Left, |_, _, cx| cx.stop_propagation())
            .child(ui::icon("search", 13.0, c("f_muted")))
            .child(
                div()
                    .flex_1()
                    .min_w_0()
                    .text_size(px(12.5))
                    .child(Input::new(&self.search)),
            )
            .child(div().text_size(px(11.0)).text_color(c("f_muted")).child("⌘K"))
    }

    fn rail_archived_section(
        &self,
        route: &Option<Route>,
        cx: &mut Context<Self>,
    ) -> Option<AnyElement> {
        let archived = self.archived_projects();
        if archived.is_empty() || !self.archived_projects_open {
            return None;
        }
        let rows: Vec<AnyElement> = archived
            .iter()
            .map(|p| {
                let selected = matches!(
                    route,
                    Some(Route::Project(id) | Route::Settings(id, _))
                        if id == &p.id
                );
                let id = p.id.clone();
                let detail: SharedString = match p.display_description() {
                    d if d.trim().is_empty() => " ".into(),
                    d => d.into(),
                };
                let icon = div()
                    .relative()
                    .size(px(RAIL_ITEM))
                    .flex()
                    .items_center()
                    .justify_center()
                    .when(!selected, |d| d.opacity(0.72))
                    .child(
                        div()
                            .relative()
                            .size(px(RAIL_ICON))
                            .rounded_full()
                            .child(ui::project_icon(p, RAIL_ICON)),
                    )
                    .into_any_element();
                self.context_row(
                    self.rail_item(
                        SharedString::from(format!("rail-archived-project-{}", p.id)),
                        p.display_name().into(),
                        Some(detail),
                        selected,
                        icon,
                        None,
                        cx,
                    ),
                    context_menu::Target::Project(p.id.clone()),
                    cx,
                )
                .on_click(cx.listener(move |this, event: &ClickEvent, window, cx| {
                    if !event.is_right_click() && !event.modifiers().control {
                        if this.route == Some(Route::Project(id.clone())) {
                            this.show_channel(window, cx);
                        } else {
                            this.go(Route::Project(id.clone()), window, cx);
                        }
                    }
                }))
                .into_any_element()
            })
            .collect();
        Some(
            v_flex()
                .id("rail-archived-section")
                .debug_selector(|| "rail-archived-section".into())
                .w_full()
                .flex_none()
                .pb(px(2.0))
                .child(
                    v_flex()
                        .id("rail-archived-list")
                        .debug_selector(|| "rail-archived-list".into())
                        .w_full()
                        .max_h(px(220.0))
                        .overflow_y_scroll()
                        .gap(px(PROJECTS_GAP))
                        .pt(px(2.0))
                        .pb(px(4.0))
                        .children(rows),
                )
                .into_any_element(),
        )
    }

    /// FEN-318: the sidebar's foot: who is signed in (a letter avatar and
    /// the account's name) and, at its right, Settings.
    fn rail_footer(&self, cx: &mut Context<Self>) -> impl IntoElement {
        let name = self.author();
        let avatar = account_avatar(&name, self.app_preferences.account_avatar(), 30.0);
        let settings_shown = self.route == Some(Route::AppSettings);
        h_flex()
            .id("rail-footer")
            .debug_selector(|| "rail-footer".into())
            .w_full()
            .h(px(56.0))
            .flex_none()
            .px(px(14.0))
            .gap(px(10.0))
            // FEN-1327: the hidden way into the developer panel, as in the
            // menu bar: Control-click the avatar five times within 1.8 s.
            // macOS hands a Control-click over as a right click.
            .child(
                div()
                    .flex_none()
                    .on_mouse_down(
                        MouseButton::Right,
                        cx.listener(|this, _: &MouseDownEvent, window, cx| this.developer_click(window, cx)),
                    )
                    .on_mouse_down(
                        MouseButton::Left,
                        cx.listener(|this, event: &MouseDownEvent, window, cx| {
                            if event.modifiers.control {
                                this.developer_click(window, cx);
                            }
                        }),
                    )
                    .child(avatar),
            )
            .child(
                div()
                    .flex_1()
                    .min_w_0()
                    .truncate()
                    .text_size(px(13.5))
                    .font_weight(FontWeight::MEDIUM)
                    .child(name),
            )
            .child(
                ui::key_stop(ui::icon_button("rail-archived-toggle", "archive-footer"), ui::tab_tier::RAIL_FOOT, true)
                    .debug_selector(|| "rail-archived-toggle".into())
                    .tooltip(|_, cx| cx.new(|_| ArchivedTip).into())
                    .when(self.archived_projects_open && !self.archived_projects().is_empty(), |d| d.bg(c("f_line")))
                    .on_click(cx.listener(|this, _, _, cx| {
                        if !this.archived_projects().is_empty() {
                            this.archived_projects_open = !this.archived_projects_open;
                            cx.notify();
                        }
                    })),
            )
            .child(
                ui::key_stop(ui::icon_button("rail-settings", "gear"), ui::tab_tier::RAIL_FOOT, true)
                    .debug_selector(|| "rail-settings".into())
                    .when(settings_shown, |d| d.bg(c("f_line")))
                    .on_click(cx.listener(|this, _, window, cx| this.open_app_settings(window, cx))),
            )
    }

    /// One rail button: its icon with its name beside it (FEN-287).
    /// `selected` brightens the name. FEN-390: hover tints the row only; the
    /// icon keeps its size.
    fn rail_item(
        &self,
        id: SharedString,
        name: SharedString,
        detail: Option<SharedString>,
        selected: bool,
        content: AnyElement,
        stop: Option<RowStop>,
        cx: &mut Context<Self>,
    ) -> Stateful<Div> {
        self.rail_item_sized(id, false, name, detail, selected, content, None, stop, cx)
    }

    /// `rail_item`, or with `compact` a one-line `rail_compact_row`, with
    /// `trailing` (a status mark) at the row's right (FEN-749's Other
    /// Sessions rows).
    #[allow(clippy::too_many_arguments)]
    fn rail_item_sized(
        &self,
        id: SharedString,
        compact: bool,
        name: SharedString,
        detail: Option<SharedString>,
        selected: bool,
        content: AnyElement,
        trailing: Option<AnyElement>,
        stop: Option<RowStop>,
        cx: &mut Context<Self>,
    ) -> Stateful<Div> {
        let hovered = self.rail_hover.is_hovered(&id);
        let ring = stop.as_ref().is_some_and(|s| s.ring);
        let picked = stop.as_ref().is_some_and(|s| s.picked);
        div()
            .id(id.clone())
            .debug_selector({
                let id = id.clone();
                move || id.to_string()
            })
            .relative()
            .w_full()
            .px(px(ROW_INSET))
            .flex_none()
            .group(id.clone())
            .on_mouse_down(MouseButton::Left, |_, _, cx| cx.stop_propagation())
            .on_hover(cx.listener({
                let id = id.clone();
                move |this, hovered: &bool, _, cx| {
                    this.rail_hover.set(id.clone(), *hovered);
                    cx.notify();
                }
            }))
            .when_some(stop.map(|s| s.focus), |d, focus| d.track_focus(&focus))
            .child(
                if compact {
                    rail_compact_row(content, name, selected || hovered || picked)
                } else {
                    rail_row(ROW_HEIGHT, content, name, detail, selected || hovered || picked)
                }
                    .when_some(trailing, |d, t| {
                        d.child(div().flex_none().pr(px(if compact { 2.0 } else { 6.0 })).flex().items_center().child(t))
                    })
                    .id(SharedString::from(format!("{id}-row")))
                    .when(selected, |d| d.bg(c("f_field")))
                    .when(!selected && (hovered || picked), |d| d.bg(c("f_line").opacity(0.5)))
                    .when(ring, |d| d.border_color(ui::focus_ring()))
                    // FEN-370: pressed, one step past hover (or past selected).
                    .group_active(id.clone(), move |s| {
                        s.bg(if selected { c("f_text").opacity(0.16) } else { c("f_line") })
                    }),
            )
    }

    /// The slot under a project dragged over the rail's project list.
    fn hover_project_slot(&mut self, event: &DragMoveEvent<ProjectDrag>, cx: &mut Context<Self>) {
        if !event.bounds.contains(&event.event.position) {
            return;
        }
        let drag = event.drag(cx).id.clone();
        let count = self.visible_projects().len();
        // FEN-749: the bounds are the project list's own, below the
        // Projects heading, and move with the scroll.
        let y = f32::from(event.event.position.y - event.bounds.top());
        // Each project owns its icon and half the gap on either side.
        let slot = ((y - PROJECTS_PAD + PROJECTS_GAP / 2.0).max(0.0) / (ROW_HEIGHT + PROJECTS_GAP))
            .floor() as usize;
        let next = Some((drag, slot.min(count.saturating_sub(1))));
        if self.rail_drag.hover != next {
            self.rail_drag.hover = next;
            cx.notify();
        }
    }

    /// A project dropped outside the rail's project list stays where it was.
    pub(super) fn cancel_project_drag(&mut self, cx: &mut Context<Self>) {
        if self.rail_drag.hover.take().is_some() {
            cx.notify();
        }
    }

    /// A dragged project dropped on the rail: keep the new order and tell the
    /// board, which every device shows it in.
    fn drop_project(&mut self, drag: &ProjectDrag, window: &mut Window, cx: &mut Context<Self>) {
        let Some((id, slot)) = self.rail_drag.hover.take().filter(|(id, _)| id == &drag.id) else {
            return;
        };
        let ids: Vec<String> = self.visible_projects().iter().map(|p| p.id.clone()).collect();
        let order = moved(ids.clone(), &id, slot);
        cx.notify();
        if order == ids {
            return;
        }
        self.rail_drag.pending = Some(order.clone());
        if crate::preview::active() {
            return;
        }
        let Some(scope) = self.board_scope.clone() else { return };
        let worker_scope = scope.clone();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let sent = order.clone();
            let result = cx
                .background_spawn(async move { worker_scope.run(|| board::reorder_projects(&sent)) })
                .await;
            let _ = this.update_in(cx, |this, window, cx| {
                if this.board_scope.as_ref() != Some(&scope)
                    || this.rail_drag.pending.as_ref() != Some(&order)
                {
                    return;
                }
                match result {
                    Ok(()) => {
                        this.projects.sort_by_key(|p| {
                            order.iter().position(|id| id == &p.id).unwrap_or(usize::MAX)
                        });
                        this.rail_drag.pending = None;
                        this.refresh_now(window, cx);
                    }
                    Err(error) => {
                        tracing::warn!("reordering projects failed: {error:#}");
                        this.rail_drag.pending = None;
                        this.say(t("try_again"), cx);
                    }
                }
                cx.notify();
            });
        }));
    }

    pub(super) fn rail(&self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let route = self.route.clone();
        // FEN-281: while a project is dragged, the others make room for it at
        // the slot under the pointer, and it shows there as a faint ghost.
        // A drop anywhere clears `hover` (`cancel_project_drag`), and a stale
        // one never shows without a drag going on.
        let dragging = self.rail_drag.hover.clone().filter(|_| cx.has_active_drag());
        let width = self.rail_width(window);
        // FEN-318: search lives in the sidebar now. While it holds a query
        // it filters the project list (name, description, last message) as
        // well as the shown project's Sessions; rows don't drag meanwhile,
        // since slots count the whole list.
        let query = self.query(cx);
        let focused = self.search.read(cx).focus_handle(cx).is_focused(window);
        self.search_shown.set(focused || !query.is_empty());
        let detail = |p: &Project| self.project_detail(p);
        let mut projects = self.search_hits(&query);
        if let Some((id, slot)) = &dragging {
            let order = moved(projects.iter().map(|p| p.id.clone()).collect(), id, *slot);
            projects.sort_by_key(|p| order.iter().position(|o| o == &p.id).unwrap_or(usize::MAX));
        }
        let picked = (!query.is_empty()).then(|| self.search_picked(&query)).flatten();
        {
            let mut reveal = self.rail_drag.reveal.borrow_mut();
            if let Some(index) = reveal.as_ref().and_then(|id| projects.iter().position(|p| &p.id == id)) {
                *reveal = None;
                reveal_project_row(self.rail_drag.scroll.clone(), index, window);
            }
        }
        let keyboard = window.last_input_was_keyboard();
        let rows: Vec<AnyElement> = projects
            .into_iter()
            .map(|p| {
                let focus = self
                    .rail_stops
                    .borrow_mut()
                    .entry(p.id.clone())
                    .or_insert_with(|| cx.focus_handle().tab_index(ui::tab_tier::RAIL).tab_stop(true))
                    .clone();
                let stop = RowStop {
                    ring: keyboard && focus.is_focused(window),
                    picked: picked.as_deref() == Some(p.id.as_str()),
                    focus,
                };
                let ghost = dragging.as_ref().is_some_and(|(id, _)| id == &p.id);
                let detail = detail(p);
                let drag = ProjectDrag { id: p.id.clone(), project: p.clone(), detail: detail.clone(), width };
                let selected = matches!(&route, Some(Route::Project(id) | Route::Settings(id, _)) if id == &p.id);
                let id = p.id.clone();
                let needs_you = p.needs_you;
                let unread = self.main_unread(&p.id);
                let icon = {
                    let size = RAIL_ICON;
                    div()
                        .relative()
                        .size(px(RAIL_ITEM))
                        .flex()
                        .items_center()
                        .justify_center()
                        .child(
                            div().relative().size(px(size)).child(
                            div()
                                .relative()
                                .size_full()
                                .rounded_full()
                                // FEN-474: the icon is flat in every state,
                                // with no shadow or edge; the row shows the
                                // selection.
                                .child(ui::project_icon(p, size)),
                            )
                            // Needs you: a dot outside the dimmed icon so it
                            // stays bright. FEN-474: at the bottom right, its
                            // centre on the circle's rim, flat with no ring.
                            .when(needs_you > 0, |d| {
                                    d.child(
                                        div()
                                            .absolute()
                                            .bottom(px(1.0))
                                            .right(px(1.0))
                                            .size(px(8.0))
                                            .rounded_full()
                                            .bg(c("orange")),
                                    )
                                })
                            // FEN-312: the owner agent wrote since the person
                            // last looked at the channel; Needs you wins.
                            .when(unread && needs_you == 0, |d| {
                                    d.child(
                                        div()
                                            .absolute()
                                            .bottom(px(1.0))
                                            .right(px(1.0))
                                            .size(px(8.0))
                                            .rounded_full()
                                            .bg(c("ok")),
                                    )
                                }),
                        )
                        .into_any_element()
                };
                self.context_row(
                    self.rail_item(
                        SharedString::from(format!("rail-project-{}", p.id)),
                        p.display_name().into(),
                        Some(detail),
                        selected,
                        icon,
                        Some(stop),
                        cx,
                    ),
                    context_menu::Target::Project(p.id.clone()),
                    cx,
                )
                .when(ghost, |d| d.opacity(0.3))
                .when(query.is_empty(), |d| d.on_drag(drag, |drag, _, _, cx| cx.new(|_| drag.clone())))
                .on_click(cx.listener(move |this, event: &ClickEvent, window, cx| {
                    if !event.is_right_click() && !event.modifiers().control {
                        // FEN-298: the shown project again goes back from a
                        // thread to its owner agent's channel.
                        if this.route == Some(Route::Project(id.clone())) {
                            this.show_channel(window, cx);
                        } else {
                            this.go(Route::Project(id.clone()), window, cx);
                        }
                    }
                }))
                .into_any_element()
            })
            .collect();
        let project_count = rows.len();
        // FEN-1084: nothing read yet (no list cached for this account):
        // project-shaped rows instead of words.
        let loading = self.projects.is_empty() && query.is_empty();
        let other = self.rail_other_sessions(&route, &query, cx);
        let search_shown = self.search_shown.get();
        v_flex()
            .id("rail")
            .debug_selector(|| "rail".into())
            .relative()
            .w(px(width))
            .h_full()
            .flex_none()
            // FEN-308: one hairline between the sidebar and the content.
            .sep_r()
            .items_center()
            // FEN-318: the traffic lights, search and New project on top,
            // the projects, then who is signed in and Settings at the foot.
            .child(self.rail_top(cx))
            .when(search_shown, |d| {
                d.child(div().w_full().flex_none().px(px(ROW_INSET)).pb(px(6.0)).child(self.search_field()))
            })
            .child(
                v_flex()
                    .id("rail-projects")
                    .w_full()
                    .flex_1()
                    .min_h_0()
                    .track_scroll(&self.rail_drag.scroll)
                    .overflow_y_scroll()
                    // FEN-749: two groups, Projects and Other Sessions, under
                    // the Sessions list's group labels.
                    .child(rail_group_head(
                        "projects",
                        project_count,
                        rail_group_plus("rail-new-project")
                            .on_click(cx.listener(|this, ev: &ClickEvent, window, cx| {
                                let return_focus = ev.is_keyboard().then(|| this.opener_focus(window, cx)).flatten();
                                this.open_new_project_from(return_focus, window, cx);
                            })),
                    ))
                    .child(
                        v_flex()
                            .id("rail-project-list")
                            .w_full()
                            .flex_none()
                            .items_center()
                            .gap(px(PROJECTS_GAP))
                            .py(px(PROJECTS_PAD))
                            .on_drag_move::<ProjectDrag>(cx.listener(|this, event: &DragMoveEvent<ProjectDrag>, _, cx| {
                                this.hover_project_slot(event, cx)
                            }))
                            .on_drop(cx.listener(|this, drag: &ProjectDrag, window, cx| {
                                cx.stop_propagation();
                                this.drop_project(drag, window, cx)
                            }))
                            .children(rows)
                            .when(loading, |d| d.child(rail_skeleton())),
                    )
                    .children(other),
            )
            .children(self.rail_archived_section(&route, cx))
            .child(self.rail_footer(cx))
            // FEN-304: drag the right edge to resize, double-click for the default.
            .child(self.rail_resize_handle(cx))
    }

    /// FEN-749: the cloud computer's sessions outside every project, under
    /// their own label below the projects; none, no group. A row opens the
    /// session's terminal in the main pane, as a thread's Session tab does.
    fn rail_other_sessions(&self, route: &Option<Route>, query: &str, cx: &mut Context<Self>) -> Option<AnyElement> {
        let query = query.trim().to_lowercase();
        let rows: Vec<AnyElement> = sessions::other_sessions(&self.sessions)
            .into_iter()
            .filter(|s| {
                let key = s.address.strip_prefix("local:").unwrap_or(&s.address);
                let duplicate = self.activity[key]["session_duplicate_of"].as_str();
                !duplicate.is_some_and(|target| self.sessions.iter().any(|cloud| cloud.address == target))
            })
            .map(|s| (s, self.other_row_face(s).0))
            .filter(|(s, title)| {
                query.is_empty()
                    || title.to_lowercase().contains(&query)
                    || sessions::agent_name(&s.agent).to_lowercase().contains(&query)
            })
            .map(|(s, title)| {
                let address = s.address.clone();
                let selected = matches!(route, Some(Route::Session(a)) if a == &address);
                let key = s.address.strip_prefix("local:").unwrap_or(&s.address);
                let icon = match self.other_row_face(s).1 {
                    RowIcon::Agent(agent) => ui::agent_icon(&agent, ROW_GLYPH / ui::agent_icon_fill(&agent)),
                    RowIcon::Program => {
                        let fill = self.program(key)["icon"].as_str().map_or(ui::LUCIDE_FILL, ui::program_icon_fill);
                        self.program_icon(key, &s.agent, ROW_GLYPH / fill)
                    }
                };
                let status = match s.state {
                    sessions::State::Working => {
                        Some(ui::activity_spinner(SharedString::from(format!("rail-other-spinner-{}", s.name))))
                    }
                    sessions::State::NeedsYou => {
                        Some(ui::card_state_mark(ui::CardState::NeedsYou).into_any_element())
                    }
                    _ => None,
                };
                // FEN-749: right-click (or Ctrl+click): Open, Stop session.
                self.context_row(
                    self.rail_item_sized(
                        SharedString::from(format!("rail-other-{}", s.name)),
                        true,
                        title.into(),
                        None,
                        selected,
                        icon,
                        status,
                        None,
                        cx,
                    ),
                    context_menu::Target::OtherSession(address.clone()),
                    cx,
                )
                .on_click(cx.listener(move |this, event: &ClickEvent, window, cx| {
                    if !event.is_right_click() && !event.modifiers().control {
                        this.go(Route::Session(address.clone()), window, cx);
                    }
                }))
                .into_any_element()
            })
            .collect();
        // FEN-749 (#2960): the group is "Sessions", with a + that offers a
        // Terminal or an agent on the cloud computer (Fennec's early
        // sidebar had it). While a search hides every row, so does the group.
        if rows.is_empty() && !query.is_empty() {
            return None;
        }
        let open = self.context_menu_for_new_session();
        let plus = rail_group_plus("rail-new-session")
            .when(open, |d| d.bg(c("f_line")))
            .on_click(cx.listener(|this, event: &ClickEvent, window, cx| {
                let at = match event {
                    ClickEvent::Mouse(m) => m.up.position,
                    _ => window.mouse_position(),
                };
                this.open_new_session_menu(at, window, cx);
            }));
        Some(
            v_flex()
                .id("rail-other-sessions")
                .debug_selector(|| "rail-other-sessions".into())
                .w_full()
                .flex_none()
                .child(
                    rail_group_head("other_sessions", rows.len(), plus),
                )
                .child(
                    v_flex()
                        .w_full()
                        .items_center()
                        .gap(px(PROJECTS_GAP))
                        .py(px(PROJECTS_PAD))
                        .children(rows),
                )
                .into_any_element(),
        )
    }

    /// FEN-749 (#2994, #3011): a Sessions row's title and icon, live as its
    /// tab's: a cloud agent's own title (FEN-1125, as iOS), else the current
    /// directory (`directories`, the foreground program's cwd) as
    /// `directory_label` names it, else the session's name; an
    /// agent's own icon, else the foreground program's from the activity
    /// service (`program_icon`, the tab's; zsh, vim, node, Python…, or the
    /// terminal glyph). As Fennec's early Sessions list (e0b8a066).
    pub(super) fn other_row_face(&self, s: &sessions::Session) -> (String, RowIcon) {
        let key = s.address.strip_prefix("local:").unwrap_or(&s.address);
        let path = self.directories.get(key).filter(|p| !p.is_empty()).map(String::as_str).unwrap_or(&s.directory);
        let label = sessions::directory_label(path);
        let title = match sessions::agent_title(s) {
            Some(title) => title.to_owned(),
            None if label.is_empty() => s.name.clone(),
            None => label,
        };
        let icon = match sessions::agent_icon(&s.agent) {
            Some(_) => RowIcon::Agent(s.agent.clone()),
            None => RowIcon::Program,
        };
        (title, icon)
    }

    /// No project to show yet. The board always has one (FEN-231: the
    /// starter, with Fennec's icon, and the last project can't be deleted),
    /// so this only shows while the board loads; there is no "create your
    /// first project" page.
    pub(super) fn no_project(&self, _window: &Window, cx: &mut Context<Self>) -> AnyElement {
        v_flex()
            .id("no-project")
            .flex_1()
            .min_w_0()
            .h_full()
            .bg(c("background"))
            .items_center()
            .justify_center()
            .gap(px(12.0))
            .on_mouse_down(MouseButton::Left, ui::drag_titlebar)
            .children(self.credit_notice(cx))
            // FEN-1084: no "Loading…" words: the sidebar's skeleton rows say
            // it, and the channel's skeleton stands here.
            .child(no_project_skeleton())
            .into_any_element()
    }
}

/// FEN-1084: message-shaped bars where the channel will be, at the bottom
/// like the channel's newest messages.
fn no_project_skeleton() -> AnyElement {
    let message = |width: f32, lines: usize| {
        v_flex()
            .w_full()
            .gap(px(6.0))
            .child(skeleton::line(12.0, px(72.0)))
            .children((0..lines).map(move |i| skeleton::line(14.0, relative(if i + 1 == lines { width * 0.6 } else { width }))))
    };
    div()
        .size_full()
        .flex()
        .flex_col()
        .justify_end()
        .px(px(28.0))
        .pb(px(96.0))
        .child(
            skeleton::pulse(
                "main-skeleton",
                "background",
                v_flex().w_full().max_w(px(720.0)).gap(px(22.0)).child(message(0.78, 2)).child(message(0.64, 3)).child(message(0.7, 1)),
            )
            .w_full(),
        )
        .into_any_element()
}

#[cfg(test)]
mod tests {
    use super::moved;

    fn ids(list: &[&str]) -> Vec<String> {
        list.iter().map(|s| s.to_string()).collect()
    }

    // FEN-281: the slot counts the other projects, so dropping on the last slot
    // puts the dragged one at the end, and an unknown id changes nothing.
    #[test]
    fn moving_a_project_to_a_slot() {
        assert_eq!(moved(ids(&["a", "b", "c"]), "a", 2), ids(&["b", "c", "a"]));
        assert_eq!(moved(ids(&["a", "b", "c"]), "c", 0), ids(&["c", "a", "b"]));
        assert_eq!(moved(ids(&["a", "b", "c"]), "b", 1), ids(&["a", "b", "c"]));
        assert_eq!(moved(ids(&["a", "b", "c"]), "b", 9), ids(&["a", "c", "b"]));
        assert_eq!(moved(ids(&["a", "b"]), "x", 0), ids(&["a", "b"]));
    }
}

/// FEN-447: the signed-in account's avatar, a circle `size` wide: Runta's
/// picture once it is read, else (no picture, loading, failed) the orange
/// circle with the name's initial (FEN-318). The picture is a square PNG
/// at twice the size, so it is drawn 1:1 on Retina.
pub(crate) fn account_avatar(name: &str, picture: Option<Arc<Image>>, size: f32) -> AnyElement {
    let circle = div().size(px(size)).flex_none().rounded_full().overflow_hidden();
    if let Some(picture) = picture {
        return circle
            .debug_selector(|| "account-avatar-picture".into())
            .bg(c("f_line"))
            .child(img(picture).size(px(size)).rounded_full().object_fit(ObjectFit::Fill))
            .into_any_element();
    }
    let initial = name.chars().next().map(|ch| ch.to_uppercase().collect::<String>()).unwrap_or_default();
    circle
        .debug_selector(|| "account-avatar-initial".into())
        .bg(c("orange"))
        .flex()
        .items_center()
        .justify_center()
        .text_size(px((size * 0.43).round()))
        .font_weight(FontWeight::SEMIBOLD)
        .text_color(gpui::white())
        .child(initial)
        .into_any_element()
}
