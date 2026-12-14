//! FEN-366: quote replies. Reply on a message's hover tray puts its quote
//! above the box (Esc or × drops it); a sent reply draws the quote above
//! its bubble, and a click on it goes back to the original and lights it
//! (FEN-432, `seek_tests`).

use super::super::request_attachments::main_draft;
use super::super::{FennecWindow, Route};
use crate::board::{MainChannel, MainMessage, MainQuote, Project};
use gpui::{px, size, Entity, Focusable, Modifiers, MouseButton, TestAppContext, VisualTestContext};

fn message(id: u64, agent: bool) -> MainMessage {
    MainMessage {
        id,
        agent,
        author: if agent { "owner agent" } else { "jordanlee" }.into(),
        at: "2026-12-01T03:00:00Z".into(),
        body: format!("Message {id}"),
        ..Default::default()
    }
}

/// A loaded channel of 40 messages, the last one quoting message 3, at the
/// bottom. No board scope, so nothing polls or posts.
fn window(cx: &mut TestAppContext) -> (Entity<FennecWindow>, &mut VisualTestContext) {
    cx.update(gpui_base::init);
    let (app, cx) = cx.add_window_view(|window, cx| {
        let (_, receive) = async_channel::unbounded();
        let mut app = FennecWindow::build(receive, window, cx, false);
        app.board_scope = None;
        app.projects = vec![Project { id: "alpha".into(), name: "alpha".into(), key: "AL".into(), ..Default::default() }];
        app.route = Some(Route::Project("alpha".into()));
        app.main.switch_channel(main_draft("alpha"), window, cx);
        app.main.project = Some("alpha".into());
        app.main.polling = Some("alpha".into());
        let mut messages: Vec<MainMessage> = (1..=40).map(|id| message(id, id % 2 == 0)).collect();
        messages[39].quote = Some(MainQuote::of(&messages[2]));
        let channel = MainChannel { messages, handled: Some(40), next: 41, ..Default::default() };
        app.show_main(channel, false, cx);
        app
    });
    cx.simulate_resize(size(px(1200.0), px(800.0)));
    cx.run_until_parked();
    app.update(cx, |app, cx| {
        app.main.scroll.scroll_to_bottom();
        cx.notify();
    });
    cx.run_until_parked();
    (app, cx)
}

fn click(cx: &mut VisualTestContext, selector: &'static str) {
    let at = cx.debug_bounds(selector).unwrap_or_else(|| panic!("{selector} drawn")).center();
    cx.simulate_click(at, Modifiers::none());
    cx.run_until_parked();
}

#[gpui::test]
fn reply_quotes_the_message_above_the_box_and_esc_drops_it(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    assert!(cx.debug_bounds("main-tray-39").is_some(), "every message has its tray");
    assert!(cx.debug_bounds("main-reply-quote").is_none());
    click(cx, "main-reply-39");
    let replying = app.read_with(cx, |app, _| app.main.replying.clone());
    assert_eq!(replying.map(|q| (q.id, q.body)), Some((39, "Message 39".to_owned())));
    assert!(cx.debug_bounds("main-reply-quote").is_some(), "the quote shows above the box");
    app.update(cx, |_, cx| cx.notify());
    cx.run_until_parked();
    let (offset, max) = app.read_with(cx, |app, _| (app.main.scroll.offset().y, app.main.scroll.max_offset().y));
    assert_eq!(offset, -max, "the list stays at the bottom as the box grows");
    let focused = app.update_in(cx, |app, window, cx| app.main.input.read(cx).focus_handle(cx).is_focused(window));
    assert!(focused, "the cursor goes to the box");
    cx.simulate_keystrokes("escape");
    cx.run_until_parked();
    assert!(app.read_with(cx, |app, _| app.main.replying.is_none()), "Esc cancels the reply");
    assert!(cx.debug_bounds("main-reply-quote").is_none());
    // The × does too.
    click(cx, "main-reply-38");
    // FEN-428: the box eases taller; the quote's × shows once it is there.
    std::thread::sleep(super::grow::DURATION + std::time::Duration::from_millis(50));
    app.update(cx, |_, cx| cx.notify());
    cx.run_until_parked();
    app.update(cx, |_, cx| cx.notify());
    cx.run_until_parked();
    click(cx, "main-reply-cancel");
    assert!(app.read_with(cx, |app, _| app.main.replying.is_none()), "× cancels the reply");
}

#[gpui::test]
fn the_menu_offers_reply_and_copy(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    let at = cx.debug_bounds("main-message-40").expect("message 40 drawn").center();
    cx.simulate_mouse_down(at, MouseButton::Right, Modifiers::none());
    cx.simulate_mouse_up(at, MouseButton::Right, Modifiers::none());
    cx.run_until_parked();
    assert!(cx.debug_bounds("message-context-menu").is_some(), "right-click opens the message menu");
    assert!(cx.debug_bounds("message-menu-item-1").is_some(), "Reply and Copy");
    let at = cx.debug_bounds("message-menu-item-0").unwrap().center();
    cx.simulate_mouse_down(at, MouseButton::Left, Modifiers::none());
    cx.run_until_parked();
    assert_eq!(app.read_with(cx, |app, _| app.main.replying.as_ref().map(|q| q.id)), Some(40));
}

#[gpui::test]
fn every_channel_card_uses_the_message_menu(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    let cases = [
        serde_json::json!({"agent": false}),
        serde_json::json!({"agent": true}),
        serde_json::json!({"agent": true, "form": {"kind": "task", "state": "pending"}}),
        serde_json::json!({"agent": true, "form": {"kind": "task", "state": "submitted"}}),
        serde_json::json!({"agent": true, "form": {"kind": "decision", "state": "pending"}}),
        serde_json::json!({"agent": true, "form": {"kind": "form", "state": "pending", "fields": [{"id": "choice", "kind": "single", "label": "Choose", "options": [{"id": "one", "label": "One"}]}]}}),
        serde_json::json!({"agent": true, "computer": {"id": "test", "state": "active"}}),
        serde_json::json!({"agent": true, "computer": {"id": "test", "state": "done"}}),
        serde_json::json!({"system": true, "event": {"number": 1, "title": "Event", "status": "review"}}),
        serde_json::json!({"agent": true, "proposal": {"action": "create", "state": "pending"}}),
        serde_json::json!({"agent": true, "proposal": {"action": "request", "state": "pending"}}),
        serde_json::json!({"agent": true, "reviews": [1]}),
    ];
    for mut value in cases {
        value["id"] = 41.into();
        value["body"] = "**Message** [link](https://example.com)".into();
        let message: MainMessage = serde_json::from_value(value.clone()).unwrap();
        let live_computer = message.computer.as_ref().is_some_and(|computer| computer.state == "active");
        app.update(cx, |app, cx| {
            app.context_menu = None;
            app.main.channel.messages = vec![message];
            app.main.scroll.scroll_to_bottom();
            cx.notify();
        });
        cx.run_until_parked();
        let at = cx.debug_bounds("main-message-41").expect("card drawn").center();
        cx.simulate_mouse_down(at, MouseButton::Right, Modifiers::none());
        cx.simulate_mouse_up(at, MouseButton::Right, Modifiers::none());
        cx.run_until_parked();
        assert_eq!(app.read_with(cx, |app, _| app.message_menu_open()), Some(41), "{value}");
        assert_eq!(app.read_with(cx, |app, _| app.context_menu_labels()), ["main_quote_reply", "context_copy_text", "context_copy_link"]);
        if live_computer {
            assert!(cx.debug_bounds("computer-frame-test").is_some(), "opening the menu preserves the computer canvas");
        }
        let copy = cx.debug_bounds("message-menu-item-1").unwrap().center();
        cx.simulate_mouse_down(copy, MouseButton::Left, Modifiers::none());
        if live_computer {
            assert!(!app.read_with(cx, |app, _| app.covers_inline_computers()), "the dismissing menu keeps the computer visible");
        }
        cx.run_until_parked();
        if live_computer {
            assert!(cx.debug_bounds("computer-frame-test").is_some(), "closing the menu preserves the computer canvas");
        }
        cx.update(|_, cx| assert_eq!(cx.read_from_clipboard().unwrap().text().unwrap(), "Message link"));
    }
}

#[gpui::test]
fn a_quote_jumps_back_to_the_original_and_lights_it(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    assert!(cx.debug_bounds("main-quote-40").is_some(), "the reply draws its quote");
    let offset = app.read_with(cx, |app, _| app.main.scroll.offset().y);
    click(cx, "main-quote-40");
    // FEN-432: it glides there; wait it out.
    std::thread::sleep(super::super::motion::SEEK);
    for _ in 0..3 {
        app.update(cx, |_, cx| cx.notify());
        cx.run_until_parked();
    }
    let (lit, moved) = app.read_with(cx, |app, _| (app.main.seek.get().map(|s| s.id), app.main.scroll.offset().y));
    assert_eq!(lit, Some(3), "the original is lit");
    assert!(moved > offset, "the list scrolled up to it: {offset:?} -> {moved:?}");
    let list = app.read_with(cx, |app, _| app.main.scroll.bounds());
    let original = cx.debug_bounds("main-message-3").expect("message 3 drawn");
    assert!(original.top() >= list.top() && original.bottom() <= list.bottom(), "message 3 in view");
}

#[gpui::test]
fn image_only_message_offers_copy_image_without_opening_viewer(cx: &mut TestAppContext) {
    let (app, cx) = window(cx);
    app.update(cx, |app, cx| {
        app.main.channel.messages = vec![serde_json::from_value(serde_json::json!({
            "id": 41, "agent": true,
            "attachments": [{"id": "menu-image", "name": "photo.png", "media_type": "image/png", "width": 200, "height": 100}]
        })).unwrap()];
        app.main.scroll.scroll_to_bottom();
        cx.notify();
    });
    cx.run_until_parked();
    let at = cx.debug_bounds("chat-image-menu-image").unwrap().center();
    cx.simulate_mouse_down(at, MouseButton::Right, Modifiers::none());
    cx.simulate_mouse_up(at, MouseButton::Right, Modifiers::none());
    cx.run_until_parked();
    app.read_with(cx, |app, _| {
        assert_eq!(app.message_menu_open(), Some(41));
        assert_eq!(app.context_menu_labels(), ["main_quote_reply", "context_copy_text", "context_copy_image"]);
        assert!(app.image_viewer.is_none());
    });
}
