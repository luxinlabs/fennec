//! FEN-1170: the Fenbase connection. FEN-1327: it lives only in the hidden
//! developer panel (`developer.rs`), under the daemon's `fenbase` switch;
//! ordinary Settings neither shows it nor asks the daemon about it. Desktop
//! has no Fenbase client of its own: the daemon keeps the one connection to
//! the current context of the shared context file (`internal/fenbaselink`,
//! the file `fen fenbase login` and `fen fenbase context use` write), and
//! these rows only read `fenbase.status` and ask for `fenbase.connect` (log
//! in), `fenbase.use` and `fenbase.logout`. The connection string goes to the
//! daemon once and is never read back; status carries servers without their
//! passwords. While the switch is off none of these calls is made.
use super::*;
use crate::ui::{Hairline as _, c};
use serde_json::{Value, json};
use gpui_base::input::{Input, InputState};

#[derive(Default)]
pub(crate) struct Fenbase {
    /// The last `fenbase.status` reply; None before the first answer.
    pub(crate) status: Option<Value>,
    /// FEN-1363: explicit Fenbase context selected for Desktop Sessions;
    /// None keeps the default Fennec cloud backend.
    pub(crate) active_context: Option<String>,
    /// FEN-1363: cached agents from Fenbase `agents.list` for `Sessions +`.
    pub(crate) agents: Option<Vec<String>>,
    pub(crate) inputs: Vec<Entity<InputState>>,
    pub(crate) busy: bool,
    /// Why the last connect was refused, shown under the field.
    pub(crate) error: Option<String>,
}

/// FEN-1380: the Fenbase context a `fenbase.*` status reply names as the
/// service for new sessions; None is Fennec. The daemon keeps this one choice
/// for Desktop, the menu bar, the terminal commands and `fen`.
fn selected_service(status: &Value) -> Option<String> {
    if status["selected"] != true {
        return None;
    }
    status["context"].as_str().filter(|name| !name.is_empty()).map(str::to_owned)
}

impl FennecWindow {
    /// FEN-1363: returns the active Fenbase context only when the developer
    /// switch is on and a Fenbase context is the selected service.
    pub(super) fn fenbase_active_context(&self) -> Option<&str> {
        if self.developer.fenbase_on == Some(true) {
            self.fenbase.active_context.as_deref()
        } else {
            None
        }
    }

    /// FEN-1363: switches Desktop's Sessions backend between Fennec (`None`)
    /// and a saved Fenbase context (`Some(name)`), clearing stale views and
    /// immediately restarting `follow_cloud`. FEN-1380: this only follows
    /// the daemon's selected service; choosing one is `fenbase.use` /
    /// `fenbase.select`.
    pub(super) fn switch_fenbase_context(
        &mut self,
        context: Option<String>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let target = context.filter(|name| !name.is_empty());
        if target.is_some() && self.developer.fenbase_on != Some(true) {
            return;
        }
        if self.fenbase.active_context == target {
            return;
        }
        self.fenbase.active_context = target;
        self.fenbase.agents = None;
        self.starting = None;
        self.set_cloud_listing(json!({"terminals": []}), window, cx);
        self.follow_cloud(window, cx);
        cx.notify();
    }

    /// Reads the connection when the developer panel shows it: the panel
    /// opened with the switch on, or the switch was just turned on.
    pub(crate) fn load_fenbase(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if self.developer.fenbase_on != Some(true) { return; }
        if self.fenbase.inputs.is_empty() {
            for key in ["server", "workspace", "username", "password", "ssh", "name"] {
                self.fenbase.inputs.push(cx.new(|cx| {
                    InputState::new(window, cx).placeholder(t(&format!("fenbase_example_{key}")))
                }));
            }
        }
        if crate::preview::active() {
            return;
        }
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let result = cx
                .background_spawn(async move { crate::control::call("fenbase.status", json!({})) })
                .await;
            let _ = this.update_in(cx, |this, window, cx| {
                match result {
                    // The switch went off since it was read; nothing to show.
                    Ok(_) if this.developer.fenbase_on != Some(true) => {}
                    Ok(status) => {
                        let service = selected_service(&status);
                        this.fenbase.status = Some(status);
                        this.switch_fenbase_context(service, window, cx);
                    }
                    Err(error) if crate::control::fault_code(&error) == "fenbase_disabled" => {
                        this.fenbase_went_off(window, cx)
                    }
                    // Any other failed read keeps the last status instead of blinking.
                    Err(_) => {}
                }
                cx.notify();
            });
        }));
    }

    fn connect_fenbase(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if self.developer.fenbase_on != Some(true) || self.fenbase.inputs.len() != 6 || self.fenbase.busy { return; }
        let mut params = json!({});
        for (key, input) in ["server", "workspace", "username", "password", "ssh", "name"].iter().zip(&self.fenbase.inputs) {
            let value = input.read(cx).value().to_string();
            params[*key] = json!(if *key == "password" { value } else { value.trim().to_owned() });
        }
        if ["server", "username", "password"].iter().any(|key| params[*key].as_str().unwrap_or_default().is_empty()) {
            self.fenbase.error = Some(t("fenbase_invalid"));
            cx.notify();
            return;
        }
        self.fenbase.busy = true;
        self.fenbase.error = None;
        cx.notify();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let result = cx
                .background_spawn(async move { crate::control::call("fenbase.connect", params) })
                .await;
            let _ = this.update_in(cx, |this, window, cx| {
                this.fenbase.busy = false;
                if this.developer.fenbase_on != Some(true) || !this.developer.open { return; }
                match result {
                    Ok(status) => {
                        let next = status["contexts"]
                            .as_array()
                            .and_then(|list| list.iter().find(|item| item["current"] == true))
                            .and_then(|item| item["name"].as_str())
                            .map(str::to_owned);
                        this.fenbase.status = Some(status);
                        for input in &this.fenbase.inputs {
                            input.update(cx, |s, cx| s.set_value("", window, cx));
                        }
                        // Connecting chooses that server, as it did before
                        // the choice was shared.
                        if let Some(name) = next {
                            this.fenbase_action("fenbase.use", json!({ "name": name }), window, cx);
                        }
                    }
                    Err(error) if crate::control::fault_code(&error) == "fenbase_disabled" => {
                        this.fenbase_went_off(window, cx)
                    }
                    Err(error) => {
                        this.fenbase.error = Some(match crate::control::fault_code(&error) {
                            "authentication_failed" => t("fenbase_rejected"),
                            "invalid_uri" | "invalid_params" => t("fenbase_invalid"),
                            _ => t("try_again"),
                        });
                    }
                }
                cx.notify();
            });
        }));
    }

    /// Runs a context action (`fenbase.use`, `fenbase.select` or
    /// `fenbase.logout`) and follows the service the daemon's new status
    /// names.
    fn fenbase_action(
        &mut self,
        method: &'static str,
        params: Value,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if self.developer.fenbase_on != Some(true) || self.fenbase.busy {
            return;
        }
        self.fenbase.busy = true;
        cx.notify();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let result = cx
                .background_spawn(async move { crate::control::call(method, params) })
                .await;
            let _ = this.update_in(cx, |this, window, cx| {
                this.fenbase.busy = false;
                if this.developer.fenbase_on != Some(true) || !this.developer.open { return; }
                match result {
                    Ok(status) => {
                        let service = selected_service(&status);
                        this.fenbase.status = Some(status);
                        this.switch_fenbase_context(service, window, cx);
                    }
                    Err(error) if crate::control::fault_code(&error) == "fenbase_disabled" => {
                        this.fenbase_went_off(window, cx)
                    }
                    Err(_) => this.say(t("try_again"), cx),
                }
                cx.notify();
            });
        }));
    }

    /// The daemon's switch is off (turned off here, in the menu bar or by
    /// `fen settings fenbase off`): what was read is forgotten, typed
    /// connection fields are cleared, and a sessions list that came from
    /// Fenbase goes back to the cloud computer's. The daemon closed the
    /// connection itself; saved contexts and remote sessions stay as they are.
    pub(super) fn fenbase_went_off(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let was_active = self.fenbase.active_context.take().is_some();
        self.developer.fenbase_on = Some(false);
        self.fenbase.status = None;
        self.fenbase.agents = None;
        self.fenbase.error = None;
        self.fenbase.busy = false;
        for input in &self.fenbase.inputs {
            input.update(cx, |s, cx| s.set_value("", window, cx));
        }
        self.drop_fenbase_listing(window, cx);
        if was_active {
            self.starting = None;
            self.follow_cloud(window, cx);
        }
        cx.notify();
    }

    /// The developer panel's rows while the switch is on, flat under
    /// hairlines. Fennec is listed first so Desktop can switch back to the
    /// default backend without deleting saved contexts. Each saved context
    /// follows (the same list as `fen fenbase context list`). Below the
    /// contexts the connection form and Connect follow.
    pub(super) fn fenbase_rows(&self, cx: &mut Context<Self>) -> Vec<AnyElement> {
        let mut rows: Vec<AnyElement> = Vec::new();
        let busy = self.fenbase.busy;
        let active = self.fenbase_active_context();
        let empty = Vec::new();
        let status = self.fenbase.status.as_ref();
        let contexts = status.and_then(|s| s["contexts"].as_array()).unwrap_or(&empty);
        let default_row = h_flex()
            .min_h(px(48.0))
            .gap(px(14.0))
            .sep_t()
            .child(
                v_flex()
                    .flex_1()
                    .min_w_0()
                    .child(div().text_size(px(13.0)).truncate().child("Fennec"))
                    .child(
                        div()
                            .text_size(px(12.0))
                            .text_color(c("f_muted"))
                            .truncate()
                            .child(if active.is_none() {
                                t("fenbase_service_active")
                            } else {
                                t("fenbase_service_default")
                            }),
                    ),
            )
            .when(active.is_some(), |row| {
                row.child(
                    secondary_button("fenbase-use-default", t("fenbase_use"), false)
                        .opacity(if busy { 0.55 } else { 1.0 })
                        .on_click(cx.listener(|this, _, window, cx| {
                            this.fenbase_action("fenbase.select", json!({ "name": "" }), window, cx)
                        })),
                )
            });
        rows.push(default_row.into_any_element());
        for (index, item) in contexts.iter().enumerate() {
            let name = item["name"].as_str().unwrap_or_default().to_owned();
            let server = item["server"].as_str().unwrap_or_default().to_owned();
            let current = item["current"] == true;
            let selected = active == Some(name.as_str());
            let detail = if current {
                let state = match status.and_then(|s| s["status"]["state"].as_str()) {
                    Some("connected") => t("fenbase_connected"),
                    Some("failed") => t("fenbase_rejected"),
                    Some("connecting") => t("fenbase_connecting"),
                    _ => t("fenbase_offline"),
                };
                if selected {
                    format!("{server} · {state} · {}", t("fenbase_service_active"))
                } else {
                    format!("{server} · {state}")
                }
            } else {
                server
            };
            let actions = if current {
                let target = name.clone();
                h_flex()
                    .gap(px(6.0))
                    .when(!selected, |d| {
                        d.child(
                            secondary_button(("fenbase-use", index), t("fenbase_use"), false)
                                .opacity(if busy { 0.55 } else { 1.0 })
                                .on_click(cx.listener(move |this, _, window, cx| {
                                    this.fenbase_action(
                                        "fenbase.use",
                                        json!({ "name": target }),
                                        window,
                                        cx,
                                    )
                                })),
                        )
                    })
                    .child(
                        secondary_button(("fenbase-logout", index), t("fenbase_logout"), false)
                            .opacity(if busy { 0.55 } else { 1.0 })
                            .on_click(cx.listener(move |this, _, window, cx| {
                                this.fenbase_action("fenbase.logout", json!({}), window, cx)
                            })),
                    )
                    .into_any_element()
            } else {
                let target = name.clone();
                secondary_button(("fenbase-use", index), t("fenbase_use"), false)
                    .opacity(if busy { 0.55 } else { 1.0 })
                    .on_click(cx.listener(move |this, _, window, cx| {
                        this.fenbase_action(
                            "fenbase.use",
                            json!({ "name": target }),
                            window,
                            cx,
                        )
                    }))
                    .into_any_element()
            };
            rows.push(
                h_flex()
                    .min_h(px(48.0))
                    .gap(px(14.0))
                    .sep_t()
                    .child(
                        v_flex()
                            .flex_1()
                            .min_w_0()
                            .child(div().text_size(px(13.0)).truncate().child(name))
                            .child(div().text_size(px(12.0)).text_color(c("f_muted")).truncate().child(detail)),
                    )
                    .child(actions)
                    .into_any_element(),
            );
        }
        for (key, input) in ["server", "workspace", "username", "password", "ssh", "name"].iter().zip(&self.fenbase.inputs) {
            rows.push(v_flex().gap(px(4.0)).py(px(4.0))
                .child(div().text_size(px(12.0)).text_color(c("f_muted")).child(t(&format!("fenbase_field_{key}"))))
                .child(div().h(px(30.0)).px(px(9.0)).rounded(px(7.0)).border_1()
                    .border_color(c("f_field")).bg(c("f_card")).flex().items_center()
                    .text_size(px(13.0)).child(Input::new(input)))
                .into_any_element());
        }
        rows.push(h_flex().justify_end().py(px(6.0)).child(
            primary_button("fenbase-connect", t(if busy { "fenbase_connecting" } else { "fenbase_connect" }))
                .opacity(if busy { 0.55 } else { 1.0 })
                .on_click(cx.listener(|this, _, window, cx| this.connect_fenbase(window, cx)))
        ).into_any_element());
        if let Some(error) = self.fenbase.error.clone() {
            rows.push(div().pb(px(6.0)).text_size(px(12.0)).text_color(c("f_muted")).child(error).into_any_element());
        }
        rows
    }
}
