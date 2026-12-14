package board

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A project's agenda in the three-section Roadmap format (FEN-926): Goals,
// Working, Next.
const agendaInFormat = `# Agenda

## 目标
1. 外部用户能放心用 Fennec，可靠交付。
2. 移动端保持流畅稳定。
## 进行中
- [ ] 自动恢复中断任务
  - [ ] 重试中断任务 (FEN-468)
## 接下来
- [ ] 验证手机离线恢复
`

// An agenda written before FEN-484: older titles, flat long sentences,
// references in the text.
const agendaBefore = `# Agenda

## Direction

- Tiles for the delivery app: serve map tiles to the delivery app's riders and dispatchers, fast and cheap, from our own servers instead of the vendor's paid API (#12, TIL-3)
- Keep the bill under $200 a month (#40)

## Focus

- p95 tile latency under 50 ms (TIL-8)

## Dirty work

- [ ] Cache headers missing on 404s (TIL-9)

## Not now

- Vector tiles (#55)
`

func TestAgendaSections(t *testing.T) {
	if got := strings.Join(AgendaTitles("zh"), " / "); got != "目标 / 进行中 / 接下来" {
		t.Fatal(got)
	}
	if got := strings.Join(AgendaTitles("en"), " / "); got != "Goals / Working / Next" {
		t.Fatal(got)
	}
	if got := strings.Join(AgendaTitles("fr"), " / "); got != "Goals / Working / Next" {
		t.Fatal("an unknown language is English:", got)
	}
	for head, want := range map[string]string{
		"目标": AgendaGoal, "Goals": AgendaGoal, "Goal": AgendaGoal,
		"进行中": AgendaWorking, "Working": AgendaWorking,
		"接下来": AgendaNext, "Next": AgendaNext,
	} {
		if role, legacy := AgendaRole(head); role != want || legacy {
			t.Errorf("%s: %q %v", head, role, legacy)
		}
	}
	// Legacy headings (OKR, Backlog, Focus, Direction, and the Shipped
	// section FEN-926 retired) still map for migration.
	for head, want := range map[string]string{
		"OKR": AgendaGoal, "OKR (2026-12-04 → 2026-12-17)": AgendaGoal,
		"Direction": AgendaGoal, "方向": AgendaGoal,
		"Focus": AgendaWorking, "Current priorities": AgendaWorking, "Priorities": AgendaWorking, "Now": AgendaWorking,
		"Dirty work": AgendaWorking, "Routines": AgendaWorking,
		"Backlog": AgendaNext, "暂缓": AgendaNext, "Later": AgendaNext, "以后": AgendaNext, "Not now": AgendaNext, "Parking lot": AgendaNext,
		"已交付": AgendaDone, "Shipped": AgendaDone, "最近完成": AgendaDone, "recently done": AgendaDone,
	} {
		if role, legacy := AgendaRole(head); role != want || !legacy {
			t.Errorf("%s: %q %v", head, role, legacy)
		}
	}
	if role, _ := AgendaRole("Users"); role != "" {
		t.Fatal(role)
	}
}

func TestAgendaItemAndThreads(t *testing.T) {
	text, task, done, ok := AgendaItem("  - [x] 改成增量加载，列表一秒内出来 (FEN-483)")
	if text != "改成增量加载，列表一秒内出来" || !task || !done || !ok {
		t.Fatal(text, task, done, ok)
	}
	if text, task, _, ok := AgendaItem("- 给 owner agent 换模型"); text != "给 owner agent 换模型" || task || !ok {
		t.Fatal(text, task, ok)
	}
	if got := AgendaThreads("  - [ ] 两件事 (FEN-1, FEN-22)"); strings.Join(got, ",") != "FEN-1,FEN-22" {
		t.Fatal(got)
	}
	if got := AgendaThreads("- [ ] 没有线程"); got != nil {
		t.Fatal(got)
	}
}

// What makes an agenda one to rewrite, and that the person's own agenda
// is not.
func TestAgendaOldFormat(t *testing.T) {
	if why := AgendaOldFormat(agendaInFormat); why != "" {
		t.Fatalf("current format: %s", why)
	}
	for _, body := range []string{agendaBefore, "## OKR\n- [ ] O1 Ship\n", "## Backlog\n- [ ] Later\n", "## Direction\n- Direction\n"} {
		if why := AgendaOldFormat(body); !strings.Contains(why, "older section titles") {
			t.Fatalf("legacy must migrate: %s", why)
		}
	}
	for _, body := range []string{"## Working\n- [ ] [O1·KR1] Tagged item\n", "## Goals\n- [ ] Checkbox in goal\n", "## Next\n- [ ] Thread list (FEN-1)\n"} {
		if why := AgendaOldFormat(body); why == "" {
			t.Fatalf("invalid format accepted: %s", body)
		}
	}
	// FEN-926: a retired Shipped section is dropped silently, whatever its
	// position, without a format error.
	if why := AgendaOldFormat("## Shipped\n- [x] Result (FEN-1)\n## Working\n- [ ] Work\n"); why != "" {
		t.Fatalf("retired Shipped reported: %s", why)
	}
}

// The rules every owner agent gets: three sections, plain-text Goals,
// nested Working/Next tasks, and where thread keys go.
func TestAgendaFormatRules(t *testing.T) {
	f := AgendaFormat()
	for _, want := range []string{
		"Goals / Working / Next", "目标 / 进行中 / 接下来",
		"human confirmation", "Drop any legacy Shipped section", "Two spaces per indent level",
	} {
		if !strings.Contains(f, want) {
			t.Errorf("format lacks %q", want)
		}
	}
	if strings.Contains(f, "{") || strings.Contains(f, "Focus") || strings.Contains(f, "Dirty work") || strings.Contains(f, "[O1·KR1]") {
		t.Fatalf("placeholders or retired sections left:\n%s", f)
	}
	// The example in the rules is in the format itself.
	ex := f[strings.Index(f, "Example:"):]
	if why := AgendaOldFormat(ex); why != "" {
		t.Fatalf("the example breaks the rules: %s", why)
	}
}

// A new project's agenda is the template in the person's language.
func TestAgendaTemplateLanguage(t *testing.T) {
	s := testStore(t)
	en, _ := s.CreateProject(Project{Name: "Tiles"})
	if c, _, err := s.KnowledgeDoc(en.ID, AgendaDoc); err != nil || !strings.Contains(c.Body, "## Goals\n\n## Working\n\n## Next\n") {
		t.Fatalf("%q %v", c.Body, err)
	}
	zh, _ := s.CreateProject(Project{Name: "Kiln"})
	os.Remove(filepath.Join(s.KnowledgePath(zh.ID), AgendaDoc+".md"))
	if _, err := s.PostMain(zh.ID, "jordanlee", "议程格式太乱了，改成嵌套的 TODO 列表树", false); err != nil {
		t.Fatal(err)
	}
	c, _, err := s.KnowledgeDoc(zh.ID, AgendaDoc)
	if err != nil || !strings.Contains(c.Body, "## 目标\n\n## 进行中\n\n## 接下来\n") {
		t.Fatalf("%q %v", c.Body, err)
	}
	if AgendaOldFormat(c.Body) != "" {
		t.Fatal("the template is not in the format")
	}
	if AgendaLang("Make the agenda a nested todo tree") != "en" || AgendaLang("议程改成 nested TODO tree") != "zh" || AgendaLang() != "en" {
		t.Fatal("language")
	}
}
