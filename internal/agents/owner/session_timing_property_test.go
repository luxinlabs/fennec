package owner

import (
	"math/rand"
	"slices"
	"testing"
	"time"

	"fennec/internal/proptest"
)

// Work sessions follow changes: none without one, each once changes settle
// (5 min) or 15 min after the first, at least 10 min apart, and no change
// waits longer than those bounds.
func TestPropertyWorkSessionsFollowChangesPromptly(t *testing.T) {
	const settle, maxWait, minGap = 5, 15, 10
	proptest.Run(t, 4, func(t *testing.T, r *rand.Rand) {
		runner, store, project, now, _ := agendaRunner(t, QuotaTight)
		start := *now
		// Include the initial activity in the model too. withAgenda now posts
		// a message (FEN-1378), which itself must get a settled work session.
		changes := []int{0}
		for i := 1 + r.Intn(6); i > 0; i-- {
			changes = append(changes, 1+r.Intn(40))
		}
		slices.Sort(changes)
		changes = slices.Compact(changes)
		var sessions []int
		pending := []int{}
		for m := 0; m <= 40+maxWait+minGap; m++ {
			*now = start.Add(time.Duration(m) * time.Minute)
			if slices.Contains(changes, m) {
				if _, err := store.PostMain(project.ID, "jordanlee", "note "+proptest.Word(r, 8), false); err != nil {
					t.Fatal(err)
				}
				pending = append(pending, m)
			}
			tick(runner, project, *now)
			if len(agendaWakes(t, store, project)) == 0 {
				continue
			}
			drain(t, store, project)
			if len(pending) == 0 {
				t.Fatalf("session at +%d min with no change since the last (changes %v)", m, changes)
			}
			first, last := pending[0], pending[len(pending)-1]
			if m-last < settle && m-first < maxWait {
				t.Fatalf("session at +%d min before changes %v settled", m, pending)
			}
			if n := len(sessions); n > 0 && m-sessions[n-1] < minGap {
				t.Fatalf("sessions at +%d and +%d min", sessions[n-1], m)
			}
			sessions, pending = append(sessions, m), pending[:0]
		}
		for _, c := range changes {
			prev, covered := -minGap, -1
			for _, s := range sessions {
				if s < c {
					prev = s
				} else if covered < 0 {
					covered = s
				}
			}
			if covered < 0 || covered > max(c+maxWait, prev+minGap) {
				t.Fatalf("change at +%d min answered at +%d (sessions %v)", c, covered, sessions)
			}
		}
	})
}
