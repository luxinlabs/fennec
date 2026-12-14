//! Cloud rows load independently; terminal pixels and input use the installed fen attach.
use super::*;
use serde_json::{Value, json};

impl FennecWindow {
    pub(super) fn set_shown_tab(&mut self, session: String, tab: String, cx: &mut Context<Self>) {
        self.close_others = None;
        self.prefix = false;
        self.layout.intent += 1;
        // FEN-1122: the tab left keeps its view (`kept_views`).
        self.tab.insert(session, tab.clone());
        if !self.layout.groups.is_empty() {
            self.layout.selection = Some(tab.clone());
        }
        self.pending_focus = Some(tab);
        cx.notify();
    }

    pub(super) fn follow_cloud(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if crate::core_bin::cloud() {
            return;
        }
        // Isolated local tests pass the same core for both endpoints.
        if std::env::var_os("FENNEC_HC") == std::env::var_os("FENNEC_LOCAL_HC") {
            return;
        }
        self.cloud_task = Some(cx.spawn_in(window, async move |this, cx| {
            // FEN-468: `sessions.wait` holds until the sessions change (the
            // daemon keeps the listing current), so the loop asks again at
            // once instead of every 2 s. A daemon without it: `sessions.list`.
            const SESSIONS_WAIT_MS: u64 = 20_000;
            let mut since: Option<String> = None;
            loop {
                let (generation, fenbase_context) = match this.update(cx, |this, _| {
                    (
                        this.cloud_generation,
                        this.fenbase_active_context().map(str::to_owned),
                    )
                }) {
                    Ok(v) => v,
                    Err(_) => break,
                };
                let asked = std::time::Instant::now();
                let previous = since.clone();
                let request_context = fenbase_context.clone();
                let (result, held) = cx
                    .background_spawn(async move {
                        let wait_params = sessions_wait_params(
                            request_context.as_deref(),
                            previous.as_deref().unwrap_or_default(),
                            SESSIONS_WAIT_MS,
                        );
                        let waited = crate::control::call("sessions.wait", wait_params);
                        match waited {
                            Ok(listing) => (Ok(listing), true),
                            Err(err)
                                if request_context.is_some()
                                    && matches!(
                                        crate::control::fault_code(&err),
                                        "fenbase_disabled" | "service_changed" | "runtime_mismatch"
                                    ) =>
                            {
                                (Err(err), false)
                            }
                            Err(_) => {
                                let list_params = sessions_list_params(request_context.as_deref());
                                (crate::control::call("sessions.list", list_params), false)
                            }
                        }
                    })
                    .await;
                let signed_out = if fenbase_context.is_none() {
                    let account = cx
                        .background_spawn(async { crate::control::call("account.status", json!({})).ok() })
                        .await;
                    let signed_out = account.as_ref().is_some_and(|account| account["status"] == "signed_out");
                    if let Some(account) = account
                        && this.update(cx, |this, cx| {
                            if generation != this.cloud_generation {
                                return;
                            }
                            let admission = account["error"].as_str().filter(|code| {
                                signed_out && matches!(*code, "access_approval_required" | "approved_access_required" | "account_access_blocked")
                            }).map(str::to_owned);
                            if this.login_admission != admission {
                                this.login_admission = admission;
                                cx.notify();
                            }
                        }).is_err()
                    {
                        break;
                    }
                    signed_out
                } else {
                    false
                };
                let mut next = None;
                // FEN-1380: the daemon answers a wait that names no backend
                // with the selected service while that is a Fenbase context
                // (chosen here, in the menu bar or by `fen`). Follow it; the
                // loop started for that context takes over.
                let service = match &result {
                    Ok(listing) if fenbase_context.is_none() => listing["service"]
                        .as_str()
                        .and_then(|service| service.strip_prefix("fenbase:"))
                        .filter(|name| !name.is_empty())
                        .map(str::to_owned),
                    _ => None,
                };
                if let Some(name) = service {
                    if this
                        .update_in(cx, |this, window, cx| {
                            if this.fenbase_active_context().is_none() {
                                this.developer.fenbase_on = Some(true);
                                this.switch_fenbase_context(Some(name), window, cx);
                            }
                        })
                        .is_err()
                    {
                        break;
                    }
                    cx.background_executor().timer(Duration::from_secs(2)).await;
                    continue;
                }
                match result {
                    Ok(mut listing) if listing["loaded"] == true => {
                        if let Some(object) = listing.as_object_mut() {
                            object.remove("refreshing");
                            if held {
                                next = object.remove("stamp").and_then(|v| v.as_str().map(str::to_owned));
                            }
                        }
                        if this
                            .update_in(cx, |this, window, cx| {
                                if generation != this.cloud_generation
                                    || this.fenbase_active_context() != fenbase_context.as_deref()
                                    || this.cloud_listing == listing
                                {
                                    return;
                                }
                                this.set_cloud_listing(listing, window, cx);
                            })
                            .is_err()
                        {
                            break;
                        }
                    }
                    Err(error)
                        if fenbase_context.is_some()
                            && crate::control::fault_code(&error) == "fenbase_disabled" =>
                    {
                        let _ = this.update_in(cx, |this, window, cx| {
                            if generation == this.cloud_generation
                                && this.fenbase_active_context() == fenbase_context.as_deref()
                            {
                                this.fenbase_went_off(window, cx);
                            }
                        });
                        break;
                    }
                    // FEN-1380: the selected service is no longer this
                    // context (Fennec, or another context). Go back to the
                    // wait that names no backend; it says which one it is.
                    Err(error)
                        if fenbase_context.is_some()
                            && matches!(crate::control::fault_code(&error), "runtime_mismatch" | "service_changed") =>
                    {
                        if this
                            .update_in(cx, |this, window, cx| {
                                if this.fenbase_active_context() != fenbase_context.as_deref() {
                                    return;
                                }
                                this.switch_fenbase_context(None, window, cx);
                            })
                            .is_err()
                        {
                            break;
                        }
                    }
                    _ => {
                        if this
                            .update_in(cx, |this, window, cx| {
                                if generation != this.cloud_generation
                                    || this.fenbase_active_context() != fenbase_context.as_deref()
                                {
                                    return;
                                }
                                let stale_fenbase = this.cloud_listing["runtime_id"]
                                    .as_str()
                                    .is_some_and(|runtime| runtime.starts_with("fenbase:"));
                                if signed_out || stale_fenbase {
                                    this.set_cloud_listing(json!({"terminals":[]}), window, cx);
                                }
                            })
                            .is_err()
                        {
                            break;
                        }
                    }
                }
                // A held answer came because something changed (or the wait
                // ran out): ask again at once. Anything else waits 2 s, as
                // does an answer that came back at once with nothing new.
                let quick_and_same = next.is_some() && next == since && asked.elapsed() < Duration::from_millis(500);
                let again = next.is_some() && !quick_and_same;
                since = next;
                if !again {
                    cx.background_executor().timer(Duration::from_secs(2)).await;
                }
            }
        }));
    }

    /// FEN-1327: the daemon's Fenbase switch went off. A listing that came
    /// from Fenbase is dropped with its views, and the next `sessions.wait`
    /// (which names no backend) fills the list from the cloud computer again.
    pub(super) fn drop_fenbase_listing(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let from_fenbase = self.cloud_listing["runtime_id"]
            .as_str()
            .is_some_and(|runtime| runtime.starts_with("fenbase:"));
        if from_fenbase {
            self.set_cloud_listing(json!({"terminals":[]}), window, cx);
        }
    }

    pub(super) fn set_cloud_listing(&mut self, listing: Value, window: &mut Window, cx: &mut Context<Self>) {
        let reset = self.cloud_events.is_none()
            || self.cloud_listing["runtime_id"] != listing["runtime_id"];
        if reset {
            self.cloud_generation += 1;
            for key in self.cloud_views.keys().cloned().collect::<Vec<_>>() {
                self.forget_cloud_view(&key, cx);
            }
            self.cloud_attach_failed.clear();
        }
        let mut events = EventLines::new(&listing);
        if !reset {
            let _ = events.take_seen();
        }
        self.cloud_listing = listing;
        self.cloud_events = Some(events);
        if !reset {
            self.drop_gone_cloud_views(cx);
        }
        crate::bench::cause("cloud_listing");
        // FEN-392: polled every 2 s; a reset (another cloud computer) always redraws.
        if reset {
            self.terminals_changed(window, cx);
        } else {
            self.terminals_event(window, cx);
        }
    }

    pub(super) fn ensure_cloud_view(
        &mut self,
        key: &str,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.ensure_cloud_view_once(key, true, window, cx);
    }

    /// `retry`: after an update, the local core left running by the previous
    /// Fennec.app refuses new terminals ("no holder ... is not current"), as
    /// for shells in `new_shell_once`. The core is restarted and the attach
    /// asked once more (FEN-33).
    fn ensure_cloud_view_once(
        &mut self,
        key: &str,
        retry: bool,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if self.cloud_views.contains_key(key)
            || self.cloud_attach_pending.contains(key)
            || self.cloud_attach_failed.contains(key)
            || self.cloud_reconnect_waiting(key)
        {
            return;
        }
        let (Some(core), Some(session)) = (
            self.local.clone(),
            self.layout.members.get(key).cloned().or_else(|| self.sessions.iter().find(|s| s.address == key).cloned()),
        ) else {
            return;
        };
        let runtime = self.cloud_listing["runtime_id"]
            .as_str()
            .unwrap_or_default()
            .to_owned();
        if !session.runtime_id.is_empty() && !runtime.is_empty() && session.runtime_id != runtime {
            return;
        }
        let bound_runtime = if !session.runtime_id.is_empty() {
            session.runtime_id.clone()
        } else {
            runtime
        };
        // Recover a previous view after UI restart, never create a second attach after an uncertain receipt.
        if let Some(address) = self
            .events
            .as_ref()
            .and_then(|events| events.live()["terminals"].as_array().cloned())
            .into_iter()
            .flatten()
            .find(|r| {
                r["labels"]["fennec.cloud-view"] == session.name
                    && r["labels"]["fennec.cloud-runtime"] == bound_runtime
                    // FEN-1122: not the attach that just ended (re-attaching).
                    && r["state"].as_str().is_none_or(|s| s == "live")
            })
            .map(|r| (r["address"].as_str().map(str::to_owned), r["labels"]["fennec.view-state"] == "1"))
            .and_then(|(address, follows)| address.map(|a| (a, follows)))
        {
            let (address, follows) = address;
            if follows {
                self.view_states.insert(key.to_owned(), (view_state_path(&session.name), None));
                self.cloud_views.insert(key.to_owned(), address);
                cx.notify();
                return;
            }
            // FEN-468: a view from an older build doesn't follow its state
            // file: end it (the cloud session stays) and attach anew.
            let core = core.clone();
            self._tasks.push(cx.spawn(async move |_, cx| {
                let _ = cx.background_spawn(async move { core.call("terminal.kill", json!({"terminal": address})) }).await;
            }));
        }
        self.cloud_attach_pending.insert(key.to_owned());
        let state = view_state_path(&session.name);
        if let Some(dir) = state.parent() {
            let _ = std::fs::create_dir_all(dir);
        }
        // FEN-735: initialize view state from actual visibility/shown status so
        // an already-visible Session modal/tab starts "shown" immediately rather
        // than racing with the next render + filewatch rename.
        let hidden = self.is_cloud_view_hidden(key, window);
        let _ = std::fs::write(&state, if hidden { "hidden\n" } else { "shown\n" });
        self.view_states.insert(key.to_owned(), (state.clone(), Some(hidden)));
        let state = state.to_string_lossy().into_owned();
        let key = key.to_owned();
        let display = crate::terminal::initial_display(window);
        let expected_runtime = bound_runtime.clone();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let result = cx.background_spawn(async move {
                let cli = std::env::var_os("FENNEC_CLI").map(std::path::PathBuf::from)
                    .or_else(|| std::env::current_exe().ok().and_then(|p| p.parent().map(|p| p.join("fen"))))
                    .ok_or_else(|| anyhow::anyhow!("Fennec command unavailable"))?;
                let argv = attach_argv(&cli.to_string_lossy(), &session);
                let viewed = session.name.clone();
                let record = core.call("terminal.run", json!({
                    "argv":argv,
                    "cwd":std::env::var("HOME").ok(), "keep":false,
                    "env":{"TERM":"xterm-256color","COLORTERM":"truecolor","TERM_PROGRAM":"ghostty","FENNEC_VIEW_STATE":state},
                    "labels":{"fennec.cloud-view":session.name,"fennec.cloud-runtime":bound_runtime,"fennec.view-state":"1"},"display":display
                }))?;
                if let Some(address) = record["address"].as_str() {
                    crate::app::startup_cache::session_view(&viewed, address);
                }
                record["address"].as_str().map(str::to_owned).ok_or_else(|| anyhow::anyhow!("Attach view not confirmed"))
            }).await;
            let stale = matches!(&result, Err(e) if format!("{e:#}").contains("no holder") || format!("{e:#}").contains("is not current"));
            if stale && retry {
                let restarted = cx
                    .background_spawn(async move {
                        let program = crate::core_bin::local()?;
                        crate::spawn::command(program).args(["server", "restart"]).output().ok()
                    })
                    .await;
                let _ = this.update_in(cx, |this, window, cx| {
                    this.cloud_attach_pending.remove(&key);
                    if restarted.is_some() {
                        this.local = None;
                        this.with_local(window, cx, move |this, window, cx| {
                            this.ensure_cloud_view_once(&key, false, window, cx)
                        });
                    } else {
                        this.cloud_attach_error.insert(key.clone(), format!("{:#}", result.unwrap_err()));
                        this.cloud_attach_failed.insert(key.clone());
                    }
                    cx.notify();
                });
                return;
            }
            let _ = this.update_in(cx, |this, _, cx| {
                this.cloud_attach_pending.remove(&key);
                match result {
                    Ok(address) => {
                        if this.cloud_listing["runtime_id"].as_str().unwrap_or_default() != expected_runtime {
                            if let Some(core) = this.local.clone() { this._tasks.push(cx.spawn(async move |_, cx| { let _=cx.background_spawn(async move { core.call("terminal.kill",json!({"terminal":address})) }).await; })); }
                            cx.notify(); return;
                        }
                        this.cloud_views.insert(key.clone(), address);
                        let selected = matches!(&this.route, Some(Route::Session(id)) if this.shown_tab(id) == key);
                        if selected { this.pending_focus = Some(key.clone()); }
                    }
                    Err(error) if format!("{error:#}").contains("lost the core") => {
                        tracing::warn!("cloud attach view: {error:#}; waiting for the core to come back");
                    }
                    Err(error) => {
                        tracing::warn!("cloud attach view: {error:#}");
                        this.cloud_attach_error.insert(key.clone(), format!("{error:#}"));
                        this.cloud_attach_failed.insert(key.clone());
                    }
                }
                cx.notify();
            });
        }));
    }

    /// `fen attach` ended: keep the last lines it printed (its error, when it
    /// failed), so "try again" says why instead of nothing (FEN-33).
    pub(super) fn read_attach_error(
        &mut self,
        key: String,
        local: String,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let Some(core) = self.local.clone() else {
            return;
        };
        self.cloud_attach_error.remove(&key);
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let screen = cx
                .background_spawn(async move {
                    core.call("terminal.read", json!({"terminal": local, "lines": 0}))
                })
                .await;
            let text = screen.ok().and_then(|s| s["text"].as_str().map(attach_error_text));
            let _ = this.update(cx, |this, cx| {
                if let Some(text) = text.filter(|t| !t.is_empty()) {
                    this.cloud_attach_error.insert(key, text);
                    cx.notify();
                }
            });
        }));
    }

    /// The "try again" button of a cloud terminal that could not be shown,
    /// with the reason when it is known.
    pub(super) fn cloud_failure(
        &self,
        id: &'static str,
        key: String,
        cx: &mut Context<Self>,
    ) -> Div {
        let lines: Vec<String> = self
            .cloud_attach_error
            .get(&key)
            .map(|e| e.lines().map(str::to_owned).collect())
            .unwrap_or_default();
        div()
            .flex()
            .flex_col()
            .items_center()
            .gap(px(12.0))
            .max_w(px(640.0))
            .px(px(24.0))
            .when(!lines.is_empty(), |d| {
                d.child(
                    div()
                        .flex()
                        .flex_col()
                        .items_center()
                        .text_size(px(12.5))
                        .text_color(c("muted"))
                        .children(lines.into_iter().map(|line| div().child(line))),
                )
            })
            .child(secondary_button(id, t("try_again"), false).on_click(cx.listener(
                move |this, _, _, cx| {
                    this.cloud_attach_failed.remove(&key);
                    this.cloud_attach_error.remove(&key);
                    cx.notify();
                },
            )))
    }

    /// Calls `heal_core` when this connection to the local core drops.
    pub(super) fn watch_core(&mut self, core: Arc<Core>, window: &mut Window, cx: &mut Context<Self>) {
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            core.closed().await;
            let _ = this.update_in(cx, |this, window, cx| this.heal_core(core, window, cx));
        }));
    }

    /// The connection to a core dropped (the core restarted, crashed, or was
    /// restarted by hand after an update: "lost the core"). Reconnect, attach
    /// every shown terminal again, and start the cloud views over, instead of
    /// leaving the window broken until Fennec restarts (FEN-33).
    pub(super) fn heal_core(&mut self, lost: Arc<Core>, window: &mut Window, cx: &mut Context<Self>) {
        let same = |c: &Option<Arc<Core>>| c.as_ref().is_some_and(|c| Arc::ptr_eq(c, &lost));
        let was_core = same(&self.core);
        let was_local = same(&self.local);
        if !was_core && !was_local {
            return;
        }
        tracing::warn!("core connection lost; reconnecting");
        if was_local {
            self.local = None;
        }
        // The fen attach views ran as terminals in the lost core.
        if was_local || !crate::core_bin::cloud() {
            for key in self.cloud_views.keys().cloned().collect::<Vec<_>>() {
                if let Some(view) = self.terms.remove(&key) {
                    view.read(cx).detach();
                }
            }
            self.cloud_views.clear();
            self.cloud_attach_pending.clear();
            self.cloud_attach_failed.clear();
            self.cloud_attach_error.clear();
        }
        let local = crate::core_bin::local();
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let mut connected = None;
            for attempt in 0..30u64 {
                if attempt > 0 {
                    cx.background_executor().timer(Duration::from_millis(500 * attempt.min(4))).await;
                }
                let program = local.clone();
                let result = cx
                    .background_spawn(async move {
                        match program {
                            Some(p) if !was_core => crate::core_bin::using(p, Core::connect),
                            _ => Core::connect(),
                        }
                    })
                    .await;
                match result {
                    Ok(core) => {
                        connected = Some(core);
                        break;
                    }
                    Err(e) => tracing::warn!("reconnect to core (attempt {}): {e:#}", attempt + 1),
                }
            }
            let _ = this.update_in(cx, |this, window, cx| {
                let Some(core) = connected else {
                    this.core_error = Some(t("terminal_closed"));
                    cx.notify();
                    return;
                };
                if was_core {
                    this.core = Some(core.clone());
                    this.core_error = None;
                    this.follow_core(window, cx);
                }
                let shares_local = was_local || (was_core && !crate::core_bin::cloud());
                if shares_local && this.local.is_none() {
                    if !was_core {
                        this.watch_core(core.clone(), window, cx);
                    }
                    this.local = Some(core.clone());
                }
                for (key, view) in this.terms.clone() {
                    let mine = if key.starts_with("local:") {
                        shares_local
                    } else {
                        was_core && !key.starts_with("cloud:")
                    };
                    let target = if key.starts_with("local:") { this.local.clone() } else { Some(core.clone()) };
                    if let (true, Some(target)) = (mine, target) {
                        view.update(cx, |v, cx| v.reattach_if_needed(target, cx));
                    }
                }
                cx.notify();
            });
        }));
    }

    pub(super) fn detach_cloud_view(&mut self, key: &str, cx: &mut Context<Self>) {
        if let Some((path, _)) = self.view_states.remove(key) {
            let _ = std::fs::remove_file(path);
        }
        if let Some(view) = self.terms.remove(key) {
            view.read(cx).detach();
        }
        if let (Some(address), Some(core)) = (self.cloud_views.remove(key), self.local.clone()) {
            // This terminates only the local fen attach process; the cloud agent stays alive.
            self._tasks.push(cx.spawn(async move |_, cx| {
                let _ = cx
                    .background_spawn(async move {
                        core.call("terminal.kill", json!({"terminal":address}))
                    })
                    .await;
            }));
        }
    }

    pub(super) fn close_cloud_session(
        &mut self,
        key: String,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let Some(session) = self.layout.members.get(&key).cloned().or_else(|| self.sessions.iter().find(|s| s.address == key).cloned()) else {
            return;
        };
        let expected_runtime = session.runtime_id.clone();
        let stop_params = stop_session_params(&session);
        self._tasks.push(cx.spawn_in(window, async move |this, cx| {
            let result = cx
                .background_spawn(async move {
                    crate::control::call("sessions.stop", stop_params)
                })
                .await;
            let _ = this.update_in(cx, |this, window, cx| match result {
                Ok(_) => {
                    this.cloud_generation += 1;
                    this.tab_closed(&key, window, cx);
                    this.detach_cloud_view(&key, cx);
                    let current_runtime = this.cloud_listing["runtime_id"].as_str().unwrap_or_default();
                    if expected_runtime.is_empty() || current_runtime == expected_runtime {
                        let mut listing = this.cloud_listing.clone();
                        if let Some(rows) = listing["terminals"].as_array_mut() {
                            rows.retain(|r| {
                                Some(r["address"].as_str().unwrap_or_default())
                                    != key.strip_prefix("cloud:")
                            });
                        }
                        this.set_cloud_listing(listing, window, cx);
                    }
                    // FEN-106: back to the project, not into another terminal.
                    if this.route.is_none() {
                        this.go_home(window, cx);
                    }
                }
                Err(error) => this.say(format!("{error:#}"), cx),
            });
        }));
    }

    pub(super) fn terminal_records(&self) -> Vec<Value> {
        let mut local = self
            .events
            .as_ref()
            .map(|events| {
                events.live()["terminals"]
                    .as_array()
                    .cloned()
                    .unwrap_or_default()
            })
            .unwrap_or_default();
        let local_names: std::collections::HashSet<String> = local
            .iter()
            .filter_map(|t| t["labels"]["fennec.session"].as_str().map(str::to_owned))
            .collect();
        let mut cloud = self
            .cloud_events
            .as_ref()
            .map(|events| {
                events.live()["terminals"]
                    .as_array()
                    .cloned()
                    .unwrap_or_default()
            })
            .unwrap_or_default();
        let addresses: std::collections::HashSet<String> = cloud
            .iter()
            .filter_map(|r| r["address"].as_str().map(str::to_owned))
            .collect();
        let cloud_runtime = self.cloud_listing["runtime_id"]
            .as_str()
            .unwrap_or_default()
            .to_owned();
        let mut roots = HashMap::new();
        for terminal in &mut cloud {
            if let Some(address) = terminal["address"].as_str() {
                terminal["address"] = json!(format!("cloud:{address}"));
            }
            if let Some(parent) = terminal["parent"].as_str().filter(|p| !p.is_empty()) {
                let short = parent.rsplit('/').next().unwrap_or(parent);
                let parent = if addresses.contains(short) {
                    short
                } else {
                    parent
                };
                terminal["parent"] = json!(format!("cloud:{parent}"));
            }
            terminal["source"] = json!("cloud");
            if !cloud_runtime.is_empty() && terminal["runtime_id"].as_str().is_none_or(str::is_empty) {
                terminal["runtime_id"] = json!(cloud_runtime);
            }
            if let (Some(name), Some(address)) = (
                terminal["labels"]["fennec.session"].as_str(),
                terminal["address"].as_str(),
            ) {
                roots.insert(name.to_owned(), address.to_owned());
            }
        }
        for terminal in &mut local {
            if let Some(parent) = terminal["labels"]["fennec.shell-of"]
                .as_str()
                .map(str::to_owned)
            {
                let explicit = parent.strip_prefix("cloud:");
                if explicit.is_some() || !local_names.contains(&parent) {
                    let name = explicit.unwrap_or(&parent);
                    if let Some(root) = roots.get(name) {
                        terminal["desktop_group"] = json!(root);
                        terminal["labels"]["fennec.shell-of"] = json!(format!("cloud:{name}"));
                    }
                }
            }
        }
        local.extend(cloud);
        for group in &self.layout.groups {
            if let Some(root) = group.tabs.iter().find(|key| local.iter().any(|r| r["address"].as_str() == Some(key.strip_prefix("local:").unwrap_or(key)))) {
                for record in &mut local {
                    if group.tabs.iter().any(|k| record["address"].as_str() == Some(k.strip_prefix("local:").unwrap_or(k))) {
                        record["desktop_group"] = json!(root.strip_prefix("local:").unwrap_or(root));
                    }
                }
            }
        }
        local
    }
}

fn sessions_wait_params(fenbase_context: Option<&str>, since: &str, wait_ms: u64) -> Value {
    match fenbase_context {
        Some(context) => json!({
            "backend": "fenbase",
            "expected_runtime_id": format!("fenbase:{context}"),
            "service": true,
            "since": since,
            "wait_ms": wait_ms,
        }),
        None => json!({"since": since, "wait_ms": wait_ms}),
    }
}

fn sessions_list_params(fenbase_context: Option<&str>) -> Value {
    match fenbase_context {
        Some(context) => json!({
            "backend": "fenbase",
            "expected_runtime_id": format!("fenbase:{context}"),
        }),
        None => json!({}),
    }
}

fn attach_argv(cli: &str, session: &crate::sessions::Session) -> Vec<String> {
    let mut argv = vec![
        "/usr/bin/env".into(),
        "-u".into(),
        "NO_COLOR".into(),
        cli.to_owned(),
        "attach".into(),
    ];
    if let Some(context) = session.fenbase_context() {
        argv.push("--context".into());
        argv.push(context.to_owned());
    }
    argv.push(session.name.clone());
    argv
}

fn stop_session_params(session: &crate::sessions::Session) -> Value {
    if session.runtime_id.is_empty() {
        json!({"session_id": session.name})
    } else {
        json!({"session_id": session.name, "expected_runtime_id": session.runtime_id})
    }
}

/// The last few printed lines of an ended `fen attach`, without blank lines.
fn attach_error_text(screen: &str) -> String {
    let lines: Vec<&str> = screen.lines().map(str::trim_end).filter(|l| !l.trim().is_empty()).collect();
    let start = lines.len().saturating_sub(6);
    lines[start..]
        .iter()
        .map(|l| l.chars().take(200).collect::<String>())
        .collect::<Vec<_>>()
        .join("\n")
}

#[cfg(test)]
mod attach_error_tests {
    use serde_json::json;

    #[test]
    fn keeps_the_last_printed_lines() {
        let screen = "\n\nconnecting\nError: Session is not active. Refresh the list before retrying.\n\n\n";
        assert_eq!(
            super::attach_error_text(screen),
            "connecting\nError: Session is not active. Refresh the list before retrying."
        );
        assert_eq!(super::attach_error_text("\n  \n"), "");
    }

    #[test]
    fn attach_argv_and_stop_params_bind_session_backend() {
        let legacy = crate::sessions::Session {
            address: "cloud:t1".into(),
            name: "calm-fox".into(),
            agent: "codex".into(),
            title: String::new(),
            directory: String::new(),
            project: String::new(),
            board_scope: String::new(),
            request: None,
            internal: false,
            state: crate::sessions::State::Idle,
            activity: String::new(),
            since_ms: 0,
            runtime_id: "rt_legacy".into(),
        };
        assert_eq!(
            super::attach_argv("/usr/local/bin/fen", &legacy),
            vec!["/usr/bin/env", "-u", "NO_COLOR", "/usr/local/bin/fen", "attach", "calm-fox"]
        );
        assert_eq!(
            super::stop_session_params(&legacy),
            json!({"session_id": "calm-fox", "expected_runtime_id": "rt_legacy"})
        );

        let fenbase = crate::sessions::Session {
            runtime_id: "fenbase:local-demo".into(),
            name: "11111111111141118111111111111111".into(),
            ..legacy
        };
        assert_eq!(
            super::attach_argv("/usr/local/bin/fen", &fenbase),
            vec![
                "/usr/bin/env",
                "-u",
                "NO_COLOR",
                "/usr/local/bin/fen",
                "attach",
                "--context",
                "local-demo",
                "11111111111141118111111111111111"
            ]
        );
        assert_eq!(
            super::stop_session_params(&fenbase),
            json!({"session_id": "11111111111141118111111111111111", "expected_runtime_id": "fenbase:local-demo"})
        );
    }

    #[test]
    fn sessions_poll_params_keep_default_unchanged_and_bind_fenbase() {
        assert_eq!(
            super::sessions_wait_params(None, "s1", 20_000),
            json!({"since": "s1", "wait_ms": 20_000})
        );
        assert_eq!(super::sessions_list_params(None), json!({}));
        assert_eq!(
            super::sessions_wait_params(Some("fenbase-dev"), "s1", 20_000),
            json!({
                "backend": "fenbase",
                "expected_runtime_id": "fenbase:fenbase-dev",
                "service": true,
                "since": "s1",
                "wait_ms": 20_000
            })
        );
        assert_eq!(
            super::sessions_list_params(Some("fenbase-dev")),
            json!({
                "backend": "fenbase",
                "expected_runtime_id": "fenbase:fenbase-dev"
            })
        );
    }
}

/// FEN-1122: removes view state files no `fen attach` follows any more,
/// unless written in the last ten minutes (a view being started).
pub(super) fn sweep_view_states(followed: &std::collections::HashSet<std::path::PathBuf>) {
    let Some(dir) = view_state_path("x").parent().map(std::path::Path::to_path_buf) else {
        return;
    };
    let Ok(entries) = std::fs::read_dir(&dir) else {
        return;
    };
    for entry in entries.flatten() {
        let path = entry.path();
        let fresh = entry
            .metadata()
            .and_then(|m| m.modified())
            .ok()
            .and_then(|m| m.elapsed().ok())
            .is_none_or(|age| age < Duration::from_secs(600));
        if !fresh && !followed.contains(&path) {
            let _ = std::fs::remove_file(path);
        }
    }
}

/// FEN-468: where a cloud view's `fen attach` reads whether it is on screen.
pub(super) fn view_state_path(session: &str) -> std::path::PathBuf {
    let name: String = session.chars().map(|c| if c.is_ascii_alphanumeric() || c == '-' { c } else { '_' }).collect();
    std::path::PathBuf::from(std::env::var("HOME").unwrap_or_default()).join(".config/fennec/ipc/views").join(name)
}
