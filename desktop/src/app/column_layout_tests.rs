//! FEN-318: three panes side by side, each with its own top controls and no
//! title bar across the window: the sidebar (traffic lights, search, New
//! project; the projects; who is signed in and Settings), the project's
//! channel, and the project's details (Sessions / Ingestions), which can be
//! closed. FEN-106 started the rail; FEN-298/316 put the channel and its
//! Sessions beside it.

use super::{FennecWindow, Route, rail::RAIL_WIDTH};
use crate::board::{Project, Request};
use gpui::{Entity, Focusable as _, Modifiers, TestAppContext, VisualTestContext, point, px, size};

fn window(cx: &mut TestAppContext) -> (Entity<FennecWindow>, &mut VisualTestContext) {
    cx.update(gpui_base::init);
    let (app, cx) = cx.add_window_view(|window, cx| {
        let (_, receive) = async_channel::unbounded();
        let mut app = FennecWindow::build(receive, window, cx, false);
        // FEN-489: the pane opens on Sessions (the default, as on a first
        // launch); these look at it.
        app.side_tab = Default::default();
        app.projects = ["fennec", "website"]
            .map(|id| Project { id: id.into(), name: id.into(), key: "FEN".into(), needs_you: 2, ..Default::default() })
            .to_vec();
        app.requests.insert("fennec".into(), vec![request(1), request(2)]);
        app.requests.insert("website".into(), Vec::new());
        app.route = Some(Route::Project("fennec".into()));
        app
    });
    cx.simulate_resize(size(px(1200.0), px(800.0)));
    cx.run_until_parked();
    (app, cx)
}

fn request(number: u64) -> Request {
    Request {
        number,
        title: format!("Request {number}"),
        status: "working".into(),
        latest: Some(crate::board::Message { body: format!("Latest on {number}"), ..Default::default() }),
        ..Default::default()
    }
}

#[gpui::test]
fn usage_reset_controls_preserve_renewal_row_geometry(cx: &mut TestAppContext) {
    use super::usage_panel::Usage;
    use serde_json::json;
    let (app, cx) = window(cx);
    for width in [280, 360, 480] {
        let fixture = json!({"providers":[
            {"provider":"codex","name":"Codex","plan":"pro","account":"layout-test",
             "windows":[{"name":"7 days","left":99,"resets_at":"2099-12-09T00:00:00Z","span_secs":604800}]},
            {"provider":"claude","name":"Claude Code","plan":"ultra",
             "windows":[{"name":"7 days","left":99,"resets_at":"2099-12-09T00:00:00Z","span_secs":604800}]}
        ]});
        app.update(cx, |app, cx| {
            app.side_tab = super::SideTab::Usage;
            app.app_preferences.value.list_width = width;
            app.usage = Some(serde_json::from_value::<Usage>(fixture.clone()).unwrap());
            cx.notify();
        });
        cx.run_until_parked();
        let selectors = ["usage-reset-0-0-share", "usage-reset-0-0-bar", "usage-reset-0-0-renewal", "usage-reset-1-0-window"];
        let before = selectors.map(|selector| cx.debug_bounds(selector).unwrap());
        for count in [1, 3, 123] {
            let mut with_resets = fixture.clone();
            with_resets["providers"][0]["resets"] = json!({"count":count,"credit":"mock"});
            app.update(cx, |app, cx| {
                app.usage = Some(serde_json::from_value::<Usage>(with_resets).unwrap());
                cx.notify();
            });
            cx.run_until_parked();
            for (selector, original) in selectors.iter().zip(before) {
                let current = cx.debug_bounds(selector).unwrap();
                assert_eq!(current.top(), original.top(), "{selector}, width {width}");
                assert_eq!(current.bottom(), original.bottom(), "{selector}, width {width}");
            }
            let button = cx.debug_bounds("usage-use-reset-0").unwrap();
            let count = cx.debug_bounds("usage-reset-count-0").unwrap();
            let renewal = cx.debug_bounds("usage-reset-0-0-renewal").unwrap();
            let bar = cx.debug_bounds("usage-reset-0-0-bar").unwrap();
            assert!(button.top() >= bar.bottom());
            assert_eq!(button.top(), renewal.top());
            assert!(button.size.height <= renewal.size.height);
            assert_eq!(count.top(), renewal.top());
            assert!(count.right() < button.left());
            assert!(renewal.right() <= count.left());
            assert!(button.right() <= bar.right());
        }
    }
}

/// FEN-653: Z.ai's resets show in Codex's place and style (beside the
/// week's renewal, nothing moved) with no Reset button: they are spent on
/// Z.ai's own page.
#[gpui::test]
fn zai_reset_count_sits_beside_its_week_without_a_button(cx: &mut TestAppContext) {
    use super::usage_panel::Usage;
    use serde_json::json;
    let (app, cx) = window(cx);
    let fixture = json!({"providers":[
        {"provider":"zai","name":"Z.ai","plan":"max",
         "windows":[{"name":"5 hours","left":100,"span_secs":18000},
                    {"name":"7 days","left":0,"resets_at":"2099-12-09T00:00:00Z","span_secs":604800}]}
    ]});
    app.update(cx, |app, cx| {
        app.side_tab = super::SideTab::Usage;
        app.usage = Some(serde_json::from_value::<Usage>(fixture.clone()).unwrap());
        cx.notify();
    });
    cx.run_until_parked();
    let selectors = ["usage-reset-0-1-share", "usage-reset-0-1-bar", "usage-reset-0-1-renewal"];
    let before = selectors.map(|selector| cx.debug_bounds(selector).unwrap());
    let mut with_resets = fixture;
    with_resets["providers"][0]["resets"] = json!({"count":4});
    app.update(cx, |app, cx| {
        app.usage = Some(serde_json::from_value::<Usage>(with_resets).unwrap());
        cx.notify();
    });
    cx.run_until_parked();
    for (selector, original) in selectors.iter().zip(before) {
        let current = cx.debug_bounds(selector).unwrap();
        assert_eq!((current.top(), current.bottom()), (original.top(), original.bottom()), "{selector}");
    }
    let count = cx.debug_bounds("usage-reset-count-0").expect("Z.ai's count is shown");
    let renewal = cx.debug_bounds("usage-reset-0-1-renewal").unwrap();
    assert_eq!(count.top(), renewal.top());
    assert!(renewal.right() <= count.left());
    assert!(cx.debug_bounds("usage-use-reset-0").is_none(), "no Reset for Z.ai");
    assert!(cx.debug_bounds("usage-reset-count-0-5h").is_none());
}

#[gpui::test]
fn usage_reset_requires_confirmation_and_applies_mock_result(cx: &mut TestAppContext) {
    use super::usage_panel::Usage;
    use serde_json::json;
    let (app, cx) = window(cx);
    let before = json!({"providers":[
        {"provider":"codex","name":"Codex","plan":"pro","account":"reset-test",
         "resets":{"count":2,"credit":"first"},
         "windows":[{"name":"7 days","left":5,"span_secs":604800}]},
        {"provider":"claude","name":"Claude Code","plan":"ultra","account":"claude-test",
         "windows":[{"name":"7 days","left":50,"span_secs":604800}]}
    ]});
    app.update(cx, |app, cx| {
        app.side_tab = super::SideTab::Usage;
        app.board_scope = Some(crate::board::Scope::default());
        app.usage = Some(serde_json::from_value::<Usage>(before.clone()).unwrap());
        cx.notify();
    });
    cx.run_until_parked();
    assert!(cx.debug_bounds("usage-use-reset-1").is_none());
    assert!(cx.debug_bounds("usage-reset-confirm-0").is_none());
    let button = cx.debug_bounds("usage-use-reset-0").unwrap();
    cx.simulate_click(button.center(), Modifiers::default());
    cx.run_until_parked();
    assert!(cx.debug_bounds("usage-reset-confirm-0").is_some());
    let cancel = cx.debug_bounds("usage-reset-cancel-0").unwrap();
    cx.simulate_click(cancel.center(), Modifiers::default());
    cx.run_until_parked();
    assert!(cx.debug_bounds("usage-reset-confirm-0").is_none());
    cx.update(|_, cx| assert_eq!(app.read(cx).usage.as_ref().unwrap().providers[0].resets.as_ref().unwrap().count, 2));
    let mut after = before;
    after["providers"][0]["resets"] = json!({"count":1,"credit":"second"});
    after["providers"][0]["windows"][0]["left"] = json!(100);
    crate::board::test_board::set("/v1/usage/reset", json!({"code":"reset","usage":after}));
    cx.simulate_click(button.center(), Modifiers::default());
    cx.run_until_parked();
    let confirm = cx.debug_bounds("usage-reset-confirm-0").unwrap();
    cx.simulate_click(confirm.center(), Modifiers::default());
    cx.run_until_parked();
    cx.update(|_, cx| {
        let account = &app.read(cx).usage.as_ref().unwrap().providers[0];
        assert_eq!(account.resets.as_ref().unwrap().count, 1);
        assert_eq!(account.windows[0].left, 100.0);
    });
    crate::board::test_board::set("/v1/usage/reset", json!({"test_error":"offline"}));
    let button = cx.debug_bounds("usage-use-reset-0").unwrap();
    cx.simulate_click(button.center(), Modifiers::default());
    cx.run_until_parked();
    let confirm = cx.debug_bounds("usage-reset-confirm-0").unwrap();
    cx.simulate_click(confirm.center(), Modifiers::default());
    cx.run_until_parked();
    cx.update(|_, cx| assert_eq!(app.read(cx).usage.as_ref().unwrap().providers[0].resets.as_ref().unwrap().count, 1));
    assert!(cx.debug_bounds("usage-use-reset-0").is_some());
}

#[gpui::test]
fn three_panes_without_a_title_bar(cx: &mut TestAppContext) {
    let (_app, cx) = window(cx);
    assert!(cx.debug_bounds("titlebar").is_none(), "no title bar across the window");
    let rail = cx.debug_bounds("rail").expect("rail");
    assert_eq!(rail.left(), px(0.0));
    assert_eq!(rail.top(), px(0.0));
    assert_eq!(rail.size.width, px(RAIL_WIDTH));
    // FEN-304: no Terminal row; ⌘T still opens a shell. FEN-318: New
    // project is the + in the top row, no longer a row in the list.
    assert!(cx.debug_bounds("rail-terminal").is_none());
    let top = cx.debug_bounds("rail-top").expect("sidebar top row");
    let search = cx.debug_bounds("rail-search").expect("search button");
    let plus = cx.debug_bounds("rail-new-project").expect("new project button");
    assert_eq!(top.top(), px(0.0));
    assert!(search.left() > px(80.0), "right of the traffic lights");
    // FEN-749 (#3037): the top row keeps only search; New project's + sits
    // on the Projects label's row, at its right.
    assert!(search.right() <= rail.right() && plus.right() <= rail.right());
    assert!(plus.top() >= top.bottom(), "the + is below the top row");
    let projects = cx.debug_bounds("side-group-projects").expect("Projects label");
    assert!(plus.top() < projects.bottom() && plus.bottom() > projects.top(), "on the Projects label's row");
    let fennec = cx.debug_bounds("rail-project-fennec").expect("project row");
    let website = cx.debug_bounds("rail-project-website").expect("project row");
    assert!(fennec.top() >= top.bottom() && fennec.bottom() <= website.top());
    // Who is signed in at the foot, Settings at its right.
    let footer = cx.debug_bounds("rail-footer").expect("sidebar foot");
    let settings = cx.debug_bounds("rail-settings").expect("settings button");
    assert_eq!(footer.bottom(), px(800.0));
    assert!(settings.right() <= rail.right() && settings.top() >= footer.top());
    // The channel in the middle, flush with the window from the very top.
    let panel = cx.debug_bounds("main-panel").expect("content panel");
    assert_eq!(panel.left(), px(RAIL_WIDTH));
    assert_eq!(panel.top(), px(0.0));
    assert_eq!(panel.right(), px(1200.0));
    assert_eq!(panel.bottom(), px(800.0));
    let column = cx.debug_bounds("list-column").expect("details pane");
    // Nothing floats over the channel's messages (the user removed the
    // project's label).
    assert!(cx.debug_bounds("channel-label").is_none());
    // The details pane on the right, from the top, with its own controls
    // and the Sessions / Ingestions segment (no longer in a title bar).
    assert_eq!(column.right(), px(1200.0));
    assert_eq!(column.top(), px(0.0));
    for id in ["side-close", "side-settings"] {
        let button = cx.debug_bounds(id).expect(id);
        assert!(button.left() >= column.left() && button.top() < px(46.0), "{id} in the pane's top row");
    }
    // The pane starts with the tabs, right under its top row: no large
    // icon or name (the channel's label names the project).
    let tab = cx.debug_bounds("tab-wakeups").expect("Activities tab");
    assert!(tab.top() >= px(46.0) && tab.top() < px(60.0), "tabs right under the top row");
    assert!(tab.right() <= column.right());
    // The channel's box: + at its left, send at its right.
    let attach = cx.debug_bounds("main-attach").expect("attach button");
    let send = cx.debug_bounds("main-send").expect("send button");
    let input = cx.debug_bounds("main-input").expect("message box");
    assert!(attach.right() <= input.left() && input.right() <= send.left());
    assert!(cx.debug_bounds("new-request").is_none());
}

/// FEN-318: × closes the details pane, giving the channel the width; the
/// button at the channel's top right brings it back.
#[gpui::test]
fn the_details_pane_closes_and_opens(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    assert!(cx.debug_bounds("side-open").is_none());
    let close = cx.debug_bounds("side-close").unwrap();
    cx.simulate_click(close.center(), Modifiers::default());
    cx.run_until_parked();
    assert!(cx.debug_bounds("list-column").is_none());
    app.read_with(cx, |app, _| assert!(app.side_hidden));
    let open = cx.debug_bounds("side-open").expect("reopen button");
    assert!(open.right() <= px(1200.0) && open.top() < px(46.0));
    cx.simulate_click(open.center(), Modifiers::default());
    cx.run_until_parked();
    assert!(cx.debug_bounds("list-column").is_some());
    app.read_with(cx, |app, _| assert!(!app.side_hidden));
}

/// FEN-318: search is a button in the sidebar's top row; it (and ⌘K) shows
/// the field with the cursor in it, and a query filters the projects.
#[gpui::test]
fn sidebar_search_shows_its_field_and_filters_projects(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    assert!(cx.debug_bounds("rail-search-field").is_none());
    let search = cx.debug_bounds("rail-search").unwrap();
    cx.simulate_click(search.center(), Modifiers::default());
    cx.run_until_parked();
    assert!(cx.debug_bounds("rail-search-field").is_some());
    cx.update(|window, cx| {
        let app = app.read(cx);
        assert!(app.search.read(cx).focus_handle(cx).is_focused(window));
    });
    cx.update(|window, cx| {
        let search = app.read(cx).search.clone();
        search.update(cx, |s, cx| s.set_value("webs", window, cx));
    });
    cx.run_until_parked();
    assert!(cx.debug_bounds("rail-project-website").is_some());
    assert!(cx.debug_bounds("rail-project-fennec").is_none());
}

/// FEN-675: without the mouse, ⌘K, a few letters and Enter open the
/// project the search keeps first, with the cursor in its message box.
#[gpui::test]
fn enter_in_search_opens_the_first_project_it_keeps(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    cx.update(|window, cx| app.update(cx, |app, cx| app.focus_search(window, cx)));
    cx.run_until_parked();
    cx.simulate_input("webs");
    cx.simulate_keystrokes("enter");
    cx.run_until_parked();
    app.read_with(cx, |app, _| assert!(app.route == Some(Route::Project("website".into()))));
    assert!(cx.debug_bounds("rail-search-field").is_none(), "the search closes");
    cx.update(|window, cx| {
        let app = app.read(cx);
        assert!(app.search.read(cx).value().is_empty());
        assert!(app.main.input.read(cx).focus_handle(cx).is_focused(window));
    });
    // Nothing kept: Enter stays put.
    cx.update(|window, cx| app.update(cx, |app, cx| app.focus_search(window, cx)));
    cx.simulate_input("nothing like it");
    cx.simulate_keystrokes("enter");
    cx.run_until_parked();
    app.read_with(cx, |app, _| assert!(app.route == Some(Route::Project("website".into()))));
}

/// FEN-675: Esc in search clears it; Esc again closes the empty field and
/// gives the cursor back to the message box (it used to stay there).
#[gpui::test]
fn escape_clears_the_search_then_closes_it(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    cx.update(|window, cx| app.update(cx, |app, cx| app.focus_search(window, cx)));
    cx.run_until_parked();
    cx.simulate_input("webs");
    cx.simulate_keystrokes("escape");
    cx.run_until_parked();
    cx.update(|_, cx| assert!(app.read(cx).search.read(cx).value().is_empty()));
    assert!(cx.debug_bounds("rail-search-field").is_some(), "the first Esc only clears");
    cx.simulate_keystrokes("escape");
    cx.run_until_parked();
    assert!(cx.debug_bounds("rail-search-field").is_none());
    cx.update(|window, cx| {
        let app = app.read(cx);
        assert!(app.main.input.read(cx).focus_handle(cx).is_focused(window));
    });
    app.read_with(cx, |app, _| assert!(app.route == Some(Route::Project("fennec".into()))));
}

/// FEN-675: Esc leaves Settings and a project's settings the way their back
/// arrow does.
#[gpui::test]
fn escape_leaves_settings_like_its_back_arrow(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    cx.update(|window, cx| app.update(cx, |app, cx| app.open_app_settings(window, cx)));
    cx.run_until_parked();
    app.read_with(cx, |app, _| assert!(app.route == Some(Route::AppSettings)));
    cx.simulate_keystrokes("escape");
    cx.run_until_parked();
    app.read_with(cx, |app, _| assert!(app.route == Some(Route::Project("fennec".into()))));
    cx.update(|window, cx| {
        app.update(cx, |app, cx| {
            app.go(Route::Settings("website".into(), crate::project_settings::Tab::General), window, cx);
            app.focus.focus(window, cx);
        })
    });
    cx.run_until_parked();
    cx.simulate_keystrokes("escape");
    cx.run_until_parked();
    app.read_with(cx, |app, _| assert!(app.route == Some(Route::Project("website".into()))));
}

#[gpui::test]
fn clicking_a_rail_project_switches_to_it(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    let website = cx.debug_bounds("rail-project-website").unwrap();
    cx.simulate_click(website.center(), Modifiers::default());
    cx.run_until_parked();
    app.read_with(cx, |app, _| assert!(app.route == Some(Route::Project("website".into()))));
}

/// FEN-316: the owner agent files threads, so ⌘N lands in its channel's box.
#[gpui::test]
fn cmd_n_focuses_the_channel_box(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    cx.update(|window, cx| app.update(cx, |app, cx| app.focus_new_request(window, cx)));
    cx.run_until_parked();
    cx.update(|window, cx| {
        let app = app.read(cx);
        assert!(app.main.input.read(cx).focus_handle(cx).is_focused(window));
    });
}

/// FEN-318: while the owner agent works, a typing bubble (three dots) sits
/// on its side under the last message; it goes once the reply is in.
#[gpui::test]
fn a_typing_bubble_shows_while_the_owner_agent_works(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    assert!(cx.debug_bounds("main-typing").is_none());
    app.update(cx, |app, cx| {
        app.main.channel.working = true;
        cx.notify();
    });
    cx.run_until_parked();
    let typing = cx.debug_bounds("main-typing").expect("typing bubble");
    let input = cx.debug_bounds("main-input").unwrap();
    assert!(typing.left() < px(RAIL_WIDTH + 40.0), "on the owner agent's side");
    assert!(typing.bottom() <= input.top());
    app.update(cx, |app, cx| {
        app.main.channel.working = false;
        cx.notify();
    });
    cx.run_until_parked();
    assert!(cx.debug_bounds("main-typing").is_none());
}

/// FEN-318: hovering a Sessions card shows its whole latest message in a
/// panel left of the right column. FEN-400: it goes in the same frame the
/// pointer leaves the card, with no close delay, even onto the panel.
#[gpui::test]
fn hovering_a_card_shows_its_whole_summary_beside_the_column(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    app.update(cx, |app, cx| {
        app.side_tab = super::SideTab::Wakeups;
        cx.notify();
    });
    cx.run_until_parked();
    assert!(cx.debug_bounds("session-card-summary").is_none());
    let card = cx.debug_bounds("session-card-1").expect("card");
    let column = cx.debug_bounds("list-column").unwrap();
    cx.simulate_mouse_move(card.center(), None, Modifiers::default());
    cx.run_until_parked();
    let panel = cx.debug_bounds("session-card-summary").expect("summary panel");
    assert!(panel.right() <= column.left(), "nothing of the column is covered");
    assert!(panel.left() >= px(RAIL_WIDTH), "inside the channel area");
    assert!(panel.top() <= card.center().y && card.center().y <= panel.bottom());
    // Off the card (here onto the panel): gone at once, no clock advanced.
    cx.simulate_mouse_move(panel.center(), None, Modifiers::default());
    cx.run_until_parked();
    assert!(cx.debug_bounds("session-card-summary").is_none(), "hidden as soon as the pointer leaves the card");
    // Back on the card: shown again.
    cx.simulate_mouse_move(card.center(), None, Modifiers::default());
    cx.run_until_parked();
    assert!(cx.debug_bounds("session-card-summary").is_some());
    cx.simulate_mouse_move(gpui::point(px(RAIL_WIDTH + 20.0), px(780.0)), None, Modifiers::default());
    cx.run_until_parked();
    assert!(cx.debug_bounds("session-card-summary").is_none());
}

/// FEN-581: a card that leaves the list (or moves) under a still pointer
/// sends no "pointer left". The first launch showed old rows, the real list
/// replaced them, and the old card's summary stayed over the channel.
#[gpui::test]
fn the_summary_goes_when_its_card_leaves_the_list(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    app.update(cx, |app, cx| {
        app.side_tab = super::SideTab::Wakeups;
        cx.notify();
    });
    cx.run_until_parked();
    let card = cx.debug_bounds("session-card-1").expect("card");
    cx.simulate_mouse_move(card.center(), None, Modifiers::default());
    cx.run_until_parked();
    assert!(cx.debug_bounds("session-card-summary").is_some());
    app.update(cx, |app, cx| {
        for requests in app.requests.values_mut() {
            requests.retain(|r| r.number != 1);
        }
        cx.notify();
    });
    cx.run_until_parked();
    assert!(cx.debug_bounds("session-card-summary").is_none(), "its summary went with it");
}

/// FEN-581: "Offline" comes and goes with the board's sync. Above the
/// tabs it pushed them down each time, so clicks aimed at a tab missed.
#[gpui::test]
fn the_offline_badge_does_not_move_the_tabs(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    let head = cx.debug_bounds("side-head").expect("tabs");
    assert!(cx.debug_bounds("offline-badge").is_none());
    app.update(cx, |app, cx| {
        for p in &mut app.projects {
            p.sync_status = "offline".into();
        }
        cx.notify();
    });
    cx.run_until_parked();
    let badge = cx.debug_bounds("offline-badge").expect("offline badge");
    assert_eq!(cx.debug_bounds("side-head").unwrap(), head, "the tabs didn't move");
    assert!(badge.bottom() <= head.top(), "in the row above the tabs");
}

/// FEN-472 (#699): what is left of the subscriptions is a tab of its own,
/// Usages, last after Monitors (FEN-926 replaced Triggers with Activities):
/// bars until its first read, then a row per readable account; the other
/// tabs don't show it.
#[gpui::test]
fn subscription_usage_is_a_tab_of_its_own(cx: &mut TestAppContext) {
    use super::usage_panel::{ProviderUsage, Usage, UsageWindow};
    let (app, cx) = window(cx);
    assert!(cx.debug_bounds("usage").is_none(), "not under Sessions");
    let monitors = cx.debug_bounds("tab-monitors").expect("Monitors tab");
    let tab = cx.debug_bounds("tab-usage").expect("Usages tab");
    assert!(monitors.right() <= tab.left() && (monitors.top() - tab.top()).abs() < px(1.0), "after Monitors, in the same row");
    cx.simulate_click(tab.center(), Modifiers::default());
    cx.run_until_parked();
    cx.update(|_, cx| assert_eq!(app.read(cx).side_tab, super::SideTab::Usage));
    // Bars until the first read; this test's board has no /v1/usage, so
    // the read fails and says so instead of keeping the bars.
    assert!(cx.debug_bounds("usage").is_some());
    assert!(cx.debug_bounds("usage-skeleton").is_some() || cx.debug_bounds("load-failed").is_some());
    let usage = Usage {
        providers: vec![
            ProviderUsage {
                provider: "claude".into(),
                name: "Claude Code".into(),
                windows: vec![UsageWindow { name: "7 days".into(), used: 83.0, left: 17.0, resets_at: "2026-12-03T10:00:00Z".into(), span_secs: 604_800, aside: false }],
                ..Default::default()
            },
            ProviderUsage {
                provider: "codex".into(),
                name: "Codex".into(),
                windows: vec![UsageWindow { name: "7 days".into(), used: 0.0, left: 100.0, resets_at: "2026-12-08T03:05:53Z".into(), span_secs: 604_800, aside: false }],
                ..Default::default()
            },
            ProviderUsage { provider: "grok".into(), name: "Grok".into(), error: "signed out".into(), ..Default::default() },
        ],
        ..Default::default()
    };
    app.update(cx, |app, cx| {
        app.usage = Some(usage);
        cx.notify();
    });
    cx.run_until_parked();
    let head = cx.debug_bounds("side-head").expect("tabs");
    let pane = cx.debug_bounds("side-scroll").expect("scroll viewport");
    let first = cx.debug_bounds("usage-row-0").expect("Claude's row");
    let second = cx.debug_bounds("usage-row-1").expect("Codex's row");
    assert_eq!(tab.bottom() + px(super::SIDE_LIST_TOP), head.bottom());
    assert_eq!(head.bottom(), pane.top());
    assert_eq!(first.top(), pane.top(), "the fixed head owns the gap above Usages");
    assert!(first.bottom() <= second.top(), "rows under the tabs");
    // #719: a signed-out account is a row of its own, after the others.
    let grok = cx.debug_bounds("usage-row-2").expect("Grok's row");
    assert!(second.bottom() <= grok.top());
    assert!(cx.debug_bounds("usage-unavailable-2").is_some(), "unavailable label shown for unreadable provider");
    assert!(cx.debug_bounds("usage-unavailable-0").is_none());
    assert!(cx.debug_bounds("usage-row-3").is_none());
    assert!(cx.debug_bounds("usage-skeleton").is_none());
    assert!(cx.debug_bounds("usage-footer").is_none(), "no block pinned under the tabs");

    app.update(cx, |app, cx| {
        app.usage = Some(Usage::default());
        cx.notify();
    });
    cx.run_until_parked();
    let empty = cx.debug_bounds("no-usage").expect("one line when nothing reads");
    // FEN-653: the line ends where subscriptions come from, on the same line.
    let sign_in = cx.debug_bounds("usage-sign-in").expect("points to signing in an agent");
    assert!(sign_in.top() >= empty.top() && sign_in.bottom() <= empty.bottom());

    // Back on Monitors it is gone.
    cx.simulate_click(monitors.center(), Modifiers::default());
    cx.run_until_parked();
    assert!(cx.debug_bounds("usage").is_none());
}

/// FEN-926 (#4317), FEN-1322: the tabs read Activities, Monitors, Usages, in
/// one row,
/// and the pane opens on Activities.
#[gpui::test]
fn the_pane_opens_on_activities_first_of_its_tabs(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    cx.update(|_, cx| assert_eq!(app.read(cx).side_tab, super::SideTab::Wakeups));
    assert!(cx.debug_bounds("monitors").is_none(), "not Monitors");
    assert!(cx.debug_bounds("tab-sessions").is_none());
    let tabs = ["tab-wakeups", "tab-monitors", "tab-usage"].map(|id| cx.debug_bounds(id).expect(id));
    for pair in tabs.windows(2) {
        assert!(pair[0].right() <= pair[1].left() && (pair[0].top() - pair[1].top()).abs() < px(1.0), "in order, in one row");
        assert!((pair[1].left() - pair[0].right() - px(super::project_panel::SIDE_TAB_GAP)).abs() < px(1.0), "tab gap preserved");
    }
    // FEN-555 (#1392): lock right-sidebar tab typography and spacing so adding
    // content never silently shrinks the segment tabs.
    assert_eq!(super::project_panel::SIDE_TAB_FONT_SIZE, 13.0);
    assert_eq!(super::project_panel::SIDE_TAB_PX, 11.0);
    assert_eq!(super::project_panel::SIDE_TAB_HEIGHT, 26.0);
    assert_eq!(super::project_panel::SIDE_TAB_GAP, 4.0);
    for tab in tabs {
        assert!((tab.size.height - px(26.0)).abs() < px(1.0), "tab height stays 26 px");
    }
}

/// The gap below the tabs belongs to the fixed head, not Sessions' scrolling
/// first group, and later groups keep their original spacing.
#[gpui::test]
fn sessions_keep_the_tab_gap_when_scrolled(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    app.update(cx, |app, cx| {
        app.side_tab = super::SideTab::Wakeups;
        app.requests.insert("fennec".into(), (1..=40).map(request).collect());
        cx.notify();
    });
    cx.run_until_parked();
    let head = cx.debug_bounds("side-head").expect("fixed head");
    let pane = cx.debug_bounds("side-scroll").expect("scroll viewport");
    let tab = cx.debug_bounds("tab-wakeups").expect("Activities tab");
    let first = cx.debug_bounds("side-group-working").expect("first group");
    assert_eq!(tab.bottom() + px(super::SIDE_LIST_TOP), head.bottom());
    assert_eq!(head.bottom(), pane.top());
    assert!(first.top() >= pane.top());
    app.update(cx, |app, cx| {
        app.list_scroll.set_offset(point(px(0.0), px(-120.0)));
        cx.notify();
    });
    cx.run_until_parked();
    assert_eq!(cx.debug_bounds("side-head").unwrap(), head);
    assert_eq!(cx.debug_bounds("side-scroll").unwrap(), pane);
    assert_eq!(cx.debug_bounds("side-group-working").unwrap().top(), first.top() - px(120.0));
}

/// FEN-926 (#4317): the pick is kept under a new key (`side_pane_v2`), so a
/// window saved while Sessions was the default (`side_pane`) opens on
/// Activities once; after that the person's pick is remembered.
#[test]
fn a_saved_pick_from_before_opens_on_activities_once() {
    use super::local_state::Saved;
    use super::SideTab;
    let old: Saved = serde_json::from_str(r#"{"side_pane": "sessions"}"#).unwrap();
    assert_eq!(old.side_tab, SideTab::Wakeups);
    let threads: Saved = serde_json::from_str(r#"{"side_pane_v2": "sessions"}"#).unwrap();
    assert_eq!(threads.side_tab, SideTab::Wakeups);
    let picked = Saved { side_tab: SideTab::Monitors, ..Default::default() };
    let again: Saved = serde_json::from_str(&serde_json::to_string(&picked).unwrap()).unwrap();
    assert_eq!(again.side_tab, SideTab::Monitors);
    // FEN-1322: Monitors took Roadmap's place; a window saved on Roadmap
    // (with its folded items) still loads, and opens on Monitors.
    let roadmap: Saved = serde_json::from_str(r#"{"side_pane_v2": "agenda", "agenda_open": {"fennec": ["Working/a"]}}"#).unwrap();
    assert_eq!(roadmap.side_tab, SideTab::Monitors);
}
