"""Builds the FEN-1149 mockup pages in one language.

Run: python3 -I build.py OUTDIR zh|en
"""
import pathlib, sys

OUT = pathlib.Path(sys.argv[1])
LANG = sys.argv[2] if len(sys.argv) > 2 else "zh"
OUT.mkdir(parents=True, exist_ok=True)
CSS = (pathlib.Path(__file__).parent / "base.css").read_text()


def L(zh, en):
    return en if LANG == "en" else zh


def page(name, body, width):
    OUT.joinpath(name + ".html").write_text(
        f"<!doctype html><meta charset=utf-8><style>{CSS}</style>"
        f"<body style='width:{width}px'>{body}</body>")


def notes(*sections):
    return "<div class=notes>" + "".join(f"<section><h3>{h}</h3>{b}</section>" for h, b in sections) + "</div>"


def dl(rows):
    return "<dl>" + "".join(f"<dt>{k}</dt><dd>{v}</dd>" for k, v in rows) + "</dl>"


def cap(text):
    return f"<p class=caption>{text}</p>"


# Shared copy --------------------------------------------------------------------
C = dict(
    choose=L("选择套餐", "Choose a plan"),
    add=L("充值", "Add credits"),
    low_h=L("余额剩 <span class=num>$8.40</span>，按最近 7 天用量约可再用 2 天", "<span class=num>$8.40</span> left, about 2 days at your recent usage"),
    low_d=L("用完后云电脑会停止。Runta 月度节省计划按月固定价格，云电脑全月在线。",
            "Your cloud computer stops when it runs out. A Runta saving plan keeps it on all month for one price."),
    out_h=L("$50 免费额度已用完，云电脑已停止", "Your $50 free credit is used up, and your cloud computer has stopped"),
    out_d=L("开通 Runta 月度节省计划或充值后，云电脑会自动启动；文件和会话都保留。",
            "Choose a Runta saving plan or add credits and it starts again on its own. Your files and sessions are kept."),
    plan_title=L("选择 Runta 月度节省计划", "Choose a Runta saving plan"),
    month=L(" / 月", " / month"),
    included=L("每月包含", "Included each month"),
    cpu="CPU", mem=L("内存", "Memory"), disk=L("磁盘", "Disk"),
    st_spec=L("2–4 vCPU · 4–8 GiB 内存 · 50 GiB 磁盘", "2–4 vCPU · 4–8 GiB memory · 50 GiB disk"),
    pro_spec=L("4–8 vCPU · 8–16 GiB 内存 · 100 GiB 磁盘", "4–8 vCPU · 8–16 GiB memory · 100 GiB disk"),
    st_fit=L("一两个项目，日常写代码、改 bug", "For one or two projects and everyday coding"),
    pro_fit=L("多个代理同时跑，大仓库构建和测试", "For several agents at once and large builds and tests"),
    same=L("和现在的云电脑同规格", "Same size as your cloud computer now"),
    h=lambda n: L(f"{n} vCPU 小时", f"{n} vCPU-hours"),
    gh=lambda n: L(f"{n} GiB 小时", f"{n} GiB-hours"),
)


# Desktop shell --------------------------------------------------------------------
def sidebar():
    projects = [("F", "Fennec", True), ("R", "Runta", False), ("B", "Blog", False)]
    rows = "".join(f"<div class='row{' sel' if s else ''}'><span class=pi>{i}</span>{n}</div>" for i, n, s in projects)
    return (f"<div class=side><div class=lbl>{L('项目', 'Projects')}</div>{rows}"
            f"<div class=foot><span class=av>S</span>Shiqi<span class=mute style='margin-left:auto;font-size:11.5px'>{L('按量付费', 'Pay as you go')}</span></div></div>")


def right_pane(state):
    stopped = state == "stopped"
    dot = "var(--muted)" if stopped else "var(--ok)"
    rows = [(L("修复登录重试", "Fix sign-in retries"), L("云电脑已停止", "Cloud computer stopped") if stopped else L("运行中 · 12 分钟", "Running · 12 min")),
            (L("同步 iOS 翻译", "Sync iOS translations"), L("等待中", "Waiting") if stopped else L("运行中 · 3 分钟", "Running · 3 min"))]
    html = "".join(f"<div class=srow><div class=t>{t}</div><div class=s><span class=dot style='background:{dot}'></span>{s}</div></div>" for t, s in rows)
    return f"<div class=rp><div class=tabs><span class=on>{L('活动', 'Activities')}</span><span>{L('监控', 'Monitors')}</span><span>{L('用量', 'Usages')}</span></div>{html}</div>"


def msgs():
    return f"""<div class=msgs>
 <div class='bub me'>{L('把登录失败后的重试改成指数退避，最多 5 次', 'Make sign-in retries back off exponentially, 5 tries at most')}</div>
 <div><div class=who>Claude</div><div class=bub>{L('已改好并推到 main，提交 4f2c91a。重试间隔 1s / 2s / 4s / 8s / 16s，第 5 次失败后显示原因和「重新登录」。',
   'Done and pushed to main as 4f2c91a. Retries wait 1s / 2s / 4s / 8s / 16s; after the fifth failure the reason and Sign in again are shown.')}</div></div>
 <div class='bub me'>{L('iOS 那边的翻译也同步一下', 'Sync the iOS translations too')}</div>
</div>"""


def window(notice, state="running", composer=None):
    composer = composer or L("给 Fennec 发消息", "Message Fennec")
    return (f"<div class=win>{sidebar()}<div class=center><div class=top>Fennec<span class=m>{L('频道', 'Channel')}</span></div>"
            f"{notice}{msgs()}<div class=composer>{composer}</div></div>{right_pane(state)}</div>")


def notice(kind, h, d, buttons, closable=False, style=""):
    cls = {"err": "notice err", "warn": "notice warn", "neutral": "notice"}[kind]
    x = "<span class=x>×</span>" if closable else ""
    return f"<div class='{cls}' style='{style}'><div class=tx><div class=h>{h}</div><div class=d>{d}</div></div>{''.join(buttons)}{x}</div>"


B = lambda t, kind="": f"<button class='btn {kind}'>{t}</button>"

LOW = notice("warn", C["low_h"], C["low_d"], [B(C["choose"], "primary")], True)
OUT_N = notice("warn", C["out_h"], C["out_d"], [B(C["add"]), B(C["choose"], "primary")])

# 0. Overview ------------------------------------------------------------------------
ov_css = """.ov{width:1180px;flex:none}.tl{display:grid;grid-template-columns:repeat(5,1fr);border-top:2px solid #333;margin-top:30px}
.tl>div{padding:14px 14px 0 0;position:relative}.tl>div:before{content:'';position:absolute;top:-7px;left:0;width:12px;height:12px;border-radius:50%;background:#333}
.tl>div.o:before{background:#f38d25}.tl b{display:block;font-size:20px;font-weight:600}.tl .k{color:#adadad;font-size:12.5px;margin:2px 0 8px}
.tl p{margin:0;font-size:12.5px;color:#cfcfcf}
table{border-collapse:collapse;width:100%;margin-top:34px;font-size:12.5px}th,td{text-align:left;padding:9px 10px;border-bottom:1px solid #ffffff12;vertical-align:top}
th{color:#8a8a8a;font-weight:400}td:first-child{color:#fafafa;white-space:nowrap}"""
tl = f"""<div class=tl>
<div><b>$50</b><div class=k>{L('注册', 'Sign-up')}</div><p>{L('不提示。用量页照常显示余额。', 'No prompt. Usage shows the balance as today.')}</p></div>
<div class=o><b>≤ $10</b><div class=k>{L('或估算 ≤ 3 天', 'or about 3 days left')}</div><p>{L('频道顶部提示（可关）＋ Menubar 一条 ＋ 系统通知一次。iOS 只在用量页显示剩余天数。', 'Channel notice (dismissible), one Menubar notice, one system notification. iOS shows days left on Usage only.')}</p></div>
<div class=o><b>≤ $2</b><div class=k>{L('或估算 ≤ 12 小时', 'or about 12 hours left')}</div><p>{L('同一提示再次出现（可关）＋ 系统通知一次。', 'The same notice returns (dismissible), plus one system notification.')}</p></div>
<div class=o><b>$0</b><div class=k>{L('Runta 停止云电脑', 'Runta stops the cloud computer')}</div><p>{L('不可关闭的提示；Desktop/Menubar 给「选择套餐」「充值」；iOS 中性说明＋一次推送。', 'A notice that stays. Desktop and Menubar offer Choose a plan and Add credits; iOS states the status and sends one push.')}</p></div>
<div><b>{L('开通', 'Subscribed')}</b><div class=k>{L('在 Menubar 内付款', 'Paid inside the Menubar')}</div><p>{L('Menubar 确认套餐生效后弹出成功提示，云电脑自动启动，余额提醒全部关闭。', 'The Menubar confirms the plan, shows the success view and starts the cloud computer. Balance warnings stop.')}</p></div></div>"""
table = "<table><tr>" + "".join(f"<th>{h}</th>" for h in [L('位置', 'Where'), '≤ $10 / ≤ $2', L('用完', 'Used up'), L('主按钮', 'Primary'), L('次按钮', 'Secondary')]) + "</tr>"
for row in [
    (L("Desktop 频道", "Desktop channel"), L("顶部提示条，可关闭", "Notice at the top, dismissible"), L("顶部提示条，不可关闭", "Notice at the top, stays"), L("选择套餐 → 打开 Menubar 套餐页", "Choose a plan → Menubar plans"), L("用完时：充值", "When used up: Add credits")),
    (L("Menubar 会话页", "Menubar Sessions"), L("顶部一条，可「稍后」", "One notice, Later hides it"), L("顶部一条，不可关闭", "One notice, stays"), L("选择套餐 → 套餐页", "Choose a plan → plans"), L("稍后 / 充值", "Later / Add credits")),
    (L("Menubar 账户页", "Menubar Account"), L("套餐卡常驻，余额行显示剩余天数", "Plan cards always shown; balance row shows days left"), L("同左", "Same"), L("升级到 Starter / Pro", "Upgrade to Starter / Pro"), "—"),
    (L("macOS 通知", "macOS notification"), L("每阶段一次", "Once per stage"), L("一次", "Once"), L("点通知打开 Menubar 套餐页", "Opens Menubar plans"), "—"),
    ("iOS", L("只在用量页显示剩余天数", "Days left on Usage only"), L("首页中性说明 ＋ 一次推送", "Neutral status on Home + one push"), L("无", "None"), L("无", "None")),
]:
    table += "<tr>" + "".join(f"<td>{c}</td>" for c in row) + "</tr>"
table += "</table>"
page("0-overview", f"<style>{ov_css}</style><div class=sheet><div class=ov>{cap(L('触发时机与出现位置（未开通套餐的用户）', 'When prompts appear and where (users without a plan)'))}{tl}{table}</div>" + notes(
    (L("为什么用金额和天数两个阈值", "Why both an amount and a time threshold"),
     L("用量差别很大：FEN-1145 实测一台轻用云电脑约 $0.15/小时（约 $3.6/天），满载 Pro 规格按标准价约 $0.67/小时。只用金额，重度用户会来不及；只用天数，刚注册时估算不稳。两个条件先到先触发；估算取最近 7 天平均。",
       "Usage varies widely: FEN-1145 measured about $0.15/hour (about $3.6/day) for a lightly used cloud computer, while a fully loaded Pro-size one costs about $0.67/hour at list price. An amount alone warns heavy users too late; days alone are unstable right after sign-up. Whichever comes first triggers; the estimate is the 7-day average.")),
    (L("已开通套餐的用户", "Users with a plan"), L("不出现任何余额提醒；只有相邻状态（续费失败、额度用完、已取消）。", "No balance warnings at all; only the neighbouring states (renewal failed, hours used up, cancelled).")),
    (L("不做的", "Not doing"), L("不弹全屏 modal、不在每条消息下插提示、不加图标或倒计时动画。", "No full-screen modal, no notice under every message, no icons or countdown animation.")),
), 1640)

# 1. Desktop low -----------------------------------------------------------------------
page("1-desktop-low", f"<div class=sheet><div>{cap(L('Desktop · 频道页 · 余额低于 $10（第一次提醒）', 'Desktop · Channel · Balance under $10 (first warning)'))}" + window(LOW) + "</div>" + notes(
    (L("触发", "Trigger"), dl([(L("条件", "When"), L("未开通套餐，且余额 ≤ $10 或按 7 天平均用量估算 ≤ 3 天，先到先触发", "No plan, and balance ≤ $10 or about 3 days left at the 7-day average, whichever comes first")),
                               (L("第二次", "Second"), L("余额 ≤ $2 或估算 ≤ 12 小时：同一条提示，文案换成「约还能用 N 小时」", "Balance ≤ $2 or about 12 hours left: same notice, worded as about N hours left"))])),
    (L("文案", "Copy"), dl([(L("标题", "Title"), C["low_h"]), (L("说明", "Detail"), C["low_d"]),
                          (L("主按钮", "Primary"), L("选择套餐 → 打开 Menubar 套餐页（图 8）", "Choose a plan → opens the Menubar plans view (image 8)")),
                          (L("次按钮", "Secondary"), L("无；右侧 × 关闭", "None; × on the right dismisses"))])),
    (L("关闭与再提示", "Dismissing"), dl([(L("可关闭", "Dismiss"), L("可以，× 关闭后本阶段不再出现", "Yes; × hides it for this stage")),
                                       (L("再提示", "Returns"), L("进入第二阶段（≤ $2）再出现一次；同时发一条系统通知", "Once more at the second stage (≤ $2), with one system notification")),
                                       (L("位置", "Where"), L("只在当前频道顶部出现一条，所有项目共享关闭状态", "One notice at the top of the open channel; dismissal is shared by all projects"))])),
), 1640)

# 2. Desktop out -------------------------------------------------------------------------
page("2-desktop-out", f"<div class=sheet><div>{cap(L('Desktop · 频道页 · 余额用完（云电脑已停止）', 'Desktop · Channel · Balance used up (cloud computer stopped)'))}"
     + window(OUT_N, "stopped", L("云电脑恢复后开始处理新消息", "New messages run once the cloud computer is back")) + "</div>" + notes(
    (L("Runta 现在的行为（已查源码）", "What Runta does today (checked in source)"),
     L("余额 ≤ 0 且没有可用套餐 → 账户 <code>restricted / balance_exhausted</code> → <code>force_shutdown_tenant_runtimes</code> 把所有云电脑设为 SHUTDOWN；新建/启动返回 <code>billing_restricted</code>。开通套餐时 <code>ChangePlan</code> 立刻刷新访问状态，无余额也能再启动。",
       "Balance ≤ 0 with no usable plan → account <code>restricted / balance_exhausted</code> → <code>force_shutdown_tenant_runtimes</code> sets every cloud computer to SHUTDOWN; create/start returns <code>billing_restricted</code>. <code>ChangePlan</code> refreshes access at once, so subscribing works with no balance.")),
    (L("假设（待确认）", "Assumptions (to confirm)"),
     L("SHUTDOWN 保留磁盘，重新启动后文件、会话记录还在；停机期间磁盘小时是否继续计费未查到。Mac 本地的 agent 和终端不受影响。",
       "SHUTDOWN keeps the disk, so files and session history survive a restart; whether stopped disk hours are billed is unknown. Local agents and terminals on the Mac are unaffected.")),
    (L("文案", "Copy"), dl([(L("标题", "Title"), C["out_h"] + L("（充过值的用户：余额已用完，云电脑已停止）", " (users who topped up: Your balance is used up, and your cloud computer has stopped)")),
                          (L("说明", "Detail"), C["out_d"]),
                          (L("主按钮", "Primary"), L("选择套餐 → Menubar 套餐页", "Choose a plan → Menubar plans")),
                          (L("次按钮", "Secondary"), L("充值 → Runta 账单页充值", "Add credits → Runta billing page")),
                          (L("关闭", "Dismiss"), L("不能关闭，直到账户恢复", "Stays until the account is active")),
                          (L("输入框", "Composer"), L("仍可发消息，排队等云电脑恢复后处理", "Still accepts messages; they wait for the cloud computer"))])),
    (L("恢复", "Recovery"), L("Menubar 确认套餐生效后，提示条换成「已开通 Pro，云电脑正在启动」，启动完成后消失。", "When the Menubar confirms the plan, the notice changes to “Pro is active. Your cloud computer is starting.” and goes away once it is up.")),
), 1640)

# 3. Desktop plan chooser --------------------------------------------------------------
def plan_col(name, price, spec, hours, fit, primary, tag=""):
    rows = "".join(f"<div class=hr><span>{k}</span><span class=num>{v}</span></div>" for k, v in hours)
    return (f"<div class=plan><div class=pn>{name} {tag}</div><div class=pp><span class=num>{price}</span><span class=mute>{C['month']}</span></div>"
            f"<div class=ps>{spec}</div><div class=hl>{C['included']}</div>{rows}<div class=fit>{fit}</div>"
            f"<button class='btn {'primary' if primary else ''} wide'>{L('选择', 'Choose')} {name}</button></div>")

ST_H = [(C["cpu"], C["h"]("3,000")), (C["mem"], C["gh"]("6,000")), (C["disk"], C["gh"]("37,500"))]
PRO_H = [(C["cpu"], C["h"]("6,000")), (C["mem"], C["gh"]("12,000")), (C["disk"], C["gh"]("75,000"))]
chooser_css = """
.scrim{position:absolute;inset:0;background:#000000a6}
.modal{position:absolute;left:50%;top:50%;transform:translate(-50%,-50%);width:660px;background:var(--popover);border:1px solid var(--line);border-radius:14px;padding:22px 24px 18px;box-shadow:0 20px 60px #000a}
.modal h2{margin:0 0 16px;font-size:16px;font-weight:600}
.cols{display:grid;grid-template-columns:1fr 1px 1fr;gap:0 22px}.vr{background:var(--sep)}
.pn{font-size:14px;font-weight:600;display:flex;gap:8px;align-items:center}
.pp{font-size:26px;font-weight:600;margin:4px 0 2px}.ps{color:var(--muted);font-size:12px;margin-bottom:12px}
.hl{font-size:11.5px;color:var(--muted);margin-bottom:4px}
.hr{display:flex;justify-content:space-between;padding:5px 0;border-bottom:1px solid var(--sep);font-size:12.5px}
.fit{color:#cfcfcf;font-size:12.5px;margin:12px 0 14px;min-height:38px}.wide{width:100%;padding:8px}
.mfoot{margin-top:16px;padding-top:12px;border-top:1px solid var(--sep);font-size:12px;color:var(--muted);display:flex;justify-content:space-between;align-items:center}"""
cols = (plan_col("Starter", "$30", C["st_spec"], ST_H, C["st_fit"], False) + "<div class=vr></div>"
        + plan_col("Pro", "$50", C["pro_spec"], PRO_H, C["pro_fit"], True, f"<span class=tag>{C['same']}</span>"))
modal = (f"<div class=modal><h2>{C['plan_title']}</h2><div class=cols>{cols}</div>"
         f"<div class=mfoot><span>{L('额度够一台云电脑按上限全月运行（750 小时）；超出部分按标准价从余额扣', 'Enough for one cloud computer at full size all month (750 hours). Usage beyond that is charged from your balance at list price.')}</span></div>"
         f"<div class=mfoot style='border:0;margin-top:2px;padding-top:0'><span>{L('在 Fennec 的付款窗口完成，可随时取消', 'You pay in a Fennec payment window. Cancel anytime.')}</span>{B(L('取消', 'Cancel'), 'ghost')}</div></div>")
page("3-desktop-plans", f"<style>{chooser_css}</style><div class=sheet><div>{cap(L('Desktop · 套餐对比（设置 › 账单里也显示同样内容）', 'Desktop · Plan comparison (also shown in Settings › Billing)'))}"
     f"<div style='position:relative'>{window(OUT_N, 'stopped')}<div class=scrim></div>{modal}</div></div>" + notes(
    (L("数据", "Data"), L("价格和每月小时数取自 Runta <code>docs/fennec-plans.md</code> 与 Integration 配置（PR #2218）；规格取自 <code>internal/runta/shape.go</code>。新用户现在的云电脑上限是 8 vCPU / 16 GiB / 100 GiB，和 Pro 相同；选 Starter 会降到 4 vCPU / 8 GiB、磁盘 50 GiB。",
                          "Prices and hours come from Runta <code>docs/fennec-plans.md</code> and the Integration config (PR #2218); sizes from <code>internal/runta/shape.go</code>. New users' cloud computers are capped at 8 vCPU / 16 GiB / 100 GiB today, the same as Pro; Starter lowers that to 4 vCPU / 8 GiB and a 50 GiB disk.")),
    (L("按钮去哪（已更新）", "Where the buttons go (updated)"),
     L("「选择 Starter / Pro」直接进入 Menubar 的付款步骤（图 9），付款窗口由 Fennec 打开，不再跳 Runta Dashboard。Desktop 只负责展示和跳转，付款流程只做一处。",
       "Choose Starter / Pro goes straight to the Menubar payment step (image 9) in a window Fennec opens, not the Runta Dashboard. Desktop only shows the plans; the payment flow lives in one place.")),
    (L("Starter 磁盘提醒", "Starter disk check"), L("已用磁盘 > 40 GiB 时，Starter 栏下方加一行：「你的云电脑已用 46 GiB，Starter 磁盘为 50 GiB」。", "When more than 40 GiB is used, Starter adds a line: “Your cloud computer uses 46 GiB; Starter has a 50 GiB disk.”")),
    (L("推荐", "Recommendation"), L("Pro 用主按钮并标「和现在的云电脑同规格」，避免用户开通后发现机器变小。", "Make Pro the primary button with “Same size as your cloud computer now”, so nobody finds a smaller machine after paying.")),
), 1640)

# 4. Adjacent states ----------------------------------------------------------------------
states = [
    (L("1 · 付款失败 / 账户被限制（最高优先）", "1 · Payment failed / account restricted (highest)"), "err",
     L("付款失败，云电脑已停止", "Payment failed, and your cloud computer has stopped"),
     L("更新付款方式后会自动恢复。", "It comes back on its own after you update your payment method."), [B(L("更新付款方式", "Update payment method"), "primary")], False),
    (L("2 · 余额用完，未开通套餐", "2 · Balance used up, no plan"), "warn", C["out_h"], C["out_d"], [B(C["add"]), B(C["choose"], "primary")], False),
    (L("3 · 套餐续费失败（3 天宽限期内，云电脑仍运行）", "3 · Plan renewal failed (3-day grace, still running)"), "warn",
     L("Pro 续费没有扣款成功", "Your Pro renewal didn't go through"),
     L("12 月 10 日前未付款，套餐会结束，之后从余额扣费。", "Pay by Dec 10, or the plan ends and usage is charged from your balance."), [B(L("更新付款方式", "Update payment method"), "primary")], True),
    (L("4 · 套餐额度用完（如第二台云电脑），余额也为 0", "4 · Plan hours used up (e.g. a second computer), balance is 0"), "warn",
     L("本月 Pro 额度已用完，云电脑已停止", "This month's Pro hours are used up, and your cloud computer has stopped"),
     L("1 月 7 日额度重置；在此之前充值即可继续使用。", "Hours reset on Jan 7. Add credits to keep going until then."), [B(C["add"], "primary")], False),
    (L("5 · 已取消套餐，到期后余额不足 3 天", "5 · Plan cancelled, under 3 days of balance after it ends"), "neutral",
     L("Pro 将于 1 月 7 日结束，之后按量付费", "Pro ends on Jan 7, then pay as you go"),
     L("余额 $1.20，到期后约可用 8 小时。", "$1.20 left, about 8 hours after that."), [B(L("管理套餐", "Manage plan"))], True),
]
rows = ""
for label, kind, h, d, btns, closable in states:
    rows += f"<div class=st><div class=sl>{label}</div>{notice(kind, h, d, btns, closable, 'margin:0')}</div>"
rows += f"<div class=st><div class=sl>{L('6 · 已开通套餐、额度充足', '6 · Plan active with hours left')}</div><div class=empty>{L('不显示提示条；余额提醒全部关闭', 'No notice; balance warnings are off')}</div></div>"
states_css = """.board{width:900px;flex:none}.st{padding:14px 0;border-top:1px solid #ffffff14}.st:first-child{border-top:0}
.sl{font-size:12px;color:#9a9a9a;margin-bottom:8px}
.empty{padding:12px;border:1px dashed #ffffff1f;border-radius:10px;color:#777;font-size:12px;text-align:center}"""
page("4-states", f"<style>{states_css}</style><div class=sheet><div class=board>{cap(L('相邻状态 · 同一时间只显示优先级最高的一条', 'Neighbouring states · only the highest-priority one shows'))}{rows}</div>" + notes(
    (L("规则", "Rule"), L("提示条只有一个槽位，按 1 → 5 的优先级取第一条；Menubar 和 iOS 用同一个判断结果，三端说法一致。", "There is one notice slot, filled by the first match from 1 to 5. Menubar and iOS use the same result, so all three say the same thing.")),
    (L("数据来源", "Source"), dl([("1", "<code>access_state=restricted</code>, <code>restriction_reason=payment_failed|manual</code>"),
                                ("2", L("<code>balance ≤ 0</code> 且没有可用套餐", "<code>balance ≤ 0</code> and no usable plan")),
                                ("3", L("套餐发票未付；Runta 3 天后在下一个整点结束该套餐。Fennec 现在读不到发票状态，需要 Runta 在 <code>/billing/plan</code> 加字段", "Unpaid plan invoice; Runta ends the plan at the next hour after 3 days. Fennec can't read invoice state yet; Runta needs to add it to <code>/billing/plan</code>")),
                                ("4", L("<code>plan_exhausted=true</code> 且余额 ≤ 0", "<code>plan_exhausted=true</code> and balance ≤ 0")),
                                ("5", L("<code>plan_ends_at</code> 已设置", "<code>plan_ends_at</code> is set")),
                                ("6", L("<code>plan_active</code> 且未用完", "<code>plan_active</code> and not exhausted"))])),
    (L("付款相关按钮", "Payment buttons"), L("「更新付款方式」在 Fennec 的付款窗口打开 Stripe 页面（同图 9），不跳 Dashboard。人工限制（manual）不引导付费，只写「账户已被限制，请联系 support@runta.com」。",
                                       "Update payment method opens the Stripe page in the Fennec payment window (as in image 9), not the Dashboard. A manual restriction offers no payment, only “Your account is restricted. Contact support@runta.com.”")),
), 1360)

# Menubar shell (current Account page look, dark) ------------------------------------------
mb_css = """.mb{--bg:#1d1e22;--card:#25262c;--expanded:#212227;--text:#eeeef0;--muted:#9c9ca6;--line:rgba(255,255,255,.08);--tintb:#f38d2566;
width:440px;border-radius:16px;background:var(--bg);color:var(--text);border:1px solid #ffffff1f;overflow:hidden;display:flex;flex-direction:column;font-size:13.5px;flex:none;position:relative}
.mb header{height:56px;display:flex;align-items:center;padding:0 18px;gap:10px;font-weight:600;font-size:15px}
.fox{width:22px;height:22px;border-radius:6px;background:#f38d25}
.mb header .who{margin-left:auto;font-weight:400;background:#2a2b31;border-radius:8px;padding:4px 10px;font-size:13px}
.mb header .ic{color:var(--muted);font-weight:400;font-size:15px;width:22px;text-align:center}
.mb nav{display:flex;justify-content:space-between;margin:0 22px 12px;color:var(--muted);font-size:13px}
.mb nav b{font-weight:400}.mb nav b.on{color:var(--text)}
.mb main{padding:0 14px 14px;display:flex;flex-direction:column;gap:10px}
.card{background:var(--card);border:1px solid var(--line);border-radius:12px;overflow:hidden}
.r{display:flex;align-items:center;gap:10px;padding:12px 14px;border-top:1px solid var(--line)}
.r:first-child{border-top:0}.r .v{margin-left:auto}.r .m{color:var(--muted)}
.badge{margin-left:auto;font-size:12px;color:#e8b878;border:1px solid var(--tintb);background:#392c2180;border-radius:7px;padding:3px 9px}
.sx{font-size:11.5px;color:var(--muted);padding:2px 4px 0}
.res{display:grid;grid-template-columns:1fr 1fr 1fr;border-top:1px solid var(--line)}
.res div{padding:10px 14px;border-left:1px solid var(--line);font-size:12.5px}.res div:first-child{border-left:0}.res span{display:block;color:var(--muted);font-size:11.5px}
.pc{display:grid;grid-template-columns:1fr 1px 1fr}.pc .vr{background:var(--line)}
.pc .p{padding:12px 14px}.pc .nm{font-weight:600;display:flex;gap:6px;align-items:center}.pc .pr{font-size:20px;font-weight:600;margin:2px 0}
.pc .sp{font-size:11.5px;color:var(--muted);margin-bottom:6px}.pc .hh{font-size:11.5px;color:#cfcfd4;line-height:1.6}
.pc .btn{width:100%;margin-top:10px;padding:6px}
.signout{color:var(--muted);padding:4px 6px}
.mbn{border-radius:10px;padding:10px 12px;font-size:12.5px;background:var(--tint);border:1px solid #f38d2540}
.mbn .h{font-weight:500}.mbn .d{color:#d9c2aa;font-size:12px;margin-top:2px}.mbn .a{display:flex;gap:6px;margin-top:8px;justify-content:flex-end}
.mb .btn{font-size:12.5px;border-radius:8px}
.opt{display:flex;gap:12px;padding:12px 14px;border-top:1px solid var(--line);align-items:flex-start}.opt:first-child{border-top:0}
.opt.sel{background:#2c2620}
.rad{width:16px;height:16px;border-radius:50%;border:1.5px solid #6c6c76;margin-top:3px;flex:none}.opt.sel .rad{border:5px solid #f38d25}
.opt .t{flex:1}.opt .t b{font-weight:600}.opt .t .s{font-size:11.5px;color:var(--muted);margin-top:2px}
.opt .pr{font-weight:600}.back{color:var(--muted);font-size:13px;display:flex;gap:6px;align-items:center;padding:2px 4px}
.foot{display:flex;gap:8px;justify-content:flex-end;align-items:center}.foot .fx{margin-right:auto;font-size:11.5px;color:var(--muted)}
.big{padding:8px 16px;font-size:13px}
.ttl{font-size:15px;font-weight:600;padding:2px 4px}
.overlay{position:absolute;inset:0;background:#0009;display:flex;align-items:center;justify-content:center}
.pop{width:360px;background:#26272d;border:1px solid #ffffff1c;border-radius:14px;padding:20px;box-shadow:0 20px 50px #000b}
.pop h4{margin:0 0 4px;font-size:16px}.pop .d{color:var(--muted);font-size:12.5px}
.kv{display:flex;justify-content:space-between;padding:7px 0;border-bottom:1px solid var(--line);font-size:12.5px}.kv span:first-child{color:var(--muted)}
.spin{width:14px;height:14px;border-radius:50%;border:2px solid #5a5a63;border-top-color:#f38d25;display:inline-block;vertical-align:-2px;margin-right:6px}
.toast{width:360px;border-radius:14px;background:#2a2a2ee6;border:1px solid #ffffff1a;padding:11px 13px;display:flex;gap:10px;font-size:12.5px}
.toast .ic{width:30px;height:30px;border-radius:7px;background:#f38d25;flex:none}.toast .t{font-weight:600}.toast .b{color:#cfcfcf}"""


def mb(tab, body, overlay=""):
    tabs = [("s", L("会话 6", "Sessions 6")), ("a", L("代理 10", "Agents 10")), ("p", L("服务商 7", "Providers 7")), ("m", L("机器 3", "Machines 3"))]
    nav = "".join(f"<b class='{'on' if k == tab else ''}'>{t}</b>" for k, t in tabs)
    return (f"<div class=mb><header><span class=fox></span>Fennec<span class=who>Shiqi Mei</span><span class=ic>◔</span><span class=ic>⚙</span></header>"
            f"<nav>{nav}</nav><main>{body}</main>{overlay}</div>")


def account_card(badge, balance, spend, extra=""):
    return (f"<div class=card><div class=r>Shiqi Mei<span class=badge>{badge}</span></div>"
            f"<div class=r>{L('剩余余额', 'Available balance')}<span class=v>{balance}</span></div>{extra}"
            f"<div class=r>{L('近 30 天花费', 'Last 30 days spend')}<span class=v>{spend}</span></div>"
            f"<div class=res><div>CPU<span>{L('1,099.9 vCPU 小时', '1,099.9 vCPU-h')}</span></div><div>{C['mem']}<span>{L('5,183.2 GiB 小时', '5,183.2 GiB-h')}</span></div><div>{C['disk']}<span>{L('36,569.8 GiB 小时', '36,569.8 GiB-h')}</span></div></div></div>")


def plan_cards(label_st, label_pro):
    def col(n, price, spec, hours, primary, tag=""):
        return (f"<div class=p><div class=nm>{n}{tag}</div><div class=pr>{price}<span class=mute style='font-size:12px;font-weight:400'>{C['month']}</span></div>"
                f"<div class=sp>{spec}</div><div class=hh>{'<br>'.join(v + ' ' + k for k, v in hours)}</div>"
                f"<button class='btn {'primary' if primary else ''}'>{label_pro if primary else label_st}</button></div>")
    hours_st = [(C["cpu"], C["h"]("3,000")), (C["mem"], C["gh"]("6,000")), (C["disk"], C["gh"]("37,500"))]
    hours_pro = [(C["cpu"], C["h"]("6,000")), (C["mem"], C["gh"]("12,000")), (C["disk"], C["gh"]("75,000"))]
    hours_st = [("", L(f"{v}", f"{v}")) for _, v in hours_st]
    hours_pro = [("", v) for _, v in hours_pro]
    return (f"<div class=sx>{L('Runta 月度节省计划 · 每月包含', 'Runta saving plan · included each month')}</div>"
            f"<div class=card><div class=pc>{col('Starter', '$30', C['st_spec'], hours_st, False)}<div class=vr></div>"
            f"{col('Pro', '$50', C['pro_spec'], hours_pro, True, '<span class=tag>' + L('同现在规格', 'Same size as now') + '</span>')}</div></div>")


# 5. Menubar notices -------------------------------------------------------------------------
sess_rows = (f"<div class=card><div class=r>{L('云电脑', 'Cloud computer')}<span class='v m'>{{st}}</span></div>"
             f"<div class=r>{L('修复登录重试', 'Fix sign-in retries')}<span class='v m'>Claude</span></div>"
             f"<div class=r>{L('同步 iOS 翻译', 'Sync iOS translations')}<span class='v m'>Codex</span></div></div>")
mb_low = (f"<div class=mbn><div class=h>{L('余额剩 $8.40，约可再用 2 天', '$8.40 left, about 2 days')}</div>"
          f"<div class=a>{B(L('稍后', 'Later'), 'ghost')}{B(C['choose'], 'primary')}</div></div>" + sess_rows.format(st=L("运行中", "Running")))
mb_out = (f"<div class=mbn><div class=h>{C['out_h']}</div><div class=d>{L('开通套餐或充值后会自动启动', 'It starts again once you choose a plan or add credits')}</div>"
          f"<div class=a>{B(C['add'])}{B(C['choose'], 'primary')}</div></div>" + sess_rows.format(st=L("已停止", "Stopped")))
toasts = (f"<div class=toast style='margin-bottom:14px'><div class=ic></div><div><div class=t>Fennec</div><div class=b>{L('余额剩 $8.40，约可再用 2 天。选择 Runta 月度节省计划，云电脑全月在线。', '$8.40 left, about 2 days. A Runta saving plan keeps your cloud computer on all month.')}</div></div></div>"
          f"<div class=toast><div class=ic></div><div><div class=t>Fennec</div><div class=b>{C['out_h']}</div></div></div>")
page("5-menubar", f"<style>{mb_css}</style><div class=sheet>"
     f"<div>{cap(L('Menubar · 会话页 · 余额低', 'Menubar · Sessions · Balance low'))}{mb('s', mb_low)}</div>"
     f"<div>{cap(L('Menubar · 会话页 · 已用完', 'Menubar · Sessions · Used up'))}{mb('s', mb_out)}</div>"
     f"<div>{cap(L('macOS 系统通知（每阶段一次）', 'macOS notifications (once per stage)'))}{toasts}</div>" + notes(
    (L("位置", "Where"), L("「会话」页顶部一条，和 Desktop 同一个状态、同一份文案（短版）。", "One notice at the top of Sessions, same state and copy as Desktop (short form).")),
    (L("按钮", "Buttons"), dl([(L("低余额", "Low"), L("主：选择套餐 → 套餐页（图 8）· 次：稍后", "Primary: Choose a plan → plans view (image 8) · Secondary: Later")),
                             (L("已用完", "Used up"), L("主：选择套餐 · 次：充值（Runta 账单页）；不能关闭", "Primary: Choose a plan · Secondary: Add credits (Runta billing page); stays"))])),
    (L("「稍后」", "Later"), L("隐藏到下一个阶段（≤ $2）。和 Desktop 的 × 共享状态。", "Hides it until the next stage (≤ $2). Shared with Desktop's ×.")),
    (L("系统通知", "Notifications"), L("只在 ≤ $10、≤ $2、用完三个时刻各发一次；点通知直接打开 Menubar 套餐页。", "Sent once each at ≤ $10, ≤ $2 and used up; clicking opens the Menubar plans view.")),
), 1960)

# 6. iOS ---------------------------------------------------------------------------------------
ios_css = """.ph{--surface:#1b1918;--line:#2f2b28;--fg:#f4f1ed;--fg2:#a39d96;
width:390px;height:780px;border-radius:44px;background:#0e0d0c;border:1px solid #ffffff24;overflow:hidden;color:var(--fg);flex:none;font-size:15px}
.sb{height:50px;display:flex;justify-content:space-between;align-items:flex-end;padding:0 30px 6px;font-size:14px;font-weight:600}
.nb{padding:8px 20px 12px;font-size:30px;font-weight:700}
.sec{margin:0 16px 14px;background:var(--surface);border-radius:14px;overflow:hidden}
.sec .r2{display:flex;justify-content:space-between;padding:12px 14px;border-top:1px solid var(--line);font-size:14.5px}.sec .r2:first-child{border-top:0}
.sec .v{color:var(--fg2)}.sech{margin:0 30px 6px;font-size:13px;color:var(--fg2)}
.ib{margin:0 16px 14px;padding:12px 14px;border-radius:14px;background:var(--surface)}.ib .h{font-weight:600}.ib .d{color:var(--fg2);font-size:13.5px;margin-top:3px}
.q{margin:0 16px;border-top:1px solid var(--line)}.q div{padding:12px 4px;border-bottom:1px solid var(--line);font-size:14.5px}.q span{display:block;font-size:12.5px;color:var(--fg2)}
.bar{height:6px;border-radius:3px;background:#2a2725;margin:8px 0 2px;overflow:hidden}.bar i{display:block;height:100%;background:#f38d25}"""
SB = "<div class=sb><span>9:41</span><span>●●●</span></div>"
waiting = L("等待云电脑", "Waiting for cloud computer")
home = (f"<div class=ph>{SB}<div class=nb>Fennec</div><div class=ib><div class=h>{L('云电脑已暂停', 'Cloud computer paused')}</div>"
        f"<div class=d>{L('账户余额已用完。账户恢复后，排队中的请求会自动继续。', 'Your account balance has run out. Queued requests continue once your account is active again.')}</div></div>"
        f"<div class=q><div>{L('修复登录重试', 'Fix sign-in retries')}<span>{waiting}</span></div><div>{L('同步 iOS 翻译', 'Sync iOS translations')}<span>{waiting}</span></div>"
        f"<div>{L('更新官网定价页', 'Update the pricing page')}<span>{L('已完成 · 昨天', 'Done · Yesterday')}</span></div></div></div>")
usage = (f"<div class=ph>{SB}<div class=nb>{L('用量', 'Usage')}</div><div class=sech>{L('账单', 'Billing')}</div><div class=sec>"
         f"<div class=r2>{L('套餐', 'Plan')}<span class=v>{L('按量付费', 'Pay as you go')}</span></div>"
         f"<div class=r2 style='display:block'>{L('余额', 'Balance')}<span class=v style='float:right'>$8.40</span><div class=bar><i style='width:17%'></i></div><span style='font-size:12.5px;color:var(--fg2)'>{L('按最近 7 天用量约可再用 2 天', 'About 2 days left at your recent usage')}</span></div>"
         f"<div class=r2>{L('本月花费', 'Spent this month')}<span class=v>$41.60</span></div></div>"
         f"<div class=sech>{L('云电脑', 'Cloud computer')}</div><div class=sec><div class=r2>CPU<span class=v>1.3 / 8 vCPU</span></div><div class=r2>{C['mem']}<span class=v>4.9 / 16 GiB</span></div><div class=r2>{C['disk']}<span class=v>46 / 100 GiB</span></div></div></div>")
plan_on = (f"<div class=ph>{SB}<div class=nb>{L('用量', 'Usage')}</div><div class=sech>{L('账单', 'Billing')}</div><div class=sec>"
           f"<div class=r2>{L('Runta 月度节省计划', 'Runta saving plan')}<span class=v>Pro</span></div><div class=r2>{L('状态', 'Status')}<span class=v>{L('1 月 7 日续费', 'Renews on Jan 7')}</span></div></div>"
           f"<div class=sech>{L('本月剩余', 'Left this month')}</div><div class=sec><div class=r2>CPU<span class=v>{L('5,912 / 6,000 vCPU 小时', '5,912 / 6,000 vCPU-h')}</span></div>"
           f"<div class=r2>{C['mem']}<span class=v>{L('11,840 / 12,000 GiB 小时', '11,840 / 12,000 GiB-h')}</span></div><div class=r2>{C['disk']}<span class=v>{L('74,210 / 75,000 GiB 小时', '74,210 / 75,000 GiB-h')}</span></div></div></div>")
page("6-ios", f"<style>{ios_css}</style><div class=sheet>"
     f"<div>{cap(L('iOS · 首页 · 已用完', 'iOS · Home · Used up'))}{home}</div>"
     f"<div>{cap(L('iOS · 用量 · 余额低', 'iOS · Usage · Balance low'))}{usage}</div>"
     f"<div>{cap(L('iOS · 用量 · 已开通', 'iOS · Usage · Plan active'))}{plan_on}</div>" + notes(
    ("App Store 3.1.1", L("iOS 里不放任何购买、充值、管理套餐的按钮或链接，也不写「去网页开通」「在 Mac 上选择套餐」这类引导；只陈述状态。Menubar 的应用内付款只在 macOS（公证分发，不经 Mac App Store）。现有 <code>BillingCard</code>、<code>OutOfCreditsCard</code> 的按钮需在实现单里去掉。",
                          "No buy, top-up or manage-plan buttons or links on iOS, and no wording that points elsewhere (“subscribe on the web”, “choose a plan on your Mac”); status only. In-app payment exists only in the Mac Menubar (notarized, not distributed through the Mac App Store). The buttons in the current <code>BillingCard</code> and <code>OutOfCreditsCard</code> are removed in the implementation request.")),
    (L("关闭", "Dismissing"), L("首页提示不能关闭，账户恢复后自动消失；余额低时首页不提示，只在用量页显示。", "The Home notice stays until the account is active again. A low balance shows only on Usage, not on Home.")),
    (L("推送", "Push"), L("只在用完时发一条：「云电脑已暂停：账户余额已用完」。不发低余额推送（会被视为营销引导）。", "Only one, when the balance runs out: “Cloud computer paused: your account balance has run out.” No low-balance push, which could read as steering to a purchase.")),
    (L("已开通", "Plan active"), L("照现有设计显示套餐名、续费日期和三项剩余小时。", "As today: plan name, renewal date and hours left for all three resources.")),
), 1720)

# 7. Menubar Account entry ----------------------------------------------------------------------
acct_payg = account_card(L("按量付费", "Pay as you go"), "$8.40", "$41.60",
                         f"<div class=sx style='padding:0 14px 10px;margin-top:-6px'>{L('按最近 7 天用量约可再用 2 天', 'About 2 days left at your recent usage')}</div>")
acct_body = acct_payg + plan_cards(L("升级到 Starter", "Upgrade to Starter"), L("升级到 Pro", "Upgrade to Pro")) + f"<div class=signout>{L('退出登录', 'Sign out')}</div>"
acct_pro = (account_card("Pro", "$0.00", "$50.00") +
            f"<div class=sx>{L('Pro · 本月剩余 · 1 月 7 日续费', 'Pro · left this month · renews on Jan 7')}</div><div class=card>"
            f"<div class=r>CPU<span class=v>{L('5,912 / 6,000 vCPU 小时', '5,912 / 6,000 vCPU-h')}</span></div>"
            f"<div class=r>{C['mem']}<span class=v>{L('11,840 / 12,000 GiB 小时', '11,840 / 12,000 GiB-h')}</span></div>"
            f"<div class=r>{C['disk']}<span class=v>{L('74,210 / 75,000 GiB 小时', '74,210 / 75,000 GiB-h')}</span></div>"
            f"<div class=r><span class=m>{L('更换或取消套餐', 'Change or cancel plan')}</span><span class='v m'>›</span></div></div>"
            f"<div class=signout>{L('退出登录', 'Sign out')}</div>")
page("7-menubar-account", f"<style>{mb_css}</style><div class=sheet>"
     f"<div>{cap(L('Menubar · 账户页 · 按量付费（入口）', 'Menubar · Account · Pay as you go (entry point)'))}{mb('', acct_body)}</div>"
     f"<div>{cap(L('Menubar · 账户页 · 已开通 Pro', 'Menubar · Account · On Pro'))}{mb('', acct_pro)}</div>" + notes(
    (L("入口", "Entry points"), dl([(L("账户页", "Account"), L("在现有账户卡下面加一张套餐卡，Starter / Pro 并排，按量付费时常驻。点「升级到…」直接进入付款（图 9），跳过选择页。", "A plan card under the existing account card, Starter and Pro side by side, always shown on pay as you go. Upgrade to… goes straight to payment (image 9), skipping the plans view.")),
                                  (L("提示条", "Notices"), L("Desktop 和 Menubar 提示里的「选择套餐」、系统通知，都打开 Menubar 套餐页（图 8），Pro 预选。", "Choose a plan in Desktop and Menubar notices, and the system notifications, open the Menubar plans view (image 8) with Pro selected.")),
                                  (L("余额行", "Balance row"), L("余额低时在余额下加一行剩余天数，不另加提示条。", "When low, the balance row adds days left; no extra notice here."))])),
    (L("已开通后", "After subscribing"), L("徽标从「按量付费」换成套餐名；套餐卡换成本月剩余小时（TASTE：开通后显示已用、总额和剩余）。「更换或取消套餐」打开 Stripe 客户门户（付款窗口里），或后续做应用内。", "The badge changes from Pay as you go to the plan name; the plan card becomes this month's remaining hours (TASTE: show used, total and left after subscribing). Change or cancel plan opens the Stripe customer portal in the payment window, or an in-app view later.")),
    (L("样式", "Style"), L("沿用截图里的账户卡：同样的卡片、分隔线、橙色描边徽标；套餐卡与账户卡并列，不嵌套。", "Same as the current Account card: card surface, hairlines, orange-outlined badge. The plan card sits next to the account card, not inside it.")),
), 1420)

# 8. Menubar plans view + saved-card confirm --------------------------------------------------------
def opt(name, price, spec, sel, tag=""):
    return (f"<div class='opt {'sel' if sel else ''}'><span class=rad></span><div class=t><b>{name}</b> {tag}<div class=s>{spec}</div>"
            f"<div class=s>{name == 'Pro' and L('每月 6,000 vCPU · 12,000 GiB 内存 · 75,000 GiB 磁盘小时', '6,000 vCPU · 12,000 GiB memory · 75,000 GiB disk hours a month') or L('每月 3,000 vCPU · 6,000 GiB 内存 · 37,500 GiB 磁盘小时', '3,000 vCPU · 6,000 GiB memory · 37,500 GiB disk hours a month')}</div></div>"
            f"<span class=pr>{price}<span class=mute style='font-weight:400;font-size:12px'>{C['month']}</span></span></div>")
plans_view = (f"<div class=back>‹ {L('账户', 'Account')}</div><div class=ttl>{C['plan_title']}</div>"
              f"<div class=card>{opt('Starter', '$30', C['st_spec'], False)}{opt('Pro', '$50', C['pro_spec'], True, '<span class=tag>' + L('同现在规格', 'Same size as now') + '</span>')}</div>"
              f"<div class=sx>{L('额度够一台云电脑按上限全月运行；超出部分按标准价从余额扣。可随时取消。', 'Enough for one cloud computer at full size all month; usage beyond that is charged from your balance at list price. Cancel anytime.')}</div>"
              f"<div class=foot><span class=fx>{L('下一步：输入银行卡', 'Next: enter a card')}</span>{B(L('取消', 'Cancel'), 'ghost')}{B(L('继续 · $50 / 月', 'Continue · $50 / month'), 'primary big')}</div>")
confirm_view = (f"<div class=back>‹ {L('套餐', 'Plans')}</div><div class=ttl>{L('开通 Pro？', 'Subscribe to Pro?')}</div>"
                f"<div class=card><div class=r>{L('今天扣款', 'Charged today')}<span class=v>$50.00</span></div>"
                f"<div class=r>{L('之后', 'Then')}<span class='v'>{L('每月 7 日 $50', '$50 on the 7th of each month')}</span></div>"
                f"<div class=r>{L('付款方式', 'Pay with')}<span class=v>{L('Visa 尾号 4242', 'Visa ending 4242')}</span></div>"
                f"<div class=r><span class=m>{L('换一张卡', 'Use another card')}</span><span class='v m'>›</span></div></div>"
                f"<div class=sx>{L('Pro 从当前整点开始，额度立即可用；云电脑升到 8 vCPU / 16 GiB。', 'Pro starts at the current hour and its hours are usable right away; the cloud computer goes up to 8 vCPU / 16 GiB.')}</div>"
                f"<div class=foot>{B(L('取消', 'Cancel'), 'ghost')}{B(L('开通 · $50', 'Subscribe · $50'), 'primary big')}</div>")
page("8-menubar-plans", f"<style>{mb_css}</style><div class=sheet>"
     f"<div>{cap(L('Menubar · 套餐页（从提示 / 通知打开）', 'Menubar · Plans (from a notice or notification)'))}{mb('', plans_view)}</div>"
     f"<div>{cap(L('已保存银行卡：在 Menubar 内确认', 'Card on file: confirm inside the Menubar'))}{mb('', confirm_view)}</div>" + notes(
    (L("两条路径", "Two paths"), dl([(L("没有卡", "No card"), L("「继续」打开付款窗口（图 9）。账户 <code>payment_method_status</code> 为空时走这条，新用户都是这条。", "Continue opens the payment window (image 9). Used when the account's <code>payment_method_status</code> is empty, which is every new user.")),
                                  (L("已有卡", "Card on file"), L("不离开 Menubar：确认页写清今天扣多少、之后每月多少、用哪张卡，一次点击开通。", "Never leaves the Menubar: the confirmation states today's charge, the monthly charge and the card, and one click subscribes."))])),
    (L("需要 Runta 改的", "Needs Runta changes"), L("公开 API（设备凭证）现在只有 billing 读权限。要给 Fennec 加写权限（如 <code>billing:plan</code>）并开放 3 个接口：创建 Stripe Checkout（带 plan）、开通/更换套餐、读取卡的品牌和末四位。Dashboard 已有这些 <code>/v1</code> 接口，搬到 <code>/v2</code> 即可。",
                                              "The public API (device credentials) can only read billing. Fennec needs a write scope (e.g. <code>billing:plan</code>) and three endpoints: create a Stripe Checkout with a plan, subscribe/change plan, and read the card brand and last four. The Dashboard already has these under <code>/v1</code>; they need <code>/v2</code> versions.")),
    (L("Starter 降配提醒", "Starter size note"), L("选中 Starter 时副标题多一行：「云电脑会降到 4 vCPU / 8 GiB，磁盘 50 GiB」；已用磁盘 > 40 GiB 时改为警告色。", "With Starter selected, one more line: “Your cloud computer goes down to 4 vCPU / 8 GiB with a 50 GiB disk”; shown as a warning when more than 40 GiB is used.")),
), 1420)

# 9. Payment window -------------------------------------------------------------------------------
pay_css = """.pw{width:520px;border-radius:12px;background:#f6f7f9;color:#1a1f36;overflow:hidden;border:1px solid #ffffff2a;flex:none;font-size:13.5px}
.pw .tb{height:34px;background:#2b2c31;color:#cfcfd4;display:flex;align-items:center;padding:0 12px;gap:7px;font-size:12px}
.pw .tb i{width:11px;height:11px;border-radius:50%;background:#55565c;display:inline-block}.pw .tb span{margin-left:8px}
.pw .bd{padding:22px 28px}
.pw .sum{font-size:13px;color:#697386}.pw .amt{font-size:26px;font-weight:600;margin:2px 0 16px}
.pw label{display:block;font-size:12.5px;color:#30313d;margin:12px 0 5px}
.pw .in{background:#fff;border:1px solid #e0e3e8;border-radius:6px;padding:9px 11px;color:#30313d}
.pw .grid{display:grid;grid-template-columns:1fr 1fr;gap:0}
.pw .grid .in{border-radius:0}.pw .grid .in:first-child{border-radius:0 0 0 6px}.pw .grid .in:last-child{border-radius:0 0 6px 0;border-left:0}
.pw .top{border-radius:6px 6px 0 0;border-bottom:0}
.pw .pay{margin-top:18px;background:#1a1f36;color:#fff;text-align:center;border-radius:6px;padding:11px;font-weight:600}
.pw .fine{font-size:11.5px;color:#697386;margin-top:12px}"""
waiting_view = (f"<div class=ttl>{L('在付款窗口完成付款', 'Finish in the payment window')}</div>"
                f"<div class=card><div class=r><span class=spin></span>{L('等待付款完成…', 'Waiting for payment…')}</div>"
                f"<div class=r><span class=m>Pro · $50{C['month']}</span></div></div>"
                f"<div class=sx>{L('付款窗口关掉了？', 'Closed the window?')} <span style='color:#f6aa5c'>{L('重新打开', 'Open it again')}</span></div>"
                f"<div class=foot>{B(L('取消', 'Cancel'), 'ghost')}</div>")
pay_window = (f"<div class=pw><div class=tb><i></i><i></i><i></i><span>{L('Fennec · 安全付款（Stripe）', 'Fennec · Secure payment (Stripe)')}</span><span style='margin-left:auto'>🔒 checkout.stripe.com</span></div>"
              f"<div class=bd><div class=sum>Runta saving plan · Pro</div><div class=amt>$50.00 <span style='font-size:13px;color:#697386;font-weight:400'>{L('每月', 'per month')}</span></div>"
              f"<label>{L('邮箱', 'Email')}</label><div class=in>shiqi@example.com</div>"
              f"<label>{L('银行卡', 'Card information')}</label><div class='in top'>1234 1234 1234 1234</div><div class=grid><div class=in>MM / YY</div><div class=in>CVC</div></div>"
              f"<label>{L('持卡人', 'Cardholder name')}</label><div class=in>&nbsp;</div>"
              f"<div class=pay>{L('保存银行卡并开通', 'Save card and subscribe')}</div>"
              f"<div class=fine>{L('银行卡会被保存，Pro（$50/月）会立刻开始。', 'Your card will be saved and Pro ($50/month) will start right away.')}</div></div></div>")
page("9-menubar-payment", f"<style>{mb_css}{pay_css}</style><div class=sheet>"
     f"<div>{cap(L('Menubar · 等待付款', 'Menubar · Waiting for payment'))}{mb('', waiting_view)}</div>"
     f"<div>{cap(L('Fennec 打开的付款窗口（Stripe Checkout 页面）', 'Payment window opened by Fennec (Stripe Checkout page)'))}{pay_window}</div>" + notes(
    (L("用什么付款", "How payment works"), L("复用 Dashboard 现在的流程：Runta 创建 Stripe Checkout（setup 模式，带 <code>fennec_plan</code>），用户在 Stripe 页面输入银行卡；Stripe 回调 <code>checkout.session.completed</code> 后，Runta 保存银行卡并自动开通套餐（<code>admit_plan_change</code>）。付款方式：银行卡（和 Stripe Link）。Apple Pay 在嵌入窗口里能否使用需实测。",
                                          "Reuses the Dashboard flow: Runta creates a Stripe Checkout (setup mode, with <code>fennec_plan</code>), the user enters a card on Stripe's page, and on <code>checkout.session.completed</code> Runta saves the card and starts the plan itself (<code>admit_plan_change</code>). Methods: card (and Stripe Link). Whether Apple Pay works in an embedded window needs testing.")),
    (L("离不离开 Menubar", "Leaving the Menubar?"), L("不跳浏览器、不去 Dashboard：Fennec 自己开一个小窗口加载 Stripe 页面，窗口标题和地址栏显示 checkout.stripe.com，让用户知道是在 Stripe 付款。Fennec 不接触卡号。", "No browser and no Dashboard: Fennec opens its own small window with Stripe's page; the title and address show checkout.stripe.com so users know they are paying Stripe. Fennec never sees the card number.")),
    (L("Menubar 怎么知道成功", "How the Menubar learns it worked"), L("① 付款窗口拦截 Stripe 跳回的 success_url（带 <code>plan_checkout=pro</code>），立即关窗；② Menubar 每 2 秒读一次 <code>GET /v2/…/billing/plan</code>，看到 <code>plan=pro</code> 即弹出成功（图 10）。面板关掉也由后台进程继续查，最多 10 分钟，成功后发系统通知。",
                                                   "① The window catches Stripe's success_url redirect (with <code>plan_checkout=pro</code>) and closes; ② the Menubar reads <code>GET /v2/…/billing/plan</code> every 2 seconds and shows success (image 10) once it says <code>plan=pro</code>. If the panel is closed, the background process keeps checking for up to 10 minutes and sends a system notification.")),
    (L("等待页", "Waiting view"), L("面板里只留状态和「重新打开」；取消会关掉付款窗口，不扣款。", "The panel only shows status and Open it again; Cancel closes the payment window with no charge.")),
), 1640)

# 10. Success -----------------------------------------------------------------------------------
succ = (f"<div class=pop><h4>{L('已开通 Pro', "You're on Pro")}</h4><div class=d>{L('云电脑正在启动，大约 1 分钟。', 'Your cloud computer is starting. This takes about a minute.')}</div>"
        f"<div style='margin:14px 0'><div class=kv><span>{L('本月包含', 'This month')}</span><span>{L('6,000 vCPU · 12,000 GiB · 75,000 GiB 小时', '6,000 vCPU · 12,000 GiB · 75,000 GiB hours')}</span></div>"
        f"<div class=kv><span>{L('续费', 'Renews')}</span><span>{L('1 月 7 日 · $50', 'Jan 7 · $50')}</span></div>"
        f"<div class=kv><span>{L('付款方式', 'Card')}</span><span>{L('Visa 尾号 4242', 'Visa ending 4242')}</span></div></div>"
        f"<div class=foot>{B(L('完成', 'Done'), 'primary big')}</div></div>")
succ_bg = acct_pro
toast_ok = (f"<div class=toast><div class=ic></div><div><div class=t>Fennec</div><div class=b>{L('已开通 Pro，云电脑正在启动。', "You're on Pro. Your cloud computer is starting.")}</div></div></div>")
page("10-menubar-success", f"<style>{mb_css}</style><div class=sheet>"
     f"<div>{cap(L('Menubar · 开通成功', 'Menubar · Subscribed'))}{mb('', succ_bg, '<div class=overlay>' + succ + '</div>')}</div>"
     f"<div>{cap(L('面板关着时：系统通知', 'Panel closed: system notification'))}{toast_ok}</div>" + notes(
    (L("何时弹出", "When it shows"), L("<code>/billing/plan</code> 返回新套餐后立刻弹出，盖在面板上；同时 Fennec 启动云电脑（与 FEN-1145 的规格调整同一步）。", "As soon as <code>/billing/plan</code> returns the new plan, over the panel; at the same time Fennec starts the cloud computer (the same step as the FEN-1145 size change).")),
    (L("内容", "Content"), L("只写结果和用户关心的三件事：本月额度、续费日期和金额、扣款的卡。不放庆祝动画或图标。", "Only the result and three facts: this month's hours, the renewal date and amount, and the card charged. No celebration animation or icons.")),
    (L("之后", "Afterwards"), L("「完成」回到账户页（已开通状态，见图 7 右）；Desktop / Menubar 的余额提示条全部消失。面板关着时只发系统通知，下次打开面板不再补弹。", "Done returns to Account (subscribed, image 7 right); all balance notices in Desktop and Menubar disappear. If the panel was closed, only the notification is sent; the panel doesn't show it again later.")),
), 1420)

# 11. Cancel / failure -------------------------------------------------------------------------------
fails = [
    (L("付款窗口被关闭 / 点了取消", "Payment window closed or cancelled"), "neutral",
     L("没有完成付款，没有扣款", "Payment not finished. You weren't charged."), "",
     [B(L("返回套餐", "Back to plans")), B(L("重新付款", "Try again"), "primary")],
     L("Stripe 跳到 cancel_url 或用户关窗；回到套餐页，选择保留。", "Stripe redirects to cancel_url or the user closes the window; back to the plans view with the choice kept.")),
    (L("银行卡被拒（已存卡一键开通时）", "Card declined (card-on-file path)"), "err",
     L("尾号 4242 的 Visa 卡被拒绝", "Your Visa ending 4242 was declined"), L("没有开通套餐，也没有扣款。", "No plan was started and nothing was charged."),
     [B(L("换一张卡", "Use another card"), "primary")],
     L("新卡输入在 Stripe 页面内处理；在 Stripe 页面里被拒时由 Stripe 当场提示，Menubar 继续等待。", "Declines on Stripe's page are shown there and the Menubar keeps waiting.")),
    (L("需要银行验证（3D Secure）", "Bank verification needed (3D Secure)"), "neutral",
     L("你的银行需要验证这笔付款", "Your bank needs to confirm this payment"), "",
     [B(L("去验证", "Verify"), "primary")],
     L("在同一个付款窗口打开 Stripe 的验证页。", "Opens Stripe's verification page in the same payment window.")),
    (L("付款成功，套餐生效慢（> 60 秒）", "Paid, plan slow to start (> 60 s)"), "neutral",
     L("银行卡已保存，Pro 正在开通", "Card saved. Pro is starting."), L("通常不到一分钟。开通后会通知你，可以先关掉面板。", "Usually under a minute. We'll notify you; you can close the panel."),
     [], L("后台继续查 10 分钟；仍未开通则转下一状态。", "Keeps checking in the background for 10 minutes, then moves to the next state.")),
    (L("银行卡已保存，但套餐没开通", "Card saved but the plan didn't start"), "err",
     L("银行卡已保存，但 Pro 没有开通", "Your card is saved, but Pro didn't start"), L("没有扣月费。请重试，或联系 support@runta.com。", "No monthly fee was charged. Try again, or contact support@runta.com."),
     [B(L("重试", "Try again"), "primary")],
     L("Runta 拒绝了开通（如套餐资格检查失败）；现在只写日志，需要 Runta 在 <code>/billing/plan</code> 返回最近一次开通请求的结果。", "Runta refused the plan (for example the eligibility check); today that is only logged. Runta needs to return the last plan request's result in <code>/billing/plan</code>.")),
]
frows = ""
for label, kind, h, d, btns, note in fails:
    cls = {"err": "notice err", "neutral": "notice"}[kind]
    dd = f"<div class=d>{d}</div>" if d else ""
    frows += (f"<div class=st><div class=sl>{label}</div><div class='{cls}' style='margin:0;width:412px'><div class=tx><div class=h>{h}</div>{dd}</div></div>"
              f"<div class=fb>{''.join(btns)}</div><div class=se>{note}</div></div>")
fail_css = states_css + """.board{width:900px}.st{display:grid;grid-template-columns:412px 1fr;gap:6px 20px;align-items:start}.st .sl{grid-column:1/3}
.fb{display:flex;gap:6px;align-items:center;grid-column:1;justify-content:flex-end}.se{grid-column:2;grid-row:2;font-size:12px;color:#9a9a9a}
.notice .h{font-size:13px}"""
page("11-menubar-failures", f"<style>{fail_css}</style><div class=sheet><div class=board>{cap(L('Menubar · 付款取消与失败（显示在套餐页 / 等待页顶部）', 'Menubar · Cancelled and failed payments (shown at the top of the plans or waiting view)'))}{frows}</div>" + notes(
    (L("原则", "Principles"), L("每条都先说清有没有扣款；按钮只给下一步能做的事。不自动重试扣款。", "Every state first says whether money was taken; buttons only offer the next possible step. Charges are never retried automatically.")),
    (L("付款失败后的账户", "Account after a failure"), L("套餐没开通时，提示条仍按原状态显示（余额低或已用完），不叠加第二条。", "Without a plan, the original notice (low or used up) stays; no second notice is added.")),
), 1360)
