package owner

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fennec/internal/board"
)

// projectFacts is what the project says about itself, for onboarding:
// its name, description and repository, and the start of its README when
// the repository is checked out here.
func (r Runner) projectFacts(project string) string {
	p, err := r.Store.Project(project)
	if err != nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\nProject: %s", oneLine(p.Name, 80))
	if d := strings.TrimSpace(p.Description); d != "" {
		b.WriteString(" — " + oneLine(d, 300))
	}
	b.WriteString("\n")
	if p.Repository != "" {
		fmt.Fprintf(&b, "Repository: %s\n", p.Repository)
		if dir := checkout(r.Agenda.repos(), p.Repository); dir != "" {
			for _, name := range []string{"README.md", "README", "readme.md", "README.rst", "README.txt"} {
				if raw, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
					readme := readmeProse(string(raw))
					if rs := []rune(readme); len(rs) > readmeShown {
						readme = string(rs[:readmeShown]) + "\n…"
					}
					fmt.Fprintf(&b, "\n%s (start):\n```\n%s\n```\n", name, readme)
					break
				}
			}
		}
	}
	return b.String()
}

// readmeProse is a README without its badges, images and HTML lines,
// which say nothing about what the project is for.
func readmeProse(raw string) string {
	var keep []string
	for _, l := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "<") || strings.HasPrefix(t, "[![") || strings.HasPrefix(t, "![") || strings.Contains(t, "shields.io") {
			continue
		}
		if t == "" && len(keep) > 0 && keep[len(keep)-1] == "" {
			continue
		}
		keep = append(keep, strings.TrimRight(l, " \t"))
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

// readmeShown: how much of the README a setup wake shows (about 1k tokens;
// a README's first screens say what the project is).
const readmeShown = 3000

// checkout is the shared cloud checkout of a repository ("owner/name",
// "github.com/owner/name" or a URL) under repos, or "".
func checkout(repos, repository string) string {
	rp := strings.TrimSpace(repository)
	rp = strings.TrimSuffix(strings.TrimSuffix(rp, "/"), ".git")
	if i := strings.Index(rp, "://"); i >= 0 {
		rp = rp[i+3:]
	}
	rp = strings.ReplaceAll(strings.TrimPrefix(rp, "git@"), ":", "/")
	parts := strings.Split(rp, "/")
	if repos == "" || len(parts) < 2 {
		return ""
	}
	owner, name := parts[len(parts)-2], parts[len(parts)-1]
	if owner == "" || name == "" || strings.HasPrefix(owner, ".") || strings.HasPrefix(name, ".") {
		return ""
	}
	dir := filepath.Join(repos, owner, name)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	return dir
}

// hasChannelMessages reports whether the channel already has any visible message.
func (r Runner) hasChannelMessages(project string) bool {
	c, err := r.Store.Main(project)
	if err != nil {
		return false
	}
	for _, m := range c.Messages {
		if !m.System && !m.Quiet {
			return true
		}
	}
	return false
}

// onboardIfDue handles brand-new empty projects (FEN-727): it sends an
// immediate onboarding wake so the owner agent greets the person and offers a
// form of concrete work to take on first.
const onboardWindow = 24 * time.Hour

func (r Runner) onboardIfDue(project string, a board.AgendaBook, now time.Time) (bool, time.Time, error) {
	if r.hasActivity(project) {
		return false, time.Time{}, nil
	}
	if a.Onboarded.IsZero() && !r.hasChannelMessages(project) {
		if p, err := r.Store.Project(project); err == nil && !p.Created.IsZero() && now.Sub(p.Created) <= onboardWindow {
			if _, err := r.Store.ChangeAgenda(project, func(x *board.AgendaBook) error {
				x.Onboarded = now
				return nil
			}); err != nil {
				return true, now.Add(time.Minute), err
			}
			body := r.onboardBody(project, p, now)
			if _, err := r.Store.WakeOwner(project, board.OwnerWake{Ingestion: board.AgendaName, Kind: "onboard",
				Finding: "project onboarding", Count: 1}, body); err != nil {
				return true, now.Add(time.Minute), err
			}
			log.Printf("project onboarding %s: started", project)
			return true, now.Add(time.Hour), nil
		}
	}
	return true, now.Add(time.Hour), nil
}

// personName returns the person's display name for onboarding: the project's
// CreatedBy when recorded, else the latest human author from any project channel.
func (r Runner) personName(p board.Project) string {
	if name := strings.TrimSpace(p.CreatedBy); name != "" {
		return name
	}
	projects, err := r.Store.MainProjects()
	if err != nil {
		return ""
	}
	var best string
	var bestAt time.Time
	for _, id := range projects {
		c, err := r.Store.Main(id)
		if err != nil {
			continue
		}
		for i := len(c.Messages) - 1; i >= 0; i-- {
			m := c.Messages[i]
			if !m.Agent && !m.System && !m.Quiet && strings.TrimSpace(m.Author) != "" {
				if m.At.After(bestAt) {
					best, bestAt = strings.TrimSpace(m.Author), m.At
				}
				break
			}
		}
	}
	return best
}

func containsHan(texts ...string) bool {
	for _, s := range texts {
		for _, r := range s {
			if r >= 0x4E00 && r <= 0x9FFF {
				return true
			}
		}
	}
	return false
}

// personLang returns the person's language for onboarding: the client UI
// language recorded on project creation, else inferred from the project text
// or global TASTE.md, falling back to English.
func (r Runner) personLang(p board.Project) string {
	if lang := strings.TrimSpace(p.Language); lang != "" {
		return lang
	}
	if containsHan(p.Name, p.Description) {
		return "zh-CN"
	}
	if _, raw, err := r.Store.KnowledgeDoc(p.ID, board.GlobalTasteDoc); err == nil && containsHan(raw) {
		return "zh-CN"
	}
	return "en-US"
}

func (r Runner) onboardBody(project string, p board.Project, now time.Time) string {
	loc := r.zone(project)
	var b strings.Builder
	fmt.Fprintf(&b, "## Project onboarding (%s)\n\n", stamp(now, loc, "01-02 15:04"))
	b.WriteString("A new project was just created and its channel is empty.\n")
	if who := r.personName(p); who != "" {
		fmt.Fprintf(&b, "Person: %s\n", oneLine(who, 80))
	}
	lang := r.personLang(p)
	if strings.HasPrefix(strings.ToLower(lang), "zh") {
		fmt.Fprintf(&b, "Language: %s (write the greeting and every form label and option in Simplified Chinese)\n", lang)
	} else if strings.HasPrefix(strings.ToLower(lang), "en") {
		fmt.Fprintf(&b, "Language: %s (write the greeting and every form label and option in English)\n", lang)
	} else {
		fmt.Fprintf(&b, "Language: %s (write the greeting and every form label and option in this language)\n", lang)
	}
	b.WriteString(r.projectFacts(project))
	b.WriteString("\nOnboard the person warmly and lightly (do NOT ask them to write project goals or metrics, and do NOT call agenda):\n")
	b.WriteString("1. Call post (with notify=false) with ONE short friendly greeting sentence introducing yourself by the project name (and greeting the person by name if known), saying they can leave this project's work to you, and that you'd like to quickly see what they want you to help with first.\n")
	b.WriteString("2. Immediately call form with kind=\"form\", question equal to fields[0].label (so the title is not duplicated above the card), and ONE field: id=\"first_tasks\", kind=\"single\", required=true, other=true, label asking what kind of work they most want you to take on first, with 5 concrete options. Picking one option submits immediately; do not ask them to select multiple options or send again.\n")
	b.WriteString("   - If the project name, description, repository or README gives concrete context, tailor the 5 options specifically to this project.\n")
	b.WriteString("   - Otherwise (minimal or generic project info), offer 5 common everyday work options covering: email and chat message triage, calendar and meeting prep, issue and project tracking, code and GitHub work, and docs/research/writing (written naturally in the person's language).\n")
	b.WriteString("3. Use plain user-facing wording with no internal terms (no owner agent, thread, agenda, monitor, ingestion). Include finish last in the tool batch.\n")
	return b.String()
}
