package cli

import (
	"context"
	"encoding/json"
	"fennec/internal/control"
	"fennec/internal/setup"
	"fmt"
	"io"
	"sort"
	"time"
)

type agentSignInHint struct {
	Agent   string `json:"agent"`
	Command string `json:"command"`
}

func fenStatusCommand(jsonOutput bool, output, notice io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 65*time.Second)
	defer cancel()
	if err := ensureControl(ctx); err != nil {
		return err
	}
	socket, err := controlSocket()
	if err != nil {
		return err
	}
	var result json.RawMessage
	if err := (control.Client{Socket: socket}).Call(ctx, "state.get", json.RawMessage(`{}`), &result); err != nil {
		return err
	}
	return writeFenStatus(result, jsonOutput, output, notice)
}

func writeFenStatus(raw json.RawMessage, jsonOutput bool, output, notice io.Writer) error {
	hints := agentSignInHints(raw)
	if len(hints) == 0 {
		return json.NewEncoder(output).Encode(raw)
	}
	var state map[string]any
	if err := json.Unmarshal(raw, &state); err != nil || state == nil {
		return json.NewEncoder(output).Encode(raw)
	}
	state["agents_needing_sign_in"] = hints
	if err := json.NewEncoder(output).Encode(state); err != nil {
		return err
	}
	if !jsonOutput && notice != nil {
		if _, err := fmt.Fprintln(notice, "Agents needing sign-in:"); err != nil {
			return err
		}
		for _, hint := range hints {
			if _, err := fmt.Fprintf(notice, "  %s: %s\n", hint.Agent, hint.Command); err != nil {
				return err
			}
		}
	}
	return nil
}

func agentSignInHints(raw json.RawMessage) []agentSignInHint {
	var snapshot struct {
		Runtime struct {
			Events map[string]struct {
				Results string `json:"results"`
			} `json:"events"`
		} `json:"runtime"`
	}
	var routes []setup.RouteResult
	if json.Unmarshal(raw, &snapshot) != nil || json.Unmarshal([]byte(snapshot.Runtime.Events["route_results"].Results), &routes) != nil {
		return nil
	}
	seen := map[string]bool{}
	var hints []agentSignInHint
	for _, route := range routes {
		if route.Agent == "" || seen[route.Agent] {
			continue
		}
		switch route.Status {
		case "credentials_required", "credentials_unavailable", "model_authentication_required", "consent_required":
			seen[route.Agent] = true
			hints = append(hints, agentSignInHint{Agent: route.Agent, Command: "fen agent login " + route.Agent})
		}
	}
	sort.Slice(hints, func(i, j int) bool { return hints[i].Agent < hints[j].Agent })
	return hints
}
