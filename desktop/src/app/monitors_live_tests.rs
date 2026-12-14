//! FEN-1322: the pane's Monitors tab: the workspace's declared monitors read
//! when the tab shows, one row each, and a row's delete stopping its monitor
//! in the cloud and taking it off the list.

use super::request_attachments::main_draft;
use super::{FennecWindow, Route, SideTab};
use crate::board::{test_board, MainChannel, MainMessage, Project};
use gpui::{px, size, Entity, TestAppContext, VisualTestContext};
use serde_json::json;

const PROJECT: &str = "fen1322-monitors";

/// Two declared monitors (one failing) and a built-in routine, as the
/// board lists them.
fn feed() -> serde_json::Value {
    json!({
        "ingestions": [
            {"builtin": true, "name": "board-patrol", "title": "Task recovery", "health": "ok", "cadence": 60_000_000_000u64},
            {"name": "ci-main", "title": "CI on main", "health": "ok", "cadence": 600_000_000_000u64,
                "last": {"at": "2026-12-11T02:30:00Z", "ok": true}},
            {"name": "sentry", "title": "Sentry errors", "health": "degraded", "reason": "sign-in expired", "cadence": 3_600_000_000_000u64,
                "last": {"at": "2026-12-11T02:00:00Z", "ok": false, "error": "401"}},
        ],
        "ledger": {"ci-main": {"fired": 3, "last_fired": "2026-12-10T10:05:00Z"}},
        "faces": {
            "ci-main": {"what": "Fires when a build on main fails", "state": "active"},
            "sentry": {"what": "Fires on a new production error", "state": "active"},
        },
    })
}

pub(super) fn window_with<'a>(cx: &'a mut TestAppContext, project: &'static str, feed: serde_json::Value) -> (Entity<FennecWindow>, &'a mut VisualTestContext) {
    cx.update(gpui_base::init);
    test_board::set(&format!("/v1/projects/{project}/ingestions"), feed);
    let (app, cx) = cx.add_window_view(move |window, cx| {
        let (_, receive) = async_channel::unbounded();
        let mut app = FennecWindow::build(receive, window, cx, false);
        app.side_tab = SideTab::Monitors;
        app.projects = vec![Project { id: project.into(), name: "Fennec".into(), key: "FEN".into(), ..Default::default() }];
        app.requests.insert(project.into(), Vec::new());
        app.route = Some(Route::Project(project.into()));
        app.main.switch_channel(main_draft(project), window, cx);
        app.main.project = Some(project.into());
        app.main.polling = Some(project.into());
        let message = MainMessage { id: 1, agent: true, author: "owner agent".into(), at: "2026-12-11T02:50:00Z".into(), body: "Message 1".into(), ..Default::default() };
        app.show_main(MainChannel { messages: vec![message], handled: Some(1), next: 2, ..Default::default() }, false, cx);
        app
    });
    cx.simulate_resize(size(px(1200.0), px(800.0)));
    cx.run_until_parked();
    (app, cx)
}

#[gpui::test]
fn the_tab_lists_the_declared_monitors(cx: &mut TestAppContext) {
    let (app, cx) = window_with(cx, PROJECT, feed());
    cx.update(|_, cx| assert_eq!(app.read(cx).side_tab, SideTab::Monitors));
    assert!(cx.debug_bounds("tab-monitors").is_some());
    assert!(cx.debug_bounds("monitors").is_some(), "the monitors are read when the channel shows");
    let first = cx.debug_bounds("monitor-row-0").expect("CI on main");
    let second = cx.debug_bounds("monitor-row-1").expect("Sentry errors");
    assert!(first.bottom() <= second.top(), "one row under the other");
    assert!(cx.debug_bounds("monitor-row-2").is_none(), "the built-in routine is not listed");
    for (row, more) in [("monitor-row-0", "monitor-more-0"), ("monitor-row-1", "monitor-more-1")] {
        let row = cx.debug_bounds(row).unwrap();
        let more = cx.debug_bounds(more).expect("each row has its more button");
        assert!(more.top() >= row.top() && more.bottom() <= row.bottom() && more.right() <= row.right());
    }
    assert!(cx.debug_bounds("monitor-delete-0").is_none(), "no trash button on the row");
    assert!(cx.debug_bounds("monitors-empty").is_none());
}

#[gpui::test]
fn no_monitors_is_one_line(cx: &mut TestAppContext) {
    let builtin_only = json!({"ingestions": [{"builtin": true, "name": "board-patrol", "title": "Task recovery", "health": "ok"}]});
    let (_, cx) = window_with(cx, "fen1322-empty", builtin_only);
    assert!(cx.debug_bounds("monitors-empty").is_some());
    assert!(cx.debug_bounds("monitor-row-0").is_none());
    assert!(cx.debug_bounds("monitors-skeleton").is_none());
}

#[gpui::test]
fn deleting_a_monitor_stops_it_and_takes_it_off_the_list(cx: &mut TestAppContext) {
    let project = "fen1322-delete";
    let (app, cx) = window_with(cx, project, feed());
    assert!(cx.debug_bounds("monitor-row-1").is_some());
    // The cloud stops it, and no longer lists it.
    test_board::set(&format!("/v1/projects/{project}/ingestions/ci-main/stop"), json!({"stopped": true}));
    let mut after = feed();
    after["ingestions"].as_array_mut().unwrap().remove(1);
    test_board::set(&format!("/v1/projects/{project}/ingestions"), after);
    cx.update(|_, cx| app.update(cx, |app, cx| app.remove_monitor(project.into(), "ci-main".into(), cx)));
    cx.run_until_parked();
    cx.update(|_, cx| {
        let names: Vec<String> = app.read(cx).monitors[project].feed.as_ref().unwrap().monitors.iter().map(|m| m.name.clone()).collect();
        assert_eq!(names, ["board-patrol", "sentry"]);
    });
    assert!(cx.debug_bounds("monitor-row-0").is_some(), "Sentry errors stays");
    assert!(cx.debug_bounds("monitor-row-1").is_none(), "the deleted one is gone");
}

/// A delete the cloud refuses leaves the row where it was.
#[gpui::test]
fn a_failed_delete_keeps_the_monitor(cx: &mut TestAppContext) {
    let project = "fen1322-delete-failed";
    let (app, cx) = window_with(cx, project, feed());
    test_board::set(&format!("/v1/projects/{project}/ingestions/ci-main/stop"), json!({"test_error": "board unavailable"}));
    cx.update(|_, cx| app.update(cx, |app, cx| app.remove_monitor(project.into(), "ci-main".into(), cx)));
    cx.run_until_parked();
    cx.update(|_, cx| assert_eq!(app.read(cx).monitors[project].feed.as_ref().unwrap().monitors.len(), 3));
    assert!(cx.debug_bounds("monitor-row-1").is_some());
}

/// Delete sits in the row's "…" menu (and its right-click), not on the row.
#[gpui::test]
fn a_rows_more_button_opens_a_menu_with_delete(cx: &mut TestAppContext) {
    let (app, cx) = window_with(cx, "fen1322-menu", feed());
    cx.update(|_, cx| assert!(app.read(cx).context_menu_labels().is_empty()));
    let more = cx.debug_bounds("monitor-more-1").expect("Sentry errors has its more button");
    cx.simulate_mouse_down(more.center(), gpui::MouseButton::Left, gpui::Modifiers::default());
    cx.run_until_parked();
    cx.update(|_, cx| assert_eq!(app.read(cx).context_menu_labels(), ["monitor_delete"]));
    cx.update(|_, cx| assert_eq!(app.read(cx).monitors["fen1322-menu"].feed.as_ref().unwrap().monitors.len(), 3, "opening the menu deletes nothing"));
}
